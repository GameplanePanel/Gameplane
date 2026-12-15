package db

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func TestFreshServerAccess(t *testing.T) {
	checkFreshServerAccess(t, newRBACStore(t))
}

func TestServerRoleCannotInheritAnOrphanedIdentity(t *testing.T) {
	for name, stmt := range map[string]string{
		"direct":      "INSERT INTO server_access_member_roles(user_id,registration_uid,namespace_uid,server_uid,role_id) VALUES (9,'r','ns','gs','returning')",
		"inheritance": "INSERT INTO workload_role_inheritance(role_name,server_role_id) VALUES ('fleet','returning')",
		"block":       "INSERT INTO access_blocks(id,subject_role,cluster,registration_uid,namespace,namespace_uid,action,selectors) VALUES ('block','returning','local','r','games','ns','events.view','[]')",
		"template":    "INSERT INTO access_template_role_permissions(role_id,template_identity,permission_id) VALUES ('returning','module','restart')",
		"addition":    "INSERT INTO access_template_contributions(template_identity,base_id,permission_id,source) VALUES ('module','returning','restart','declared')",
	} {
		t.Run(name, func(t *testing.T) {
			s := newRBACStore(t)
			ctx := t.Context()
			change := ServerRoleChange{Operation: "create", Name: "Replacement", Grants: []serveraccess.Grant{{Action: "server.view"}}}
			if _, err := PreviewServerRole(ctx, s.DB, "returning", change); err != nil {
				t.Fatalf("unused role id: %v", err)
			}
			if _, err := s.DB.ExecContext(ctx, stmt); err != nil {
				t.Fatal(err)
			}
			if _, err := PreviewServerRole(ctx, s.DB, "returning", change); !errors.Is(err, ErrAccessConflict) {
				t.Fatalf("reused a referenced role id: %v", err)
			}
			if _, err := s.DB.ExecContext(ctx, "INSERT INTO server_access_roles(id,name,grants) VALUES ('returning','Existing','[]')"); err != nil {
				t.Fatal(err)
			}
			if _, err := PreviewServerRole(ctx, s.DB, "returning", ServerRoleChange{Operation: "delete"}); !errors.Is(err, ErrAccessConflict) {
				t.Fatalf("deleted a referenced role id: %v", err)
			}
		})
	}
}

func TestRetiredRoleEditPreservesRetirementAndOrphanReference(t *testing.T) {
	s := newRBACStore(t)
	ctx := t.Context()
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO server_access_roles(id,name,grants,retired)
		VALUES('custom','Custom','[{"action":"server.view"}]',1)`); err != nil {
		t.Fatal(err)
	}
	impact, err := PreviewServerRole(ctx, s.DB, "custom", ServerRoleChange{Operation: "edit", Name: "Restricted"})
	if err != nil || impact.After == nil || !impact.After.Retired || len(impact.After.Grants) != 0 || impact.After.Revision != 2 {
		t.Fatalf("narrow retired role: %+v, %v", impact.After, err)
	}
	// Retirement closes new assignments. D1 keeps the live role editable for
	// existing assignees, including grants shown as additions in the preview.
	expanded, err := PreviewServerRole(ctx, s.DB, "custom", ServerRoleChange{Operation: "edit", Name: "Expanded",
		Grants: []serveraccess.Grant{{Action: "server.view"}, {Action: "events.view"}}})
	if err != nil || expanded.Before == nil || expanded.After == nil || !expanded.After.Retired || len(expanded.Before.Grants) != 1 || len(expanded.After.Grants) != 2 {
		t.Fatalf("preview live retired role: %+v, %v", expanded, err)
	}
	// SQLite may retain a reference whose membership was removed before cleanup.
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO server_access_member_roles
		(user_id,registration_uid,namespace_uid,server_uid,role_id) VALUES (9,'r','ns','gs','custom')`); err != nil {
		t.Fatal(err)
	}
	impact, err = PreviewServerRole(ctx, s.DB, "custom", ServerRoleChange{Operation: "delete"})
	if !errors.Is(err, ErrAccessConflict) || len(impact.References) != 1 || impact.References[0].ServerUID != "gs" {
		t.Fatalf("delete still-referenced role: %+v, %v", impact, err)
	}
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
