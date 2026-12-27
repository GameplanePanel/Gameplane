package reset

import (
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/db"
)

func TestRecoveryAuditPositionDistinguishesPrunedAndTruncatedChains(t *testing.T) {
	ctx := t.Context()
	s, err := db.Open(ctx, "sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	read := func() (int64, string) {
		t.Helper()
		id, hash, err := recoveryAuditPosition(ctx, s.DB)
		if err != nil {
			t.Fatal(err)
		}
		return id, hash
	}
	if id, hash := read(); id != 0 || hash != "" {
		t.Fatal("a fresh installation must have an empty audit position")
	}
	chain := audit.New(s)
	logEvent := func() {
		t.Helper()
		if err := chain.WriteSyncAs(ctx, "admin", "POST", "/auth/login", "", "", 200); err != nil {
			t.Fatal(err)
		}
	}
	logEvent()
	id, hash := read()
	if id <= 0 || len(hash) != 64 {
		t.Fatal("missing audit event")
	}
	reject := func(query string) {
		t.Helper()
		tx, err := s.DB.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
		if _, _, err := recoveryAuditPosition(ctx, tx); err == nil {
			t.Fatalf("accepted damaged audit evidence after %s", query)
		}
	}
	reject("DELETE FROM audit_events")
	reject("UPDATE audit_events SET hash=NULL")
	reject("UPDATE config SET value='{}' WHERE key='audit.head'")
	reject("DELETE FROM config WHERE key='audit.head'")
	if n, err := chain.Prune(ctx, time.Now().Add(time.Hour)); err != nil || n != 1 {
		t.Fatalf("full retention sweep removed %d rows: %v", n, err)
	}
	if got, digest := read(); got != id || digest != hash {
		t.Fatal("full retention changed the recorded audit position")
	}
	observed := RecoveryCheckpoint{Version: checkpointVersion, Boundary: "fresh", Policy: hash, AuditID: id, AuditHash: hash}
	legacy := observed
	legacy.AuditID, legacy.AuditHash = 0, ""
	if observed.Verify(legacy) == nil {
		t.Fatal("verified an older checkpoint with no retained audit evidence")
	}
	reject("DELETE FROM config WHERE key='audit.checkpoint'")
	reject("DELETE FROM config WHERE key='audit.head'")
	reject("UPDATE config SET value='invalid' WHERE key='audit.checkpoint'")
	reject("UPDATE config SET value='{\"id\":42,\"hash\":\"other\"}' WHERE key='audit.checkpoint'")
	logEvent()
	if got, digest := read(); got <= id || digest == hash {
		t.Fatal("new audit activity did not advance a pruned position")
	}
	reject("DELETE FROM audit_events")
}
