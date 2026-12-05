package db

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func TestFreshServerAccess(t *testing.T) {
	checkFreshServerAccess(t, newRBACStore(t))
}

func checkFreshServerAccess(t *testing.T, s *Store) {
	t.Helper()
	ctx := t.Context()
	var active, count int
	if err := s.DB.QueryRowContext(ctx, "SELECT active FROM access_reset_state WHERE id=1").Scan(&active); err != nil || active != 1 {
		t.Fatalf("fresh reset state = %d, %v", active, err)
	}
	if err := s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM server_access_roles").Scan(&count); err != nil || count != 4 {
		t.Fatalf("initial role count = %d, %v", count, err)
	}
	for _, seed := range serveraccess.BaseRoleSeeds() {
		var raw string
		if err := s.DB.QueryRowContext(ctx, "SELECT grants FROM server_access_roles WHERE id=? AND retired=0", seed.ID).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var got []serveraccess.Grant
		if err := json.Unmarshal([]byte(raw), &got); err != nil || !reflect.DeepEqual(got, seed.Grants) {
			t.Fatalf("persisted grants for %s, error %v, got %+v", seed.ID, err, got)
		}
	}
	if _, err := s.DB.ExecContext(ctx, "UPDATE server_access_roles SET grants='[]', revision=2 WHERE id='viewer'"); err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	var edited string
	if err := s.DB.QueryRowContext(ctx, "SELECT grants FROM server_access_roles WHERE id='viewer' AND revision=2").Scan(&edited); err != nil || edited != "[]" {
		t.Fatalf("restart lost live role edit: %s, %v", edited, err)
	}
}

func TestPrimaryBindingPreservesLocalWorkloadBinding(t *testing.T) {
	s := newRBACStore(t)
	ctx := t.Context()
	uid := insertUser(t, s, "alex", "viewer")
	if err := s.SetClusterRoleBinding(ctx, nil, uid, "local", "viewer"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO user_role_bindings
		(user_id,role_name,cluster,namespace,binding_kind,registration_uid)
		VALUES (?, 'viewer','local','*','workload','original')`, uid); err != nil {
		t.Fatal(err)
	}
	if err := s.SetClusterRoleBinding(ctx, nil, uid, "local", "operator"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_role_bindings WHERE user_id=? AND
		((role_name='viewer' AND binding_kind='workload' AND registration_uid='original')
		  OR (role_name='operator' AND binding_kind='primary' AND registration_uid=''))`, uid).Scan(&n); err != nil || n != 2 {
		t.Fatalf("matching rows = %d, %v", n, err)
	}
}
