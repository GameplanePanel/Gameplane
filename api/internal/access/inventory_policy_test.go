package access

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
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

func TestInventoryPolicySharesOnlyTheActorInsideOneRead(t *testing.T) {
	f := newPolicy(t)
	ctx := t.Context()
	load := func(targets []Target) ([]Snapshot, int) {
		t.Helper()
		tx, err := f.replica.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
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
	targets := make([]Target, 200)
	for i := range targets {
		targets[i] = target(fmt.Sprintf("world-%03d", i))
	}
	_, one := load(targets[:1])
	_, all := load(targets)
	// In the absence of direct or inherited grants, only the per-UID
	// membership and Block lookups should scale with the number of rows.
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
