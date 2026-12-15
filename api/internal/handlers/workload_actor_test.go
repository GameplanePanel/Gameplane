package handlers

import (
	"errors"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestCurrentWorkloadActorChecksCredentialCeilingAndLiveIdentity(t *testing.T) {
	store, reg := newTestStore(t), bindingTestRegistry()
	rt := &access.Runtime{Store: store, Registry: reg}
	admin := bindingTestAdmin(t, store)
	sessions := auth.NewSessionStore(store)
	sessions.SetWorkloadPolicy(reg, rbac.WorkloadPermissionAllowed)
	ns := scope.DefaultNamespace
	k, _ := reg.Get("remote")
	actor := loadedBindingUser(t, sessions, admin)
	ctx := auth.WithUser(t.Context(), actor)
	active, err := currentWorkloadActor(ctx, rt, k, "remote", ns)
	if err != nil || !active.IsPrimaryAdmin() || active.ID != admin {
		t.Fatalf("current primary administrator: %+v %v", active, err)
	}
	restricted := &auth.User{ID: admin, Perms: map[string]map[string]map[string]struct{}{"remote": {ns: {"destinations:read": {}}}}}
	active, err = currentWorkloadActor(auth.WithUser(t.Context(), restricted), rt, k, "remote", ns)
	if err != nil || !active.Can("destinations:read", true, "remote", ns) || active.IsPrimaryAdmin() || active.Can("destinations:delete", true, "remote", ns) {
		t.Fatalf("credential ceiling widened: %+v %v", active, err)
	}
	if _, err := currentWorkloadActor(ctx, rt, reg.Default(), "remote", ns); !errors.Is(err, errScopeChanged) {
		t.Fatalf("foreign client: %v", err)
	}
	if _, err := currentWorkloadActor(t.Context(), rt, k, "remote", ns); !errors.Is(err, errScopeDenied) {
		t.Fatalf("anonymous: %v", err)
	}
	seedRole(t, store, "destination-reader", "destinations:read")
	user := seedUser(t, store, "destination-reader", assignedServersOnly, "reader-fixture-password")
	pgBind(t, store, user, assignedServersOnly)
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace,binding_kind,registration_uid,namespace_uid)
		VALUES(?, 'destination-reader', 'remote', ?, 'workload', 'remote-generation', ?)`, user, ns, "uid-"+ns); err != nil {
		t.Fatal(err)
	}
	ctx = auth.WithUser(t.Context(), loadedBindingUser(t, sessions, user))
	active, err = currentWorkloadActor(ctx, rt, k, "remote", ns)
	if err != nil || !active.Can("destinations:read", true, "remote", ns) || active.Can("destinations:read", true, "remote", "*") {
		t.Fatalf("exact reader: %+v %v", active, err)
	}
	if _, err := store.DB.ExecContext(t.Context(), "UPDATE users SET suspended=1 WHERE id=?", user); err != nil {
		t.Fatal(err)
	}
	if current, err := currentWorkloadActor(ctx, rt, k, "remote", ns); err == nil && current.Can("destinations:read", true, "remote", ns) {
		t.Fatal("suspended user retained request grant")
	}
	if _, err := store.DB.ExecContext(t.Context(), "UPDATE users SET suspended=0 WHERE id=?", user); err != nil {
		t.Fatal(err)
	}
	namespaces := k.Typed.CoreV1().Namespaces()
	live, err := namespaces.Get(t.Context(), ns, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	live.UID = "new-namespace"
	if _, err := namespaces.Update(t.Context(), live, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if current, err := currentWorkloadActor(ctx, rt, k, "remote", ns); err == nil && current.Can("destinations:read", true, "remote", ns) {
		t.Fatal("exact grant followed a replacement namespace")
	}
}
