//go:build postgres

package db

import "testing"

func TestPostgresModuleWriteSerialization(t *testing.T) {
	s := openPostgresSchema(t)
	other := openPostgresSchema(t)
	// Pin a second connection before acquiring the lock so this probe
	// cannot see its own advisory transaction as a successful acquisition.
	probe, err := s.DB.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	check := func(want bool) {
		t.Helper()
		var acquired bool
		if err := probe.QueryRowContext(t.Context(), "SELECT pg_try_advisory_xact_lock(hashtext(current_schema()::text), hashtext('gameplane.module-writes'))").Scan(&acquired); err != nil || acquired != want {
			t.Fatalf("second replica acquired = %t, want %t: %v", acquired, want, err)
		}
	}
	release, err := s.LockModuleWrites(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	check(false)
	unrelated, err := other.LockModuleWrites(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	unrelated()
	release()
	check(true)
}
