package dbtest

import (
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

func TestWriteTriggersStayInTheirStoreAndTransaction(t *testing.T) {
	ctx := t.Context()
	first, second := Open(ctx, t, ":memory:"), Open(ctx, t, ":memory:")
	const insert = "INSERT INTO config(key,value) VALUES('probe','saved')"
	const match = "NEW.key='probe'"
	const mirror = "INSERT INTO config(key,value) VALUES('observed',NEW.value)"
	removeFirst := AfterWrite(ctx, t, first, "INSERT", "config", match, mirror)
	AfterWrite(ctx, t, second, "INSERT", "config", match, mirror)
	check := func(q db.Reader, want int) {
		t.Helper()
		var got int
		if err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM config WHERE key IN ('probe','observed') AND value='saved'").Scan(&got); err != nil || got != want {
			t.Fatalf("found %d probe and trigger rows, want %d: %v", got, want, err)
		}
	}

	tx, err := first.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, insert); err != nil {
		t.Fatal(err)
	}
	check(tx, 2)
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	check(first.DB, 0)

	// Identically named triggers live in independent stores. Removing one
	// must leave the other active, including after a failed write and retry.
	removeFirst()
	const failure = "can't save probe"
	allow := RejectWrites(ctx, t, second, "INSERT", "config", match, failure)
	if _, err := first.DB.ExecContext(ctx, insert); err != nil {
		t.Fatal(err)
	}
	check(first.DB, 1)
	if _, err := second.DB.ExecContext(ctx, insert); err == nil || !strings.Contains(err.Error(), failure) {
		t.Fatalf("expected the injected write failure: %v", err)
	}
	check(second.DB, 0)
	allow()
	if _, err := second.DB.ExecContext(ctx, insert); err != nil {
		t.Fatal(err)
	}
	check(second.DB, 2)
	check(first.DB, 1)
}
