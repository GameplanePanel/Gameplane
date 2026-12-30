package rbac

import (
	"slices"
	"testing"
)

// TestDefaultsFor_MatchesSeededRoles compares the reset definitions with a
// freshly migrated database, so a new install and a reset role are the same.
func TestDefaultsFor_MatchesSeededRoles(t *testing.T) {
	store := migratedStore(t)
	for _, name := range []string{RoleOperator, RoleViewer} {
		t.Run(name, func(t *testing.T) {
			got := DefaultsFor(name)
			if got == nil {
				t.Fatal("no defaults")
			}
			var description string
			if err := store.DB.QueryRowContext(t.Context(),
				`SELECT description FROM roles WHERE name = ?`, name).Scan(&description); err != nil {
				t.Fatalf("read seeded description: %v", err)
			}
			if got.Description != description {
				t.Errorf("description = %q, seeded %q", got.Description, description)
			}
			rows, err := store.DB.QueryContext(t.Context(),
				`SELECT permission FROM role_permissions WHERE role_name = ?`, name)
			if err != nil {
				t.Fatalf("read seeded permissions: %v", err)
			}
			defer rows.Close()
			var seeded []string
			for rows.Next() {
				var p string
				if err := rows.Scan(&p); err != nil {
					t.Fatalf("scan: %v", err)
				}
				seeded = append(seeded, p)
			}
			if err := rows.Err(); err != nil {
				t.Fatalf("iterate: %v", err)
			}
			slices.Sort(seeded)
			if !slices.Equal(got.Permissions, seeded) {
				t.Errorf("permissions = %v, seeded %v", got.Permissions, seeded)
			}
		})
	}
}

func TestDefaultsFor_OnlyEditableBuiltins(t *testing.T) {
	for _, name := range []string{RoleAdmin, "@assigned-servers-only", "support", ""} {
		if d := DefaultsFor(name); d != nil {
			t.Errorf("DefaultsFor(%q) = %v, want nil", name, d)
		}
	}
	DefaultsFor(RoleViewer).Permissions[0] = "changed"
	if DefaultsFor(RoleViewer).Permissions[0] == "changed" {
		t.Error("callers can change the shared defaults")
	}
}
