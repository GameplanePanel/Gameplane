package handlers

import (
	"context"
	"errors"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// Check the field gate against persisted roles and registered workloads.

// secOverrideObj builds a GameServer-shaped object whose spec.security is
// security. A nil security leaves the field absent.
func secOverrideObj(security map[string]any) *unstructured.Unstructured {
	spec := map[string]any{"templateRef": map[string]any{"name": "minecraft"}}
	if security != nil {
		spec["security"] = security
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameServer",
		"metadata":   map[string]any{"name": "sec-unit", "namespace": scope.DefaultNamespace},
		"spec":       spec,
	}}
}

func secOverrideCtx(t *testing.T, u *auth.User) context.Context {
	t.Helper()
	reg := clusterTestRegistry(fakeKubeClient())
	reg.Set("remote", fakeKubeClient())
	rt := fleetTestRuntime(t, reg)
	ctx := access.WithRuntime(t.Context(), rt)
	if u == nil {
		return ctx
	}
	seedFleetActor(t, rt, u)
	return auth.WithUser(ctx, u)
}

func secOverrideWriter() *auth.User {
	return compatPrincipal(scope.DefaultNamespace, "servers:write")
}

func secOverrideSecurityHolder() *auth.User {
	return compatPrincipal(scope.DefaultNamespace, "servers:write", "servers:security")
}

// secOverrideAdmin is the built-in admin wildcard.
func secOverrideAdmin() *auth.User {
	return &auth.User{
		ID:       203,
		Username: "sec-admin",
		Role:     "admin",
		Perms: map[string]map[string]map[string]struct{}{
			"*": {"*": {"*": {}}},
		},
	}
}

// secOverrideStored is a non-root override as stored by the dynamic
// client (int64 numbers).
func secOverrideStored() map[string]any {
	return map[string]any{
		"runAsUser":            map[string]any{"value": int64(2000)},
		"volumeOwnershipCheck": "EveryStart",
	}
}

// secOverrideRequested is the same override as a request body decodes it
// (float64 numbers).
func secOverrideRequested() map[string]any {
	return map[string]any{
		"runAsUser":            map[string]any{"value": float64(2000)},
		"volumeOwnershipCheck": "EveryStart",
	}
}

func TestSecurityOverride_Case1_UnchangedAcceptedWithoutPermission(t *testing.T) {
	ctx := secOverrideCtx(t, secOverrideWriter())

	t.Run("both absent", func(t *testing.T) {
		desired := secOverrideObj(nil)
		live := secOverrideObj(nil)
		if err := validateSecurityOverride(ctx, scope.DefaultCluster, scope.DefaultNamespace, desired, live); err != nil {
			t.Fatalf("both absent: unexpected error %v", err)
		}
	})

	t.Run("equal with int64 live and float64 request", func(t *testing.T) {
		desired := secOverrideObj(secOverrideRequested())
		live := secOverrideObj(secOverrideStored())
		if err := validateSecurityOverride(ctx, scope.DefaultCluster, scope.DefaultNamespace, desired, live); err != nil {
			t.Fatalf("equal values: unexpected error %v", err)
		}
		// The request value must not have been rewritten.
		got, _, _ := unstructured.NestedFieldNoCopy(desired.Object, "spec", "security", "runAsUser", "value")
		if got != float64(2000) {
			t.Errorf("request value rewritten: got %#v", got)
		}
	})

	t.Run("numeric equality is not a change", func(t *testing.T) {
		if !securityValuesEqual(map[string]any{"value": float64(2000)}, map[string]any{"value": int64(2000)}) {
			t.Error("float64 2000 and int64 2000 compared unequal")
		}
		if securityValuesEqual(map[string]any{"value": float64(2001)}, map[string]any{"value": int64(2000)}) {
			t.Error("float64 2001 and int64 2000 compared equal")
		}
	})
}

func TestSecurityOverride_Case2_AbsentInRequestIsRestored(t *testing.T) {
	ctx := secOverrideCtx(t, secOverrideWriter())
	desired := secOverrideObj(nil)
	live := secOverrideObj(secOverrideStored())

	if err := validateSecurityOverride(ctx, scope.DefaultCluster, scope.DefaultNamespace, desired, live); err != nil {
		t.Fatalf("restore: unexpected error %v", err)
	}
	got, found, err := unstructured.NestedMap(desired.Object, "spec", "security")
	if err != nil {
		t.Fatalf("read restored spec.security: %v", err)
	}
	if !found {
		t.Fatal("spec.security not restored into the request")
	}
	if got["volumeOwnershipCheck"] != "EveryStart" {
		t.Errorf("restored volumeOwnershipCheck = %#v, want EveryStart", got["volumeOwnershipCheck"])
	}
	if !securityValuesEqual(got, secOverrideStored()) {
		t.Errorf("restored value %#v differs from stored %#v", got, secOverrideStored())
	}
}

func TestSecurityOverride_Case2_HolderMayRemove(t *testing.T) {
	ctx := secOverrideCtx(t, secOverrideSecurityHolder())
	desired := secOverrideObj(nil)
	live := secOverrideObj(secOverrideStored())

	if err := validateSecurityOverride(ctx, scope.DefaultCluster, scope.DefaultNamespace, desired, live); err != nil {
		t.Fatalf("holder removing override: unexpected error %v", err)
	}
	if _, found, _ := unstructured.NestedFieldNoCopy(desired.Object, "spec", "security"); found {
		t.Error("holder removal was overwritten by the restore step")
	}
}

func TestSecurityOverride_Case3_ForbiddenWithoutPermission(t *testing.T) {
	stored := secOverrideStored()
	changed := map[string]any{"runAsUser": map[string]any{"value": float64(3000)}}

	cases := []struct {
		name    string
		user    *auth.User
		desired *unstructured.Unstructured
		live    *unstructured.Unstructured
	}{
		{"create with override", secOverrideWriter(), secOverrideObj(secOverrideRequested()), nil},
		{"update changed override", secOverrideWriter(), secOverrideObj(changed), secOverrideObj(stored)},
		{"clone with override (live nil)", secOverrideWriter(), secOverrideObj(secOverrideRequested()), nil},
		{"no user at all", nil, secOverrideObj(secOverrideRequested()), nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateSecurityOverride(secOverrideCtx(t, tc.user), scope.DefaultCluster, scope.DefaultNamespace, tc.desired, tc.live)
			if err == nil {
				t.Fatal("expected server.security.forbidden, got nil")
			}
			var msg *httperr.Message
			if !errors.As(err, &msg) {
				t.Fatalf("error %T is not *httperr.Message: %v", err, err)
			}
			if msg.ID != "server.security.forbidden" {
				t.Errorf("message id = %q, want server.security.forbidden", msg.ID)
			}
			if msg.Status != 403 {
				t.Errorf("status = %d, want 403", msg.Status)
			}
		})
	}
}

func TestSecurityOverride_Case3_AdminAndHolderAllowed(t *testing.T) {
	stored := secOverrideStored()
	changed := map[string]any{"runAsUser": map[string]any{"value": float64(3000)}}

	for _, u := range []*auth.User{secOverrideAdmin(), secOverrideSecurityHolder()} {
		ctx := secOverrideCtx(t, u)
		if err := validateSecurityOverride(ctx, scope.DefaultCluster, scope.DefaultNamespace, secOverrideObj(changed), secOverrideObj(stored)); err != nil {
			t.Errorf("user %s update: unexpected error %v", u.Username, err)
		}
		if err := validateSecurityOverride(ctx, scope.DefaultCluster, scope.DefaultNamespace, secOverrideObj(secOverrideRequested()), nil); err != nil {
			t.Errorf("user %s create: unexpected error %v", u.Username, err)
		}
	}
}
