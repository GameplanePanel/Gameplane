package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestHelpDeskAccountCeilingCoversWorkloads(t *testing.T) {
	ctx := t.Context()
	store, reg := newTestStore(t), bindingTestRegistry()
	seedRole(t, store, "support", "users:profile:read", "users:resetPassword")
	seedRole(t, store, "cluster-templates", "templates:admin")
	caller := &auth.User{ID: seedUser(t, store, "helpdesk", "support", "")}
	bindAccountActor(t, store, caller, "support")
	rt := &access.Runtime{Registry: reg, Store: store}
	router := chi.NewRouter()
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(access.WithRuntime(auth.WithUser(r.Context(), caller), rt)))
		})
	})
	MountUsers(router, store, auth.NewSessionStore(store), reg)
	check := func(subject int64, want int) {
		t.Helper()
		path := "/users/" + strconv.FormatInt(subject, 10)
		profile := rawBindingRequest(t, router, http.MethodGet, path+"/profile", nil)
		var result struct{ Editable *bool }
		if err := json.Unmarshal(profile.Body.Bytes(), &result); err != nil || profile.Code != 200 || result.Editable == nil || *result.Editable != (want == 204) {
			t.Fatalf("profile %d: %d %s", subject, profile.Code, profile.Body)
		}
		rr := rawBindingRequest(t, router, http.MethodPost, path+"/reset-password", map[string]string{"password": "replacement-password"})
		if rr.Code != want {
			t.Fatalf("reset %d: got %d want %d (%s)", subject, rr.Code, want, rr.Body)
		}
	}
	owner := seedUser(t, store, "owner", assignedServersOnly, "initial-password")
	member := seedUser(t, store, "member", assignedServersOnly, "initial-password")
	bound := seedUser(t, store, "bound", assignedServersOnly, "initial-password")
	plain := seedUser(t, store, "plain", assignedServersOnly, "initial-password")
	server := fleetObject("GameServer", scope.DefaultNamespace, "arena", "uid-arena")
	server.SetAnnotations(map[string]string{ownerIDAnnotation: strconv.FormatInt(owner, 10)})
	remote, _ := reg.Get("remote")
	if _, err := remote.Dynamic.Resource(kube.GVRs["servers"]).Namespace(scope.DefaultNamespace).Create(ctx, server, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO server_access_memberships(user_id,registration_uid,namespace_uid,server_uid,cluster,namespace,server_name,grants)
		VALUES (?,'remote-generation',?,'uid-arena','remote',?,'arena','[{"action":"server.view"}]')`, member, "uid-"+scope.DefaultNamespace, scope.DefaultNamespace); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace,binding_kind,registration_uid)
		VALUES (?,'cluster-templates','remote','*','workload','remote-generation')`, bound); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{owner, member, bound} {
		check(id, http.StatusForbidden)
	}
	check(plain, http.StatusNoContent)
	// Disconnected registrations make the caller's ownership proof incomplete.
	reg.Remove("remote")
	check(plain, http.StatusForbidden)
	bindAccountActor(t, store, caller, "admin")
	check(owner, http.StatusNoContent)
}

func TestAccountReviewRejectsConcurrentOwnershipTransfer(t *testing.T) {
	store, reg := newTestStore(t), bindingTestRegistry()
	id := seedUser(t, store, "receiving", assignedServersOnly, "initial-password")
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPatch, "/users", nil)
	ctx := auth.WithUser(r.Context(), pgUser(77, "users:edit"))
	ctx = access.WithRuntime(ctx, &access.Runtime{Registry: reg, Store: store})
	ctx = withAccountOwners(r.WithContext(ctx)).Context()
	if ok, err := accountWithoutWorkloadAccess(ctx, store.DB, id, access.Target{}); err != nil || !ok {
		t.Fatalf("ordinary account: allowed=%v err=%v", ok, err)
	}
	if _, err := store.DB.ExecContext(ctx, "UPDATE access_reset_state SET revision=revision+1 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	if ok, err := accountWithoutWorkloadAccess(ctx, store.DB, id, access.Target{}); err != nil || ok {
		t.Fatalf("stale ownership approval: allowed=%v err=%v", ok, err)
	}
}
