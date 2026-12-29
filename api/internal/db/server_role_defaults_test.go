package db

import (
	"reflect"
	"testing"

	"github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// The role editor resets a permanent role by proposing its shipped name and
// grants as an ordinary edit. Every seed must pass that validation, even after
// the role lost all its grants.
func TestPermanentRolesAcceptTheirShippedDefinition(t *testing.T) {
	s := newRBACStore(t)
	ctx := t.Context()
	for _, seed := range serveraccess.BaseRoleSeeds() {
		if _, err := s.DB.ExecContext(ctx, `UPDATE server_access_roles SET name='Edited', grants='[]' WHERE id=?`, seed.ID); err != nil {
			t.Fatalf("empty %s: %v", seed.ID, err)
		}
		impact, err := PreviewServerRole(ctx, s.DB, seed.ID, ServerRoleChange{Operation: "edit", Name: seed.Name, Grants: seed.Grants})
		if err != nil {
			t.Fatalf("reset %s: %v", seed.ID, err)
		}
		if impact.After == nil || impact.After.Name != seed.Name || !reflect.DeepEqual(impact.After.Grants, seed.Grants) {
			t.Errorf("reset %s proposes %+v", seed.ID, impact.After)
		}
	}
}
