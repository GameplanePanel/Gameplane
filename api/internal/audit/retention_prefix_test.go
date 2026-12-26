package audit

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestSQLiteAuditRetention(t *testing.T) {
	retentionPrefixes(t, newStore)
}

func retentionPrefixes(t *testing.T, create func(*testing.T) *db.Store) {
	base := time.Date(2026, 3, 4, 15, 0, 0, 0, time.UTC)
	seconds := base.Format(time.RFC3339)
	nanos := base.Add(time.Nanosecond).Format(time.RFC3339Nano)
	half := base.Add(time.Second / 2).Format(time.RFC3339Nano)
	old := base.Add(-time.Minute).Format(time.RFC3339)
	record := func(t *testing.T, a *Auditor, stamps ...string) {
		t.Helper()
		ctx := withAttribution(t.Context())
		id := scope.WorkloadIdentity{Cluster: "local", Namespace: "games", RegistrationUID: "registration", NamespaceUID: "namespace"}
		AttributeServer(ctx, id, "power.start", "private-name", "server-uid")
		for _, stamp := range stamps {
			if err := a.insertChainedEvent(ctx, Event{TS: stamp, Actor: "alex", Method: "POST", Path: "/servers/private-name:start", Status: 202}); err != nil {
				t.Fatal(err)
			}
		}
	}
	assertRows := func(t *testing.T, a *Auditor, want ...string) {
		t.Helper()
		ctx := t.Context()
		result, err := a.Verify(ctx)
		if err != nil || !result.OK || result.Checked != int64(len(want)) {
			t.Fatalf("remaining chain %+v, want %d rows: %v", result, len(want), err)
		}
		var got []string
		if err := a.Stream(ctx, StreamFilter{}, func(e Event) error {
			got = append(got, e.TS)
			return nil
		}); err != nil || !slices.Equal(got, want) {
			t.Fatalf("timestamps %q, want %q: %v", got, want, err)
		}
		var indexed, linked int
		err = a.db.DB.QueryRowContext(ctx, `SELECT COUNT(*),COUNT(e.id) FROM audit_scope_targets s LEFT JOIN audit_events e ON e.id=s.event_id`).Scan(&indexed, &linked)
		if err != nil || indexed != len(want) || linked != indexed {
			t.Fatalf("attributions indexed=%d linked=%d want %d: %v", indexed, linked, len(want), err)
		}
	}
	prune := func(t *testing.T, a *Auditor, cutoff time.Time, want int64) {
		t.Helper()
		got, err := a.Prune(t.Context(), cutoff)
		if err != nil || got != want {
			t.Fatalf("prune before %v removed %d, want %d: %v", cutoff, got, want, err)
		}
	}
	t.Run("mixed precision clock skew and legacy row", func(t *testing.T) {
		store := create(t)
		ctx := t.Context()
		if store.Driver == "sqlite" {
			if _, err := store.DB.ExecContext(ctx, "PRAGMA foreign_keys=OFF"); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := store.DB.ExecContext(ctx, `INSERT INTO audit_events(ts,actor,method,path,status) VALUES('2026-03-04 14:58:00','legacy','POST','/x',200)`); err != nil {
			t.Fatal(err)
		}
		a := New(store)
		record(t, a, old, seconds, nanos, half, old)
		for _, tc := range []struct {
			since, until string
			want         []string
		}{
			{seconds, seconds, []string{seconds}},
			{seconds, nanos, []string{seconds, nanos}},
			{nanos, "2026-03-04T16:00:00.50+01:00", []string{nanos, half}},
			{"2026-03-04T14:58:00Z", "2026-03-04T14:58:00Z", []string{"2026-03-04 14:58:00"}},
		} {
			var stamps []string
			err := a.Stream(ctx, StreamFilter{Since: tc.since, Until: tc.until}, func(e Event) error {
				stamps = append(stamps, e.TS)
				return nil
			})
			if err != nil || !slices.Equal(stamps, tc.want) {
				t.Fatalf("filter %s to %s returned %q, want %q: %v", tc.since, tc.until, stamps, tc.want, err)
			}
		}
		prune(t, a, base, 2)
		assertRows(t, a, seconds, nanos, half, old)
		prune(t, a, base.Add(time.Nanosecond), 1)
		assertRows(t, a, nanos, half, old)
		prune(t, a, base.Add(time.Second/2), 1)
		assertRows(t, a, half, old)
		prune(t, a, base.Add(time.Second), 2)
		assertRows(t, a)
		record(t, a, nanos)
		assertRows(t, a, nanos)
	})
	t.Run("unknown age stops the prefix", func(t *testing.T) {
		a := New(create(t))
		const uncertain = "2026-03-04T12:00:00.1111111111Z"
		record(t, a, old, uncertain, old, "not-a-date")
		prune(t, a, base, 1)
		prune(t, a, base.Add(time.Hour), 0)
		assertRows(t, a, uncertain, old, "not-a-date")
	})
	t.Run("corruption cannot become a trusted checkpoint", func(t *testing.T) {
		a := New(create(t))
		record(t, a, old, old, half)
		if _, err := a.db.DB.ExecContext(t.Context(), "UPDATE audit_events SET actor='changed' WHERE id=(SELECT MIN(id) FROM audit_events)"); err != nil {
			t.Fatal(err)
		}
		if deleted, err := a.Prune(t.Context(), base); err == nil || deleted != 0 {
			t.Fatalf("prune accepted a corrupt chain: %d, %v", deleted, err)
		}
		if _, ok, err := a.db.ConfigValue(t.Context(), chainConfigKey); err != nil || ok {
			t.Fatalf("untrusted checkpoint written: %t, %v", ok, err)
		}
		var count int
		if err := a.db.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM audit_scope_targets").Scan(&count); err != nil || count != 3 {
			t.Fatalf("prune changed index before verification: %d, %v", count, err)
		}
	})
	t.Run("cleared genesis hash cannot masquerade as legacy", func(t *testing.T) {
		a := New(create(t))
		ctx := t.Context()
		record(t, a, old, half, old)
		if _, err := a.db.DB.ExecContext(ctx, `UPDATE audit_events SET hash=NULL,prev_hash=NULL WHERE id=(SELECT MIN(id) FROM audit_events)`); err != nil {
			t.Fatal(err)
		}
		if deleted, err := a.Prune(ctx, base); err == nil || deleted != 0 {
			t.Fatalf("detached retained successor after pruning %d: %v", deleted, err)
		}
		var remain int
		if err := a.db.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_events e JOIN audit_scope_targets s ON s.event_id=e.id`).Scan(&remain); err != nil || remain != 3 {
			t.Fatalf("retention erased evidence: %d %v", remain, err)
		}
		if _, ok, err := a.db.ConfigValue(ctx, chainConfigKey); err != nil || ok {
			t.Fatalf("cleared genesis became checkpoint: %t %v", ok, err)
		}
	})
	t.Run("webhook accounting follows the eligible prefix", func(t *testing.T) {
		store := create(t)
		sink := NewDurableWebhookSink("https://webhook.invalid", "", store)
		keep := New(store, WithWebhookSink(sink), WithRetentionKeepUndelivered(true))
		record(t, keep, old, old, half, old)
		var first int64
		if err := store.DB.QueryRowContext(t.Context(), "SELECT MIN(id) FROM audit_events").Scan(&first); err != nil {
			t.Fatal(err)
		}
		if _, err := store.DB.ExecContext(t.Context(), "UPDATE config SET value=? WHERE key=?", webhookCursor{LastID: first}.encode(), webhookCursorKey); err != nil {
			t.Fatal(err)
		}
		dropped, retained := counterValue(t, "dropped"), counterValue(t, "retained")
		prune(t, keep, base, 1)
		assertRows(t, keep, old, half, old)
		if got := counterValue(t, "retained") - retained; got != 1 {
			t.Fatalf("retained %v, want 1", got)
		}
		remove := New(store, WithWebhookSink(sink))
		prune(t, remove, base, 1)
		assertRows(t, remove, half, old)
		if got := counterValue(t, "dropped") - dropped; got != 1 {
			t.Fatalf("dropped %v, want 1", got)
		}
	})
	t.Run("head cannot be missing or stale", func(t *testing.T) {
		store := create(t)
		ctx := t.Context()
		a := New(store)
		record(t, a, old)
		saved, ok, err := store.ConfigValue(ctx, headConfigKey)
		if err != nil || !ok {
			t.Fatal("first audit head missing", err)
		}
		record(t, a, old)
		for _, raw := range []string{saved, ""} {
			if raw == "" {
				_, err = store.DB.ExecContext(ctx, "DELETE FROM config WHERE key=?", headConfigKey)
			} else {
				_, err = store.DB.ExecContext(ctx, "UPDATE config SET value=? WHERE key=?", raw, headConfigKey)
			}
			if err != nil {
				t.Fatal(err)
			}
			if got, err := a.Verify(ctx); err != nil || got.OK {
				t.Fatalf("accepted stale or missing head: %+v %v", got, err)
			}
			if n, err := a.Prune(ctx, base); err == nil || n != 0 {
				t.Fatalf("pruned with unverified head: %d %v", n, err)
			}
			var left int
			if err := store.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM audit_events").Scan(&left); err != nil || left != 2 {
				t.Fatalf("refusal lost history: %d %v", left, err)
			}
		}
	})
	t.Run("full prune requires exact anchors", func(t *testing.T) {
		store := create(t)
		ctx := t.Context()
		a := New(store)
		record(t, a, old, old)
		prune(t, a, base, 2)
		assertRows(t, a)
		raw, ok, err := store.ConfigValue(ctx, chainConfigKey)
		if err != nil || !ok {
			t.Fatal("retention checkpoint missing", err)
		}
		for _, changed := range []string{
			`{"id":1,"hash":"` + strings.Repeat("0", 64) + `"}`,
			strings.Replace(raw, `{"id":`, `{"ID":1,"id":`, 1),
		} {
			if _, err := store.DB.ExecContext(ctx, "UPDATE config SET value=? WHERE key=?", changed, chainConfigKey); err != nil {
				t.Fatal(err)
			}
			if got, err := a.Verify(ctx); err == nil && got.OK {
				t.Fatal("accepted a changed or ambiguous retention checkpoint")
			}
		}
	})
	t.Run("legacy records may only precede the chain", func(t *testing.T) {
		store := create(t)
		ctx := t.Context()
		a := New(store)
		record(t, a, old)
		if _, err := store.DB.ExecContext(ctx, "INSERT INTO audit_events(ts,actor,method,path,status) VALUES(?,'legacy','POST','/x',200)", old); err != nil {
			t.Fatal(err)
		}
		if got, err := a.Verify(ctx); err != nil || got.OK || got.Checked != 2 {
			t.Fatalf("hashless event after a verified row: %+v %v", got, err)
		}
	})
	t.Run("pre-scope database", func(t *testing.T) {
		store := create(t)
		if _, err := store.DB.ExecContext(t.Context(), "DROP TABLE audit_scope_targets"); err != nil {
			t.Fatal(err)
		}
		a := New(store)
		if err := a.insertChainedEvent(t.Context(), Event{TS: old, Method: "POST", Path: "/old", Status: 200}); err != nil {
			t.Fatal(err)
		}
		prune(t, a, base, 1)
		if result, err := a.Verify(t.Context()); err != nil || !result.OK || result.Checked != 0 {
			t.Fatalf("legacy retention %+v: %v", result, err)
		}
	})
	t.Run("multiple batches of expired history", func(t *testing.T) {
		store := create(t)
		ctx := t.Context()
		if _, err := store.DB.ExecContext(ctx, `INSERT INTO audit_events(ts,actor,method,path,status) VALUES(?,'legacy','POST','/x',200)`, old); err != nil {
			t.Fatal(err)
		}
		for range 8 {
			if _, err := store.DB.ExecContext(ctx, `INSERT INTO audit_events(ts,actor,method,path,status) SELECT ts,actor,method,path,status FROM audit_events`); err != nil {
				t.Fatal(err)
			}
		}
		a := New(store)
		record(t, a, old, half, old)
		prune(t, a, base, 257)
		assertRows(t, a, half, old)
	})
	t.Run("failure rolls back checkpoint and scoped history", func(t *testing.T) {
		store := create(t)
		ctx := t.Context()
		a := New(store)
		record(t, a, old, half)
		for _, q := range []string{
			"CREATE TABLE protected_audit(event_id BIGINT REFERENCES audit_events(id))",
			"INSERT INTO protected_audit(event_id) SELECT MIN(id) FROM audit_events",
		} {
			if _, err := store.DB.ExecContext(ctx, q); err != nil {
				t.Fatal(err)
			}
		}
		if store.Driver == "sqlite" {
			if _, err := store.DB.ExecContext(ctx, "PRAGMA foreign_keys=ON"); err != nil {
				t.Fatal(err)
			}
		}
		if n, err := a.Prune(ctx, base); err == nil || n != 0 {
			t.Fatalf("expected protected deletion to fail: %d %v", n, err)
		}
		if _, ok, err := store.ConfigValue(ctx, chainConfigKey); err != nil || ok {
			t.Fatalf("checkpoint persisted despite failed deletion: %t %v", ok, err)
		}
		assertRows(t, a, old, half)
	})
}
