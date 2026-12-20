package handlers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestSecurityOverrideRequiresCurrentAuthority(t *testing.T) {
	rt, _, k, desired := inlineTestPlacement(t)
	admin := workloadTestActor(t, rt.Store, "security-admin", "admin")
	base := auth.WithUser(t.Context(), admin)
	current := access.WithRuntime(base, rt)
	desired.SetName("copy")
	desired.SetUID("")
	desired.SetResourceVersion("")
	desired.Object["spec"].(map[string]any)["security"] = secOverrideStored()
	check := func(ctx context.Context, want bool) {
		t.Helper()
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/servers", nil)
		if err := validateSecurityOverride(ctx, scope.DefaultCluster, desired.GetNamespace(), desired, nil); (err == nil) != want {
			t.Errorf("field validation allowed=%t, want %t: %v", err == nil, want, err)
		}
		if err := currentSecurityOverride(r, k, desired, nil); (err == nil) != want {
			t.Errorf("dispatch allowed=%t, want %t: %v", err == nil, want, err)
		}
	}
	check(current, true)
	check(base, false)
	check(access.WithRuntime(base, &access.Runtime{Registry: rt.Registry}), false)
	check(access.WithRuntime(base, &access.Runtime{Registry: rt.Registry, Store: &db.Store{}}), false)
	check(access.WithRuntime(base, &access.Runtime{Store: rt.Store}), false)
	check(auth.WithMCPToken(current, 1), false)
	check(auth.WithSFTPCaller(current, auth.SFTPCaller{}), false)
	r := httptest.NewRequestWithContext(current, http.MethodPost, "/servers", nil)
	if currentSecurityOverride(r, fakeKubeClient(), desired, nil) == nil {
		t.Fatal("accepted a different cluster client")
	}
	pgBind(t, rt.Store, admin.ID, "viewer")
	check(current, false)
}

func TestSecurityOverridePreservesOmittedFieldsButRejectsExplicitClears(t *testing.T) {
	rt, user, _, _ := inlineTestPlacement(t, "servers:read", "servers:write", "servers:security")
	ctx := auth.WithUser(access.WithRuntime(t.Context(), rt), user)
	if _, err := rt.Store.DB.ExecContext(ctx, `INSERT INTO workload_permission_targets(role_name,permission,target_uid)
		VALUES ('inline-manager','servers:security','volumeOwnershipCheck')`); err != nil {
		t.Fatal(err)
	}
	live := secOverrideObj(secOverrideStored())
	desired := secOverrideObj(map[string]any{"volumeOwnershipCheck": "OnlyWhenWrong"})
	validate := func() error {
		return validateSecurityOverride(ctx, scope.DefaultCluster, scope.DefaultNamespace, desired, live)
	}
	if err := validate(); err != nil || !securityValuesEqual(securityBlock(desired)["runAsUser"], securityBlock(live)["runAsUser"]) ||
		securityBlock(desired)["volumeOwnershipCheck"] != "OnlyWhenWrong" {
		t.Fatalf("limited edit lost a protected field or the permitted change: %v, %v", desired, err)
	}
	securityBlock(desired)["runAsUser"] = nil
	var m *httperr.Message
	if err := validate(); !errors.As(err, &m) || m.Status != http.StatusForbidden {
		t.Fatalf("explicit clear should be denied: %v", err)
	}
	desired.Object["spec"].(map[string]any)["security"] = true
	if err := validate(); !errors.As(err, &m) || m.Status != http.StatusUnprocessableEntity {
		t.Fatalf("malformed block should fail shape validation: %v", err)
	}
}

func TestRootPolicyRequiresRuntimeBeforeClusterReads(t *testing.T) {
	reg, cs := secSetRegistry(secSetConfigMap("true"))
	rt := fleetTestRuntime(t, reg)
	actor := workloadTestActor(t, rt.Store, "switch-admin", "admin")
	base := auth.WithUser(t.Context(), actor)
	r := chi.NewRouter()
	MountSecuritySettings(r, reg, nil)
	for _, invalid := range []*access.Runtime{
		nil, {Registry: reg}, {Registry: reg, Store: &db.Store{}}, {Store: rt.Store},
		{Registry: kube.NewRegistry(scope.DefaultCluster), Store: rt.Store},
	} {
		ctx := base
		if invalid != nil {
			ctx = access.WithRuntime(base, invalid)
		}
		if allowed, err := securityRootAllowed(ctx, reg, scope.DefaultCluster); allowed || err == nil {
			t.Errorf("unverified registration enabled a root override: %v", err)
		}
		for _, method := range []string{http.MethodGet, http.MethodPut} {
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, method, "/security-settings?preview=disable", strings.NewReader(`{"allowRootOverrides":false}`)))
			if rec.Code != http.StatusForbidden {
				t.Errorf("unverified policy %s returned %d", method, rec.Code)
			}
		}
	}
	if len(cs.Actions()) != 0 {
		t.Fatalf("unverified policy touched workload: %v", cs.Actions())
	}
}

func TestRootPolicyRechecksBrowserAfterReadingBody(t *testing.T) {
	reg, cs := secSetRegistry(secSetConfigMap("false"))
	rt := fleetTestRuntime(t, reg)
	admin := workloadTestActor(t, rt.Store, "switch-admin", "admin")
	sessions := auth.NewSessionStore(rt.Store)
	ctx := t.Context()
	token, csrf, err := sessions.Create(ctx, admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	revoked := false
	body := &ownerRequestReader{reader: strings.NewReader(`{"allowRootOverrides":true}`), before: func() {
		if _, err := rt.Store.DB.ExecContext(ctx, "DELETE FROM sessions WHERE user_id=?", admin.ID); err != nil {
			t.Fatal(err)
		}
		revoked = true
	}}
	req := httptest.NewRequestWithContext(ctx, http.MethodPut, "/security-settings", body)
	req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: token})
	req.Header.Set("X-Gameplane-CSRF", csrf)
	rr := httptest.NewRecorder()
	sessions.Authenticate(mountedRootSettings(rt)).ServeHTTP(rr, req)
	if !revoked || rr.Code != http.StatusForbidden || secSetWrites(cs) {
		t.Fatalf("revoked=%t, HTTP %d, writes=%t", revoked, rr.Code, secSetWrites(cs))
	}
}
