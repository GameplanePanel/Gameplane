package access

import (
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/db/dbtest"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// Use the CI-selected backend for the batched SQL and its point-read control.
func inventoryPolicy(t *testing.T) fixture {
	t.Helper()
	store := dbtest.Open(t.Context(), t, filepath.Join(t.TempDir(), "inventory.db"))
	f := fixture{t, store, store}
	f.exec("INSERT INTO roles(name) VALUES ('assigned-only')")
	f.exec("INSERT INTO users(id,username,role) VALUES (?,?,?)", alex, "Alex", "assigned-only")
	return f
}

func assertInventoryPoint(t *testing.T, f fixture, s Snapshot) {
	t.Helper()
	// A point Load would persist mismatches and change later expectations.
	want, err := readSnapshot(t.Context(), f.replica, alex, s.Target)
	if err != nil || !reflect.DeepEqual(s, want) {
		t.Fatalf("inventory disagrees with point policy for %s: %v", s.Target.Name, err)
	}
}

func TestInventoryPublishedPolicyBatchesMixedIdentitiesAcrossPages(t *testing.T) {
	f := inventoryPolicy(t)
	const first, second = "verified/a", "verified/b"
	const epoch = 7
	origins := []string{first, second}
	role := func(identity string) string { return sa.TemplateRoleID(identity, "referee") }
	targets := make([]Target, 2000)
	for i := range targets {
		x := target(fmt.Sprintf("match-%04d", i))
		x.Template = origins[i%2]
		x.Definitions = map[string]string{"see": "v1"}
		x.TemplateRoles = map[string]bool{role(x.Template): true}
		// A page can also contain many independent, unpublished installations.
		if i%policyBatchSize >= 10 && i%policyBatchSize < 180 {
			x.Template = "installation/" + x.UID
		}
		targets[i] = x
	}
	for i := 198; i <= 201; i++ {
		targets[i].Departures = map[string]string{"see": "reviewed"}
	}
	for _, origin := range origins {
		candidate := sa.Candidate{Identity: origin,
			Permissions: []sa.PermissionDefinition{{ID: "see", Action: "server.view", Definition: "v1"}},
			Roles:       []sa.DeclaredRole{{ID: "referee", DisplayName: "Referee " + origin, Permissions: []string{"see"}}},
		}
		p, err := emptyPublication(origin).Propose(candidate, PublicationChange{Operation: "approve"}, epoch)
		if err != nil {
			t.Fatal(err)
		}
		f.saveMapping(p, targets[198:202]...)
	}
	f.binding(targets[0], "games-crew", "games", "namespace-a", role(first), role(second))
	targets[200].Departures["see"] = "new"
	targets[201].Departures["see"] = "new"
	targets[203].Unverified = map[string]bool{"see": true}
	targets[203].Definitions["see"] = "unverified"
	targets[204].Definitions = nil
	targets[205].TemplateRoles = nil
	targets[206].Definitions["see"] = "changed"
	// A current suspension beats the observation on that UID. The same
	// permission and UID in another origin, scope or epoch cannot suspend it.
	f.exec(`INSERT INTO access_template_suspensions(registration_uid,namespace_uid,server_uid,template_identity,permission_id,approval_epoch) VALUES
		('registration-a','namespace-a',?,?,'see',7),('registration-a','namespace-a',?,?,'see',7),
		('registration-a','namespace-a',?,?,'see',7),('registration-a','namespace-a',?,?,'see',6),
		('registration-b','namespace-a',?,?,'see',7),('registration-a','namespace-b',?,?,'see',7)`,
		targets[198].UID, first, targets[201].UID, second, targets[202].UID, second,
		targets[202].UID, first, targets[202].UID, first, targets[202].UID, first)
	f.exec(`INSERT INTO access_template_observations(registration_uid,namespace_uid,server_uid,template_identity,permission_id,approval_epoch,departure)
		VALUES('registration-a','namespace-a',?,?,'see',6,'old')`, targets[202].UID, first)
	_, onePage := inventoryReads(t, f, targets[:policyBatchSize])
	got, queries := inventoryReads(t, f, targets)
	// Membership, Blocks, inherited roles, reviews and permissions, sparse
	// history, and contributions each require one query per additional page.
	pages := (len(targets) + policyBatchSize - 1) / policyBatchSize
	_, single := inventoryReads(t, f, targets[:1])
	// Both paths read three actor inputs. A point query joins approval
	// history directly, while the page reads it once for all its UIDs.
	if single != 8 || onePage != 9 || queries > onePage+6*(pages-1) {
		t.Fatalf("published policy reads grew per UID or origin: single=%d page=%d all=%d", single, onePage, queries)
	}
	for _, i := range []int{0, 1, 11, 198, 199, 200, 201, 202, 203, 204, 205, 206, 399, 400, 1999} {
		s := got[i]
		assertInventoryPoint(t, f, s)
		want := Permitted
		switch i {
		case 11, 198, 200, 201, 203, 204, 205, 206:
			want = Denied
		}
		status(t, s, req("server.view"), want)
		var pending []Suspension
		if i == 200 || i == 206 {
			pending = []Suspension{{Permission: "see", Epoch: epoch}}
		}
		if !reflect.DeepEqual(s.Mismatches, pending) {
			t.Fatalf("unexpected suspension work at %d: %+v", i, s.Mismatches)
		}
	}
	// A final read under a new transaction must observe a withdrawal, even
	// when both origins still declare the same permission and effective role.
	f.saveMapping(emptyPublication(first))
	after, _ := inventoryReads(t, f, targets[:2])
	status(t, after[0], req("server.view"), Denied)
	status(t, after[1], req("server.view"), Permitted)
	if got[0].SameAuthority(after[0]) || !got[1].SameAuthority(after[1]) {
		t.Fatal("a withdrawal must invalidate only its own template")
	}
}

func TestInventoryChecksApprovalsBeforeGrantDecoding(t *testing.T) {
	f := inventoryPolicy(t)
	targets := []Target{target("one"), target("two")}
	for i := range targets {
		targets[i].Template = "reviewed"
		targets[i].Definitions = map[string]string{"view": "v1"}
	}
	f.exec(`INSERT INTO access_template_permissions(template_identity,permission_id,definition,grant_json,approval_epoch)
		VALUES('reviewed','view','v1','invalid',1)`)
	f.exec(`INSERT INTO access_template_suspensions(registration_uid,namespace_uid,server_uid,template_identity,permission_id,approval_epoch)
		VALUES('registration-a','namespace-a',?,'reviewed','view',1)`, targets[0].UID)
	targets[1].Unverified = map[string]bool{"view": true}
	got, _ := inventoryReads(t, f, targets)
	for _, s := range got {
		assertInventoryPoint(t, f, s)
		status(t, s, req("server.view"), Denied)
	}
	reject := func(message string) {
		t.Helper()
		if items, err := LoadInventoryIn(t.Context(), f.replica.DB, alex, targets); err == nil || !strings.Contains(err.Error(), message) || items != nil {
			t.Fatalf("expected no authority and %q, got %d rows, %v", message, len(items), err)
		}
	}
	targets[1].Unverified = nil
	reject("decode approved permission")
	f.exec("DELETE FROM access_template_permissions")
	f.exec("INSERT INTO access_template_reviews(template_identity,policy) VALUES('reviewed','invalid')")
	reject("decode template review")
}

func TestInventoryAppliesReviewedSelectorsAndBaseContributionsPerUID(t *testing.T) {
	f := inventoryPolicy(t)
	a, b := target("direct"), target("inherited")
	a.Template, b.Template = fileOrigin, fileOrigin
	a.Definitions = map[string]string{"config": "v2"}
	b.Definitions = map[string]string{"config": "v2"}
	f.saveMapping(f.nextMapping(fileMapping("v1", "files.read", "config", "subtree"), 1))
	p := f.nextMapping(fileMapping("v2", "files.read", "config/public", "subtree"), 2)
	p.Declared[sa.Viewer] = []string{"config"}
	f.saveMapping(p)
	// An earlier custom selection keeps only its reviewed overlap. A second
	// server obtains the same permission through a live base role contribution.
	f.direct(a, "", sa.Grant{Action: "server.view"}, sa.Grant{Action: "files.read",
		TemplatePermission: &sa.PermissionReference{Template: fileOrigin, ID: "config", Definition: "v1"}})
	f.direct(b, sa.Viewer)
	got, _ := inventoryReads(t, f, []Target{a, b})
	for i, s := range got {
		assertInventoryPoint(t, f, s)
		d := checkedPath(t, s, "config/public/server.txt", true)
		checkedPath(t, s, "config/private.txt", false)
		if len(d.Grants) != 1 || d.Grants[0].Kind != []string{"direct-grant", "declared"}[i] || d.Grants[0].Definition != "v2" {
			t.Fatalf("wrong reviewed grant for %s: %+v", s.Target.Name, d.Grants)
		}
	}
	f.exec("UPDATE access_template_permissions SET approval_epoch=3 WHERE template_identity=?", fileOrigin)
	if items, err := LoadInventoryIn(t.Context(), f.replica.DB, alex, []Target{a, b}); err == nil || !strings.Contains(err.Error(), "differs from its template review") || items != nil {
		t.Fatalf("accepted review with changed epoch: %d rows, %v", len(items), err)
	}
}
