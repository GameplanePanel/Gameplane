package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/reset"
)

func TestAccessResetRejectsAmbiguousInputs(t *testing.T) {
	const pathName = "input.json"
	path := filepath.Join(t.TempDir(), pathName)
	for _, tc := range []struct {
		name, raw string
		target    any
		valid     bool
	}{
		{"valid fence", `{"writersIsolated":true,"oldReadersDrained":true}`, &reset.Fence{}, true},
		{"valid checkpoint", `{"version":2,"boundary":"fresh"}`, &reset.RecoveryCheckpoint{}, true},
		{"contradictory assertions", `{"writersIsolated":false,"WritersIsolated":true}`, &reset.Fence{}, false},
		{"duplicate checkpoint version", `{"version":1,"version":2}`, &reset.RecoveryCheckpoint{}, false},
		{"escaped duplicate field", `{"auditHash":"a","audit\u0048ash":"b"}`, &reset.Fence{}, false},
		{"unknown assertion", `{"writesIsolated":true}`, &reset.Fence{}, false},
		{"untyped input", "null", &reset.Fence{}, false},
		{"second JSON value", "{} {}", &reset.RecoveryCheckpoint{}, false},
		{"invalid UTF-8", `{"window":"` + "\xff" + `"}`, &reset.Fence{}, false},
		{"oversized", `{}` + strings.Repeat(" ", 1<<20), &reset.Fence{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tc.raw), 0600); err != nil {
				t.Fatal(err)
			}
			if err := loadResetInput(path, tc.target); (err == nil) != tc.valid {
				t.Fatalf("valid=%v, error=%v", tc.valid, err)
			}
		})
	}
	var out bytes.Buffer
	err := runAccessReset(t.Context(), []string{"activate", "unexpected", "--db-dsn=unused"}, strings.NewReader(""), &out)
	if err == nil || !strings.Contains(err.Error(), "positional arguments") || out.Len() != 0 {
		t.Fatalf("ignored trailing arguments: %v", err)
	}
}

func TestResetRefusesUnusableBackupEvenWithMatchingDigest(t *testing.T) {
	live := sqliteStreamStore(t)
	var dsn string
	var index int
	var name string
	if err := live.DB.QueryRowContext(t.Context(), "PRAGMA database_list").Scan(&index, &name, &dsn); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "backup")
	check := func(store *db.Store, file string, f reset.Fence, wantOK bool) {
		t.Helper()
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		hash := sha256.Sum256(data)
		f.BackupSHA256 = hex.EncodeToString(hash[:])
		_, err = verifyResetBackup(t.Context(), file, dsn, store, f, nil)
		if (err == nil) != wantOK {
			t.Fatalf("driver %s, expected valid=%v: %v", store.Driver, wantOK, err)
		}
	}
	if err := audit.New(live).WriteSyncAs(t.Context(), "admin", "POST", "/auth/login", "", "", 200); err != nil {
		t.Fatal(err)
	}
	var fence reset.Fence
	if err := live.DB.QueryRowContext(t.Context(), "SELECT id,hash FROM audit_events ORDER BY id DESC LIMIT 1").Scan(&fence.AuditID, &fence.AuditHash); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"x", "SQLite format 3\x00", "PGDMP\x01"} {
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		check(live, path, fence, false)
		check(&db.Store{Driver: "postgres"}, path, fence, false)
	}
	check(live, dsn, fence, false)
	copyPath := filepath.Join(t.TempDir(), "copy.db")
	if _, err := live.DB.ExecContext(t.Context(), "VACUUM INTO ?", copyPath); err != nil {
		t.Fatal(err)
	}
	check(live, copyPath, reset.Fence{AuditID: fence.AuditID + 1, AuditHash: fence.AuditHash}, false)
	check(live, copyPath, reset.Fence{AuditID: fence.AuditID, AuditHash: strings.Repeat("0", 64)}, false)
	check(live, copyPath, fence, true)
	if _, err := live.DB.ExecContext(t.Context(), "DELETE FROM config WHERE key='audit.head'"); err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(t.TempDir(), "missing-anchor.db")
	if _, err := live.DB.ExecContext(t.Context(), "VACUUM INTO ?", path); err != nil {
		t.Fatal(err)
	}
	check(live, path, fence, false)
}

func TestActivationBackupRequiresIndependentAuditEvidence(t *testing.T) {
	live := sqliteStreamStore(t)
	path := filepath.Join(t.TempDir(), "empty.db")
	if _, err := live.DB.ExecContext(t.Context(), "VACUUM INTO ?", path); err != nil {
		t.Fatal(err)
	}
	for _, driver := range []string{"sqlite", "postgres"} {
		for _, f := range []reset.Fence{
			{}, {AuditID: -1, AuditHash: strings.Repeat("a", 64)},
			{AuditID: 1}, {AuditID: 1, AuditHash: strings.Repeat("x", 64)},
			{AuditID: 1, AuditHash: strings.Repeat("a", 63)},
		} {
			_, err := verifyResetBackup(t.Context(), path, "", &db.Store{Driver: driver}, f, nil)
			if err == nil || !strings.Contains(err.Error(), "independent audit evidence") {
				t.Fatalf("%s did not reject incomplete audit evidence before inspecting backup: %v", driver, err)
			}
		}
	}
}

func TestPostgresBackupRequiresFencedAuditHead(t *testing.T) {
	const data = "COPY panel.schema_migrations (applied_at, version) FROM stdin;\n" +
		"now\t028.sql\nthen\t025.sql\n\\.\n" +
		"COPY panel.audit_events (hash, reason, id) FROM stdin;\n" +
		"latest\tline\\nwith\\ttabs\t42\nolder\t\\N\t40\n\\.\n"
	fence := reset.Fence{AuditID: 42, AuditHash: "latest"}
	for _, tc := range []struct {
		name, copy string
		valid      bool
	}{
		{"matching with unordered rows", data, true},
		{"different installation", strings.Replace(data, "latest", "other", 1), false},
		{"older audit position", strings.Replace(data, "42", "41", 1), false},
		{"newer audit position", strings.Replace(data, "40", "43", 1), false},
		{"stale migration", strings.Replace(data, "028", "027", 1), false},
		{"different schema", strings.Replace(data, "panel.", "unrelated.", 1), false},
		{"incomplete table", strings.TrimSuffix(data, "\\.\n"), false},
		{"legacy table markers only", "-- TABLE DATA audit_events schema_migrations\n", false},
		{"ambiguous backup", data + data, false},
		{"duplicate audit head", strings.Replace(data, "\t40\n", "\t42\n", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkPostgresCopy(strings.NewReader(tc.copy), postgresBackup{schema: "panel", version: "028.sql"}, fence)
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v, error=%v", tc.valid, err)
			}
		})
	}
	if err := checkPostgresCopy(strings.NewReader(data), postgresBackup{schema: "panel"}, fence); err != nil {
		t.Fatalf("idempotent activation with newer live migrations: %v", err)
	}
}

func TestPostgresBackupRequiresFencedPolicy(t *testing.T) {
	ctx := t.Context()
	store, err := db.Open(ctx, "sqlite", filepath.Join(t.TempDir(), "policy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.DB.ExecContext(ctx, `CREATE TABLE schema_migrations(version TEXT);
		INSERT INTO schema_migrations VALUES ('022_user_role_source.sql');
		CREATE TABLE users(id INTEGER,username TEXT,role TEXT,pw_hash TEXT,session_epoch INTEGER,role_source TEXT,display_name TEXT);
		INSERT INTO users VALUES (1,'admin','admin','hash',1,'manual',NULL),(2,'alex','custom',NULL,0,'sso','guest');
		CREATE TABLE oidc_links(user_id INTEGER,issuer TEXT,subject TEXT);
		CREATE TABLE config(key TEXT,value TEXT);
		INSERT INTO config VALUES ('auth','provider'),('authCredentialBindings','recipients'),('modRegistryCredentialBindings','registries');
		CREATE TABLE api_tokens(token TEXT,user_id INTEGER);
		CREATE TABLE management_objects(kind TEXT,namespace TEXT,name TEXT,uid TEXT,version INTEGER,payload TEXT);
		INSERT INTO management_objects VALUES ('secrets','panel','remote','uid',2,'sealed');
		CREATE TABLE management_key_state(singleton INTEGER,key_id TEXT,previous_key_id TEXT);
		INSERT INTO management_key_state VALUES (1,'active','retired');
		CREATE TABLE share_links(id TEXT,namespace TEXT,server_name TEXT,created_by INTEGER,can_start INTEGER,token_hash TEXT,created_at TEXT,expires_at TEXT,revoked_at TEXT,cluster TEXT,server_uid TEXT);
		CREATE TABLE roles(name TEXT,builtin INTEGER);
		INSERT INTO roles VALUES ('admin',1),('custom',0);
		CREATE TABLE role_permissions(role_name TEXT,permission TEXT);
		INSERT INTO role_permissions VALUES ('admin','*'),('custom','servers:read');
		CREATE TABLE user_role_bindings(user_id INTEGER,role_name TEXT,cluster TEXT,namespace TEXT);
		INSERT INTO user_role_bindings VALUES (1,'admin','local','*'),(2,'custom','remote','games')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, "INSERT INTO oidc_links VALUES (2,'issuer',?)", "sub\t\\\n"); err != nil {
		t.Fatal(err)
	}
	const links = "COPY panel.oidc_links (user_id, issuer, subject) FROM stdin;\n2\tissuer\tsub\\t\\\\\\n\n\\.\n"
	const data = "COPY panel.schema_migrations (version) FROM stdin;\n028.sql\n\\.\n" +
		"COPY panel.audit_events (id, hash) FROM stdin;\n42\tlatest\n\\.\n" + links +
		"COPY panel.config (key, value) FROM stdin;\nauth\tprovider\nauthCredentialBindings\trecipients\nmodRegistryCredentialBindings\tregistries\ntelemetry\tignored\n\\.\n" +
		"COPY panel.api_tokens (token, user_id) FROM stdin;\n\\.\n" +
		"COPY panel.management_objects (kind, namespace, name, uid, version, payload) FROM stdin;\nsecrets\tpanel\tremote\tuid\t2\tsealed\n\\.\n" +
		"COPY panel.management_key_state (singleton, key_id, previous_key_id) FROM stdin;\n1\tactive\tretired\n\\.\n" +
		"COPY panel.share_links (id, namespace, server_name, created_by, can_start, token_hash, created_at, expires_at, revoked_at, cluster, server_uid) FROM stdin;\n\\.\n" +
		"COPY panel.users (username, id, \"role\", role_source, session_epoch, pw_hash, display_name, extra) FROM stdin;\n" +
		"alex\t2\tcustom\tsso\t0\t\\N\tguest\tignored\nadmin\t1\tadmin\tmanual\t1\thash\t\\N\tignored\n\\.\n" +
		"COPY panel.roles (name, builtin) FROM stdin;\ncustom\t0\nadmin\t1\n\\.\n" +
		"COPY panel.role_permissions (role_name, permission) FROM stdin;\nadmin\t*\ncustom\tservers:read\n\\.\n" +
		"COPY panel.user_role_bindings (user_id, role_name, cluster, namespace) FROM stdin;\n" +
		"1\tadmin\tlocal\t*\n2\tcustom\tremote\tgames\n\\.\n"
	check := func(copyData, version string) error {
		t.Helper()
		policy, err := postgresPolicy(ctx, store.DB)
		if err != nil {
			t.Fatal(err)
		}
		want := postgresBackup{schema: "panel", version: version, policy: policy}
		return checkPostgresCopy(strings.NewReader(copyData), want, reset.Fence{AuditID: 42, AuditHash: "latest"})
	}
	if err := check(data, "028.sql"); err != nil {
		t.Fatalf("matching policy with reordered columns and rows: %v", err)
	}
	for name, changed := range map[string]string{
		"stale password":          strings.Replace(data, "\thash\t", "\told\t", 1),
		"default SFTP login":      strings.Replace(data, "\tguest\t", "\tother\t", 1),
		"stale provider":          strings.Replace(data, "\tprovider\n", "\told\n", 1),
		"recipient history":       strings.Replace(data, "authCredentialBindings\trecipients\n", "", 1),
		"registry history":        strings.Replace(data, "modRegistryCredentialBindings\tregistries\n", "", 1),
		"literal null marker":     strings.Replace(data, "\t\\N\t", "\t\\\\N\t", 1),
		"missing OIDC links":      strings.Replace(data, links, "", 1),
		"stale ciphertext":        strings.Replace(data, "\tsealed\n", "\tprevious\n", 1),
		"stale credential owner":  strings.Replace(data, "\tuid\t", "\tother\t", 1),
		"stale rotation state":    strings.Replace(data, "\tretired\n", "\tdifferent\n", 1),
		"changed source":          strings.Replace(data, "\tsso\t", "\tmanual\t", 1),
		"different role":          strings.Replace(data, "custom\t0\n", "custom\t1\n", 1),
		"changed permission":      strings.Replace(data, "servers:read", "servers:write", 1),
		"missing binding":         strings.Replace(data, "2\tcustom\tremote\tgames\n", "", 1),
		"duplicate binding":       strings.Replace(data, "2\tcustom\tremote\tgames", "1\tadmin\tlocal\t*", 1),
		"missing policy column":   strings.Replace(data, "pw_hash", "old_password", 1),
		"duplicate policy column": strings.Replace(data, "extra", "username", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if err := check(changed, "028.sql"); err == nil {
				t.Fatal("accepted different policy with an unchanged audit head")
			}
		})
	}
	if _, err := store.DB.ExecContext(ctx, "INSERT INTO roles VALUES ('@assigned-servers-only',1)"); err != nil {
		t.Fatal(err)
	}
	if err := check(data, ""); err != nil {
		t.Fatalf("interrupted upgrade added the reserved role: %v", err)
	}
	if _, err := store.DB.ExecContext(ctx, "UPDATE schema_migrations SET version='019_session_epoch.sql'"); err != nil {
		t.Fatal(err)
	}
	if err := check(data, ""); err != nil {
		t.Fatalf("policy before role_source: %v", err)
	}
	if err := check(strings.Replace(data, "manual\t1\thash", "manual\t0\thash", 1), ""); err == nil {
		t.Fatal("accepted a stale session epoch before the role_source migration")
	}
}

func TestPostgresRestoreUsesOnlyLiteralSelectors(t *testing.T) {
	p := postgresBackup{
		schema:  "--dbname=invalid",
		version: "--create",
		policy: map[string]postgresPolicyTable{
			"users": {}, "config": {}, "mcp_tokens": {}, "sftp_service_tokens": {}, "--use-list=untrusted": {},
			"management_objects": {}, "management_key_state": {},
		},
	}
	args := p.restoreCommand(t.Context()).Args
	if !slices.Equal(args[:5], []string{"pg_restore", "--format=custom", "--file=-", "--data-only", "--table=schema_migrations"}) {
		t.Fatalf("unexpected restore mode: %v", args)
	}
	for _, arg := range []string{"--strict-names", "--table=users", "--table=config", "--table=mcp_tokens",
		"--table=sftp_service_tokens", "--table=management_objects", "--table=management_key_state"} {
		if !slices.Contains(args, arg) {
			t.Errorf("missing %s in %v", arg, args)
		}
	}
	if strings.Contains(strings.Join(args, " "), "untrusted") || slices.Contains(args, p.schema) || slices.Contains(args, p.version) {
		t.Fatal("restore command contains untrusted arguments")
	}
	delete(p.policy, "management_objects")
	delete(p.policy, "management_key_state")
	if strings.Contains(strings.Join(p.restoreCommand(t.Context()).Args, " "), "--table=management_") {
		t.Fatal("restore requested standalone tables from a predecessor without them")
	}
}

func TestSQLiteAccessResetHoldsExclusiveLock(t *testing.T) {
	ctx := t.Context()
	dsn := "file:" + filepath.Join(t.TempDir(), "panel.db") + "?_pragma=busy_timeout(1)"
	writer, err := db.Open(ctx, "sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if err := writer.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	other, err := db.Open(ctx, "sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err := verifyDatabaseDrained(ctx, writer); err != nil {
		t.Fatal(err)
	}
	var n int
	const query = "SELECT COUNT(*) FROM user_role_bindings"
	if err := other.DB.QueryRowContext(ctx, query).Scan(&n); err == nil {
		t.Fatal("another API could read bindings while the upgrade held the lock")
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := other.DB.QueryRowContext(ctx, query).Scan(&n); err != nil {
		t.Fatalf("writer did not release the maintenance lock: %v", err)
	}
}
