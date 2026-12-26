package access

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

type inventoryCounter struct {
	db.Reader
	queries int
}

func (q *inventoryCounter) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	q.queries++
	return q.Reader.QueryContext(ctx, query, args...)
}

func (q *inventoryCounter) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	q.queries++
	return q.Reader.QueryRowContext(ctx, query, args...)
}

func inventoryReads(t *testing.T, f fixture, targets []Target) ([]Snapshot, int) {
	ctx := t.Context()
	t.Helper()
	tx, err := beginPolicyRead(ctx, f.replica)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	reader := &inventoryCounter{Reader: tx}
	items, err := LoadInventoryIn(ctx, reader, alex, targets)
	if err != nil || len(items) != len(targets) {
		t.Fatalf("expected %d snapshots, got %d, err=%v", len(targets), len(items), err)
	}
	return items, reader.queries
}

func TestInventoryPolicySharesOnlyTheActorInsideOneRead(t *testing.T) {
	f := newPolicy(t)
	load := func(targets []Target) ([]Snapshot, int) {
		t.Helper()
		return inventoryReads(t, f, targets)
	}
	targets := make([]Target, 200)
	for i := range targets {
		targets[i] = target(fmt.Sprintf("world-%03d", i))
	}
	_, one := load(targets[:1])
	_, all := load(targets)
	// Account reads are shared even when a new policy batch is needed.
	if all > one+2*(len(targets)-1) {
		t.Fatalf("repeated account reads across the collection: one=%d all=%d", one, all)
	}
	f.direct(targets[0], "", sa.Grant{Action: "server.view"}, sa.Grant{Action: "sftp.connect"})
	f.binding(targets[0], "games-viewer", "games", "namespace-a", "viewer")
	f.exec(`INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
		VALUES('hidden',?,'local','registration-a','games','namespace-a',?,?,'server.view','[]')`, alex, targets[1].Name, targets[1].UID)
	targets[2].RegistrationUID = "replacement"
	targets[3].UID = ""
	check := func() []Snapshot {
		t.Helper()
		items, _ := load(targets[:4])
		for i, item := range items {
			if want := f.snap(targets[i]); !reflect.DeepEqual(item, want) {
				t.Fatalf("batch disagrees with a direct request for %s", targets[i].Name)
			}
		}
		return items
	}
	before := check()
	status(t, before[0], req("server.view"), Permitted)
	for _, s := range before[1:] {
		status(t, s, req("server.view"), Denied)
	}
	f.exec("UPDATE users SET suspended=1 WHERE id=?", alex)
	after := check()
	status(t, after[0], req("server.view"), Denied)
	if before[0].SameAuthority(after[0]) {
		t.Fatal("new inventory reused prior account state")
	}
}

func TestInventoryPolicyQueriesScaleByPageAndRecheckEveryUID(t *testing.T) {
	f := newPolicy(t)
	targets := make([]Target, 2000)
	for i := range targets {
		targets[i] = target(fmt.Sprintf("arena-%04d", i))
		targets[i].Template = "unsigned/unpublished"
		targets[i].Definitions = map[string]string{}
	}
	f.binding(targets[0], "games-viewer", "games", "namespace-a", "viewer")
	f.direct(targets[0], "power-user")
	f.direct(targets[199], "", sa.Grant{Action: "power.restart"})
	f.direct(targets[200], "power-user")
	f.exec(`INSERT INTO access_blocks(id,subject_role,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
 VALUES ('a','viewer','local','registration-a','games','namespace-a','','','events.view','[]'),
 ('b','power-user','local','registration-a','games','namespace-a','arena-0200','old','power.restart','[]'),
 ('c','viewer','local','registration-a','games','namespace-a','','','logs.live','[]')`)
	_, base := inventoryReads(t, f, targets[:1])
	got, queries := inventoryReads(t, f, targets)
	// Each group reads membership and Blocks, the inherited role and
	// publication state once. The final policy check uses another transaction.
	if queries > base+4*((len(targets)+policyBatchSize-1)/policyBatchSize) {
		t.Fatalf("%d queries for %d servers, single-row cost %d", queries, len(targets), base)
	}
	for _, i := range []int{0, 1, 198, 199, 200, 201, 1999} {
		if !reflect.DeepEqual(got[i], f.snap(targets[i])) {
			t.Fatalf("row %d differs from point lookup", i)
		}
		status(t, got[i], req("events.view"), Denied)
	}
	status(t, got[0], req("power.restart"), Permitted)
	status(t, got[199], req("power.restart"), Permitted)
	if d := status(t, got[200], req("power.restart"), Denied); len(d.Blocks) != 1 || d.Blocks[0].Kind != "stale-block" {
		t.Fatal(d)
	}
	f.exec("DELETE FROM server_access_memberships WHERE server_uid=?", targets[199].UID)
	changed, _ := inventoryReads(t, f, targets[198:202])
	status(t, changed[1], req("power.restart"), Denied)
	if got[199].SameAuthority(changed[1]) {
		t.Fatal("reused a revoked membership across transactions")
	}
}

func TestInventoryPolicyKeepsTemplateRolesAndSuspensionsLocal(t *testing.T) {
	f := newPolicy(t)
	targets := []Target{target("a"), target("b"), target("c"), target("d"), target("e")}
	for i := range targets {
		targets[i].Template = "verified-source/game"
		targets[i].Definitions = map[string]string{"view": "review"}
		targets[i].TemplateRoles = map[string]bool{"referee": true}
	}
	f.exec("INSERT INTO server_access_roles(id,name,template_identity,grants) VALUES('referee','Referee',?,'[]')", targets[0].Template)
	f.exec("INSERT INTO access_template_permissions(template_identity,permission_id,definition,grant_json,approval_epoch) VALUES(?,'view','review',?,1)", targets[0].Template, `{"action":"server.view"}`)
	f.exec("INSERT INTO access_template_role_permissions(role_id,template_identity,permission_id) VALUES('referee',?,'view')", targets[0].Template)
	f.binding(targets[0], "matches", "games", "namespace-a", "referee")
	targets[1].TemplateRoles = nil
	targets[2].Template = "other"
	targets[3].Definitions["view"] = "changed"
	got, _ := inventoryReads(t, f, targets)
	for i, want := range []string{Permitted, Denied, Denied, Denied, Permitted} {
		status(t, got[i], req("server.view"), want)
		if !reflect.DeepEqual(got[i], f.snap(targets[i])) {
			t.Fatalf("template batch mismatch at %d", i)
		}
	}
	if len(got[3].Mismatches) != 1 {
		t.Fatal("missing suspension for changed effective meaning")
	}
	targets[3].Definitions["view"] = "review"
	again, _ := inventoryReads(t, f, targets)
	status(t, again[3], req("server.view"), Denied)
	status(t, again[4], req("server.view"), Permitted)
}

func TestInventoryPolicyRefusesMixedMembershipEvenForUnusableRole(t *testing.T) {
	f := newPolicy(t)
	a := target("a")
	f.exec(`INSERT INTO server_access_roles(id,name,grants,target_registration_uid,target_namespace_uid,target_server_uid)
    VALUES('foreign-role','Foreign','[]','registration-a','namespace-a','b-uid')`)
	f.direct(a, "foreign-role", sa.Grant{Action: "server.view"})
	if _, err := LoadInventoryIn(t.Context(), f.replica.DB, alex, []Target{target("b"), a}); err == nil || err.Error() != "ambiguous direct membership" {
		t.Fatalf("mixed membership accepted: %v", err)
	}
}

func TestInventoryMergesSharedBlocksInDatabaseOrder(t *testing.T) {
	f := inventoryPolicy(t)
	targets := []Target{target("one"), target("two"), target("one")}
	targets[2].UID = "replacement"
	f.binding(targets[0], "readers", "games", "namespace-a", "viewer")
	f.exec(`INSERT INTO access_blocks(id,subject_role,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors) VALUES
		('a','viewer','local','registration-a','games','namespace-a','','','events.view','[]'),
		('b','viewer','local','registration-a','games','namespace-a','one','one-uid','events.view','[]'),
		('c','power-user','local','registration-a','games','namespace-a','','','events.view','invalid'),
		('d','viewer','local','old','games','namespace-a','','','events.view','[]'),
		('e','viewer','local','registration-a','games','namespace-a','one','replacement','events.view','[]'),
		('f','viewer','local','registration-a','games','namespace-a','','','events.view','[]')`)
	rows, err := readBlockRows(t.Context(), f.replica.DB, alex, targets)
	if err != nil || len(rows[""]) != 4 || len(rows["one"]) != 2 || len(rows["two"]) != 0 {
		t.Fatalf("namespace Blocks must be stored once: %+v, %v", rows, err)
	}
	snapshots, _ := inventoryReads(t, f, targets)
	for i, want := range [][]string{{"a", "b", "d", "e", "f"}, {"a", "d", "f"}, {"a", "b", "d", "e", "f"}} {
		s := snapshots[i]
		assertInventoryPoint(t, f, s)
		d := status(t, s, req("events.view"), Denied)
		if len(d.Blocks) != len(want) {
			t.Fatalf("wrong Blocks for row %d: %+v", i, d.Blocks)
		}
		for j, id := range want {
			kind := "block"
			if id == "d" || id == "b" && i == 2 || id == "e" && i == 0 {
				kind = "stale-block"
			}
			if d.Blocks[j].ID != id || d.Blocks[j].Kind != kind {
				t.Fatalf("row %d expected %s %s at %d: %+v", i, kind, id, j, d.Blocks)
			}
		}
	}
}

type failingInventoryReader struct {
	db.Reader
	table   string
	reads   int
	failure error
}

func (q *failingInventoryReader) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if strings.Contains(query, "FROM "+q.table) {
		q.reads++
		if q.reads == 2 {
			return nil, q.failure
		}
	}
	return q.Reader.QueryContext(ctx, query, args...)
}

func TestInventoryDiscardsEarlierPolicyOnLaterPageReadError(t *testing.T) {
	f := inventoryPolicy(t)
	targets := make([]Target, policyBatchSize+2)
	for i := range targets {
		targets[i] = target(fmt.Sprintf("game-%03d", i))
		targets[i].Template = "reviewed"
		targets[i].Definitions = map[string]string{"view": "v1"}
	}
	f.binding(targets[0], "readers", "games", "namespace-a", "viewer")
	f.exec(`INSERT INTO access_template_permissions(template_identity,permission_id,definition,grant_json,approval_epoch)
		VALUES('reviewed','view','v1','{"action":"server.view"}',1)`)
	good, _ := inventoryReads(t, f, targets)
	status(t, good[0], req("server.view"), Permitted)
	status(t, good[policyBatchSize], req("server.view"), Permitted)
	for _, table := range []string{"server_access_memberships", "access_blocks", "access_template_reviews", "access_template_observations", "access_template_contributions"} {
		t.Run(table, func(t *testing.T) {
			tx, err := beginPolicyRead(t.Context(), f.replica)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			q := &failingInventoryReader{Reader: tx, table: table, failure: errors.New("read interruption")}
			items, err := LoadInventoryIn(t.Context(), q, alex, targets)
			if !errors.Is(err, q.failure) || items != nil || q.reads != 2 {
				t.Fatalf("read failure returned %d snapshots after %d reads: %v", len(items), q.reads, err)
			}
		})
	}
}
