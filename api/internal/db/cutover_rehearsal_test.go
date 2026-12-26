package db_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/reset"
)

func TestCutoverGateReportsDatabaseErrors(t *testing.T) {
	ctx := t.Context()
	s, err := db.Open(ctx, "sqlite", "file:"+filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	fresh, migrated, err := s.ResetSchema(canceled, s.DB)
	if fresh || migrated || !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "locate schema migrations table") {
		t.Fatalf("canceled inspection returned fresh=%v migrated=%v err=%v", fresh, migrated, err)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, "DELETE FROM access_reset_state WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	err = s.PrepareServing(ctx)
	if !errors.Is(err, sql.ErrNoRows) || !strings.Contains(err.Error(), "read access reset state") {
		t.Fatalf("missing access reset state: %v", err)
	}
}

func TestSQLiteAccessCutover(t *testing.T) {
	open := func(path string) *db.Store {
		s, err := db.Open(t.Context(), "sqlite", "file:"+path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	s := open(filepath.Join(t.TempDir(), "panel.db"))
	rehearseAccessCutover(t, s, func() func() *db.Store {
		path := filepath.Join(t.TempDir(), "pre-reset.db")
		if _, err := s.DB.ExecContext(t.Context(), "VACUUM INTO ?", path); err != nil {
			t.Fatal(err)
		}
		return func() *db.Store { return open(path) }
	})
}

func rehearseAccessCutover(t *testing.T, s *db.Store, backup func() func() *db.Store) {
	t.Helper()
	ctx := t.Context()
	db.PrepareAccessPredecessor(t, s)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := s.DB.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	exec("INSERT INTO roles(name,description,builtin) VALUES ('assigned-servers-only','previous custom role',0),('write-only','manual override',0)")
	exec("INSERT INTO role_permissions(role_name,permission) VALUES ('write-only','servers:write')")
	for i, p := range []struct{ name, role, source string }{{"root", "admin", "manual"}, {"alex", "assigned-servers-only", "manual"}, {"lead", "write-only", "manual"}, {"owner", "assigned-servers-only", "sso"}, {"ambiguous", "viewer", "manual"}, {"unbound-admin", "admin", "manual"}} {
		id := i + 1
		exec("INSERT INTO users(id,username,role,role_source) VALUES (?,?,?,?)", id, p.name, p.role, p.source)
		if p.name != "ambiguous" && p.name != "unbound-admin" {
			exec("INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace) VALUES (?,?,'local','*')", id, p.role)
		}
	}
	exec("INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace) VALUES (3,'operator','remote','*'),(5,'operator','local','*')")
	const session = "opaque-admin-session"
	cookie := reset.BrowserSession(session)
	sum := sha256.Sum256([]byte(session))
	password, err := auth.HashPassword(ctx, "rehearsal-existing-admin-password")
	if err != nil {
		t.Fatal(err)
	}
	exec("UPDATE users SET pw_hash=? WHERE id=1", password)
	exec("INSERT INTO sessions(token,user_id,csrf_token,expires_at) VALUES (?,1,'csrf',?)", hex.EncodeToString(sum[:]), time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
	if err := audit.New(s).WriteSyncAs(ctx, "root", "POST", "/auth/login", "", "", 200); err != nil {
		t.Fatal(err)
	}
	input := []reset.Scope{{Cluster: "local", Registration: "cluster1", Namespace: "games", NamespaceUID: "ns1", Servers: []reset.Server{{Name: "survival", UID: "server1", Owner: "4", Collaborators: []string{"2", "4", "missing"}}}}, {Cluster: "remote", Registration: "reg2", Namespace: "*", Unknown: true}}
	input[0].Unknown = true // the fenced partial list still identified survival by UID
	report, err := reset.Inspect(ctx, s, cookie, input)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.People) != 6 || len(report.Items) != 7 || report.People[4].Bound || !report.People[0].Expands || len(report.People[2].MissingViews) == 0 || len(report.People[3].Owned) != 1 {
		t.Fatalf("unexpected dry run %+v", report)
	}
	dormant := report.People[5]
	if dormant.Name != "unbound-admin" || dormant.Bound || !dormant.Expands || report.People[4].Expands || !slices.Contains(dormant.Permissions, "*") {
		t.Fatalf("ambiguous non-admin or dormant administrator impact: %+v", report.People[4:])
	}
	var reviewed int
	for _, item := range report.Items {
		switch {
		case item.Source == "supplemental" && item.Subject == 3:
			if !item.Unknown || item.Registration != "reg2" || !item.Future ||
				!slices.Contains(item.PriorPermissions, "backups:restore") ||
				!slices.Equal(item.Permissions, []string{"servers:write"}) || len(item.MissingViews) == 0 {
				t.Fatalf("missing remote losses, surviving rights or view requirements: %+v", item)
			}
			reviewed++
		case item.Source == "collaborator" && item.Subject == 4:
			if !item.RetainsOwner || item.UID != "server1" ||
				!slices.Equal(item.PriorRouteKeys, []string{"servers:console", "servers:read", "servers:write"}) {
				t.Fatalf("missing former route coverage and retained ownership: %+v", item)
			}
			reviewed++
		}
	}
	if reviewed != 2 {
		t.Fatalf("found %d of the two independently retained sources", reviewed)
	}
	if _, err := reset.Inspect(ctx, s, reset.BrowserSession("invalid"), input); err == nil {
		t.Fatal("unauthenticated dry run disclosed review inventory")
	}
	again, err := reset.Inspect(ctx, s, cookie, input)
	if err != nil || again.Digest != report.Digest {
		t.Fatalf("dry run changed state: %v", err)
	}
	if !errors.Is(s.PrepareServing(ctx), db.ErrResetRequired) {
		t.Fatal("old database must remain untouched until activation")
	}
	restore := backup()
	f := reset.Fence{Window: "cutover", Digest: report.Digest, OldReadersDrained: true, WritersIsolated: true, BackupSHA256: strings.Repeat("a", 64), AuditID: report.AuditID, AuditHash: report.AuditHash}
	if _, err := reset.Activate(ctx, s, cookie, input, f, f.BackupSHA256); err == nil {
		t.Fatal("ambiguous primary was not resolved")
	}
	f.ConfirmPrimary = []int64{5}
	if _, err := reset.Activate(ctx, s, cookie, input, f, f.BackupSHA256); err == nil || !strings.Contains(err.Error(), "account 6") {
		t.Fatalf("missing individual confirmation of dormant administrator: %v", err)
	}
	f.ConfirmPrimary = append(f.ConfirmPrimary, 6)
	unfenced := f
	unfenced.OldReadersDrained = false
	if _, err := reset.Activate(ctx, s, cookie, input, unfenced, f.BackupSHA256); err == nil {
		t.Fatal("unfenced activation")
	}
	stale := f
	stale.AuditID++
	if _, err := reset.Activate(ctx, s, cookie, input, stale, f.BackupSHA256); err == nil {
		t.Fatal("stale audit position")
	}
	// An interrupted activation must also roll back the binding-table rewrite.
	cutover, err := s.BeginAccessReset(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, migrated, err := s.ResetSchema(ctx, cutover); err != nil || !migrated {
		_ = cutover.Rollback()
		t.Fatalf("migration was not visible inside activation: %v", err)
	}
	if err := cutover.Rollback(); err != nil {
		t.Fatal(err)
	}
	if _, migrated, err := s.ResetSchema(ctx, s.DB); err != nil || migrated {
		t.Fatalf("interrupted activation committed the new bindings: %v", err)
	}
	// A previous binary may already have committed an inactive schema.
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(s.PrepareServing(ctx), db.ErrResetRequired) {
		t.Fatal("partial activation served traffic")
	}
	afterSchema, err := reset.Inspect(ctx, s, cookie, input)
	if err != nil || afterSchema.Digest != report.Digest {
		t.Fatalf("migration changed the reviewed access fence: %v", err)
	}
	checkInactiveCutover(t, s, cookie, input, f)
	// The recorded head and latest hash still match. The event itself must
	// also be intact before committing any replacement policy.
	exec("UPDATE audit_events SET actor='changed' WHERE id=?", f.AuditID)
	if changed, err := reset.Activate(ctx, s, cookie, input, f, f.BackupSHA256); changed || err == nil || !strings.Contains(err.Error(), "audit history") {
		t.Fatalf("accepted damaged activation history: %v", err)
	}
	exec("UPDATE audit_events SET actor='root' WHERE id=?", f.AuditID)
	apply := func(store *db.Store, want bool) {
		t.Helper()
		changed, err := reset.Activate(ctx, store, cookie, input, f, f.BackupSHA256)
		if err != nil || changed != want {
			t.Fatalf("activate changed=%v want=%v err=%v", changed, want, err)
		}
	}
	apply(s, true)
	tampered := f
	tampered.AuditHash += "changed"
	if _, err := reset.Activate(ctx, s, cookie, input, tampered, f.BackupSHA256); err == nil {
		t.Fatal("accepted a retry with a different audit position")
	}
	tampered = f
	tampered.ConfirmPrimary = []int64{2}
	if _, err := reset.Activate(ctx, s, cookie, input, tampered, f.BackupSHA256); err == nil {
		t.Fatal("accepted different primary confirmations on retry")
	}
	if err := s.PrepareServing(ctx); err != nil {
		t.Fatal(err)
	}
	count := func(query string, want int) {
		t.Helper()
		var n int
		if err := s.DB.QueryRowContext(ctx, query).Scan(&n); err != nil || n != want {
			t.Fatalf("%s got %d want %d err=%v", query, n, want, err)
		}
	}
	count("SELECT COUNT(*) FROM user_role_bindings WHERE binding_kind='primary'", 6)
	count("SELECT COUNT(*) FROM user_role_bindings WHERE user_id=6 AND binding_kind='primary' AND role_name='admin' AND cluster='local' AND namespace='*'", 1)
	count("SELECT COUNT(*) FROM user_role_bindings WHERE binding_kind<>'primary'", 0)
	count("SELECT COUNT(*) FROM server_access_memberships", 0)
	count("SELECT COUNT(*) FROM access_reset_review WHERE disposition='pending'", 7)
	count("SELECT COUNT(*) FROM roles WHERE name='assigned-servers-only' AND builtin=0", 1)
	count("SELECT COUNT(*) FROM users WHERE username='owner' AND role_source='sso'", 1)
	target := access.Target{Cluster: "local", RegistrationUID: "cluster1", Namespace: "games", NamespaceUID: "ns1", UID: "server1", Name: "survival", OwnerID: 4}
	visible := func(id int64, target access.Target) bool {
		snap, err := access.Load(ctx, s, id, target)
		if err != nil {
			t.Fatal(err)
		}
		return snap.Decide(access.Request{Action: "server.view", Operation: access.Projection("server.view")}, (access.Server{Target: target}).Gates(auth.WithUser(ctx, &auth.User{ID: id}))).Status == access.Permitted
	}
	if visible(2, target) || !visible(4, target) {
		t.Fatal("retired collaborator or independently retained owner incorrect")
	}
	future := target
	future.Cluster, future.RegistrationUID, future.UID = "remote", "reg2", "future"
	if visible(3, future) {
		t.Fatal("retired supplemental row reached future server")
	}
	tx, err := s.BeginUserManagement(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	var reviewID string
	if err := tx.QueryRowContext(ctx, "SELECT id FROM access_reset_review WHERE subject_id=2").Scan(&reviewID); err != nil {
		t.Fatal(err)
	}
	if err := db.CheckReplacement(ctx, tx, reviewID, 4, 2, "collaborator", "cluster1", "ns1", "server1"); !errors.Is(err, db.ErrPendingAccessReview) {
		t.Fatal("delegate resolved pending review", err)
	}
	if err := db.CheckReplacement(ctx, tx, reviewID, 1, 2, "collaborator", "cluster1", "ns1", "replacement"); !errors.Is(err, db.ErrAccessConflict) {
		t.Fatal("replacement accepted", err)
	}
	if err := db.CheckReplacement(ctx, tx, reviewID, 1, 2, "collaborator", "cluster1", "ns1", "server1"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO server_access_memberships(user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants)
		VALUES (2,'local','games','survival','cluster1','ns1','server1','[{"action":"server.view"}]')`); err != nil {
		t.Fatal(err)
	}
	if err := db.ResolveReview(ctx, tx, reviewID, 1, "assigned"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	apply(s, false)
	if !visible(2, target) {
		t.Fatal("retry removed the new assignment")
	}
	replaced := target
	replaced.UID = "replacement"
	if visible(2, replaced) {
		t.Fatal("new assignment followed name reuse")
	}
	rehearseReturningInventory(t, s)
	if !visible(2, target) || visible(2, replaced) || visible(3, future) {
		t.Fatal("returning review changed effective rights")
	}
	stable, err := reset.Checkpoint(ctx, s, cookie, input)
	if err != nil {
		t.Fatal(err)
	}
	if err := stable.Verify(stable); err != nil {
		t.Fatal(err)
	}
	checkRecoveryCredentials(t, s, cookie, input, stable)
	exec("UPDATE audit_events SET actor='changed' WHERE id=?", f.AuditID)
	if _, err := reset.Checkpoint(ctx, s, cookie, input); err == nil || !strings.Contains(err.Error(), "audit history") {
		t.Fatalf("checkpoint accepted an altered event before the current head: %v", err)
	}
	exec("UPDATE audit_events SET actor='root' WHERE id=?", f.AuditID)
	exec("INSERT INTO member_account_invitations(user_id,issuer_id,registration_uid,namespace_uid,server_uid,email,session_epoch) VALUES (1,2,'r','n','s','',0)")
	for _, stale := range []reset.Credential{cookie, reset.LocalPassword("root", "rehearsal-existing-admin-password")} {
		if _, err := reset.Checkpoint(ctx, s, stale, input); err == nil {
			t.Fatal("accepted an unclaimed invitation as a recovery administrator")
		}
	}
	exec("DELETE FROM member_account_invitations WHERE user_id=1")
	exec("ALTER TABLE server_access_roles ADD COLUMN unrelated_metadata TEXT NOT NULL DEFAULT ''")
	if current, err := reset.Checkpoint(ctx, s, cookie, input); err != nil || current.Verify(stable) != nil {
		t.Fatalf("adding a non-policy column changed the recovery checkpoint: %v", err)
	}
	checkMismatch := func(change string) {
		t.Helper()
		current, err := reset.Checkpoint(ctx, s, cookie, input)
		if err != nil || current.Verify(stable) == nil {
			t.Fatalf("%s passed recovery verification: %v", change, err)
		}
	}
	exec("UPDATE access_reset_review SET server_uid='replacement' WHERE id=?", reviewID)
	checkMismatch("same review decision attached to a replacement server")
	exec("UPDATE access_reset_review SET server_uid='server1' WHERE id=?", reviewID)
	exec("INSERT INTO workload_permission_targets(role_name,permission,target_uid) VALUES ('write-only','servers:write','reg2')")
	checkMismatch("changed registration selection")
	exec("DELETE FROM workload_permission_targets WHERE role_name='write-only' AND permission='servers:write' AND target_uid='reg2'")
	exec("INSERT INTO access_template_observations(registration_uid,namespace_uid,server_uid,template_identity,permission_id,approval_epoch,departure) VALUES ('cluster1','ns1','server1','installation','save',1,'changed-rollout')")
	checkMismatch("changed template reapproval for a workload")
	exec("DELETE FROM access_template_observations WHERE server_uid='server1' AND template_identity='installation'")
	input[0].Servers[0].HistoryDigest = "different-rollout-history"
	checkMismatch("workload history replacement")
	input[0].Servers[0].HistoryDigest = ""
	reconciled, err := reset.Checkpoint(ctx, s, cookie, input)
	if err != nil || reconciled.Verify(stable) != nil {
		t.Fatalf("restoring the original review and policy failed verification: %v", err)
	}
	restoreReconciled := backup()
	// Restore the actual pre-upgrade image under the maintenance fence. Both
	// sources are excluded again and independently recorded later grants are
	// required before recovery verification permits reopening.
	s = restore()
	if !errors.Is(s.PrepareServing(ctx), db.ErrResetRequired) {
		t.Fatal("restored pre-reset database served")
	}
	apply(s, true)
	if visible(2, target) {
		t.Fatal("restored collaborator supplied access")
	}
	restored, err := reset.Checkpoint(ctx, s, cookie, input)
	if err != nil {
		t.Fatal(err)
	}
	if reflect.DeepEqual(stable, restored) || restored.Verify(stable) == nil {
		t.Fatal("unreconciled restoration passed")
	}
	t.Run("standalone credentials", func(t *testing.T) {
		checkStandaloneRecovery(t, s, cookie, input)
	})
	s = restoreReconciled()
	exec("DELETE FROM sessions WHERE user_id=1")
	if _, err := reset.Checkpoint(ctx, s, cookie, input); err == nil {
		t.Fatal("expired session accepted")
	}
	local := reset.LocalPassword("root", "rehearsal-existing-admin-password")
	verified, err := reset.Checkpoint(ctx, s, local, input)
	if err != nil || verified.Verify(stable) != nil {
		t.Fatalf("reconciled backup did not match after sessions expired: %v", err)
	}
	if _, err := reset.Checkpoint(ctx, s, reset.LocalPassword("root", "wrong"), input); err == nil {
		t.Fatal("incorrect recovery password accepted")
	}
	for _, raw := range []string{
		`{"providers":[{"kind":"local","enabled":true},{"kind":"local","enabled":false}]}`,
		`{"providers":[{"kind":"oidc","enabled":true,"issuer":"https://id.example"}]}`,
		`{"providers":[{"kind":"local","enabled":true}],"helmOverride":{"roleRules":123}}`,
		`{"providers":[{"kind":"local","enabled":true}],"providers":[]}`,
		`{"providers":null}`,
	} {
		exec("INSERT INTO config(key,value,updated_at) VALUES ('auth',?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", raw, db.NowTimestamp())
		if _, err := reset.Checkpoint(ctx, s, local, input); err == nil {
			t.Fatal("malformed sign-in settings authenticated the recovery password")
		}
		if enabled, issuers, err := s.EnabledSignIns(ctx, s.DB); err == nil || enabled || len(issuers) != 0 {
			t.Fatal("malformed settings allowed management sign-in")
		}
	}
	exec("INSERT INTO config(key,value,updated_at) VALUES ('auth',?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", `{"providers":[{"kind":"oidc","name":"corporate","clientID":"gameplane","enabled":true,"issuer":"https://id.example"}]}`, db.NowTimestamp())
	if _, err := reset.Checkpoint(ctx, s, local, input); err != nil {
		t.Fatalf("legacy configuration without an explicit local entry blocked recovery: %v", err)
	}
	if n, err := s.UsablePrimaryAdminCount(ctx, s.DB); err != nil || n != 1 {
		t.Fatalf("legacy configuration has %d usable admins, want one: %v", n, err)
	}
	exec("INSERT INTO config(key,value,updated_at) VALUES ('auth',?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", `{"providers":[{"kind":"local","enabled":false}]}`, db.NowTimestamp())
	if _, err := reset.Checkpoint(ctx, s, local, input); err == nil {
		t.Fatal("disabled local provider authenticated")
	}
	t.Logf("cutover, offline inventory, explicit reassignment, retry and restored-backup hold verified on %s (%s)", s.Driver, fmt.Sprint(len(report.Items))+" review items")
}
