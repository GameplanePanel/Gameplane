package handlers

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"
)

func TestAppointingManagersUsesOwnerInsideManagementTransaction(t *testing.T) {
	ctx := t.Context()
	store, reg := newTestStore(t), bindingTestRegistry()
	rt := &access.Runtime{Store: store, Registry: reg}
	owner := workloadTestActor(t, store, "incumbent", assignedServersOnly)
	next := workloadTestActor(t, store, "successor", assignedServersOnly)
	ns := scope.DefaultNamespace
	gs := fleetObject("GameServer", ns, "arena", "game-uid")
	gs.SetGeneration(1)
	gs.SetAnnotations(map[string]string{ownerIDAnnotation: strconv.FormatInt(owner.ID, 10)})
	home := reg.Default()
	if _, err := home.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Create(ctx, gs, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	// Retain an independent Administrator assignment. The former owner
	// can still invite ordinary members, but no longer appoint a manager.
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO server_access_memberships(user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants)
		VALUES (?,'local',?,'arena','local-generation',?,'game-uid','[]')`, owner.ID, ns, "uid-"+ns); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO server_access_member_roles(user_id,registration_uid,namespace_uid,server_uid,role_id)
		VALUES (?,'local-generation',?,'game-uid','administrator')`, owner.ID, "uid-"+ns); err != nil {
		t.Fatal(err)
	}

	router := authenticatedWorkloadRoutes(rt, owner)
	MountServerMembers(router, store, audit.New(store))
	const path = "/servers/arena/access/roles"
	create := func(name, action string, want int) {
		t.Helper()
		bound := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Header.Set("X-Gameplane-Server-UID", "game-uid")
			router.ServeHTTP(w, r)
		})
		w := rawBindingRequest(t, bound, http.MethodPost, path, map[string]any{"name": name, "grants": []sa.Grant{{Action: "server.view"}, {Action: "members.view"}, {Action: action}}})
		if w.Code != want {
			t.Fatalf("create %s: %d %s", name, w.Code, w.Body)
		}
	}
	create("Before transfer", "members.invite", http.StatusCreated)
	changed := false
	home.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("get", "gameservers", func(clienttesting.Action) (bool, runtime.Object, error) {
		if store.DB.Stats().InUse == 0 {
			return false, nil, nil
		}
		changed = true
		live := gs.DeepCopy()
		live.SetAnnotations(map[string]string{ownerIDAnnotation: strconv.FormatInt(next.ID, 10)})
		return true, live, nil
	})
	create("After transfer", "members.invite", http.StatusForbidden)
	if !changed {
		t.Fatal("membership authoring never reloaded the live owner under lock")
	}
	var n int
	if err := store.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM server_access_roles WHERE target_server_uid='game-uid'").Scan(&n); err != nil || n != 1 {
		t.Fatalf("unexpected definitions after ownership change %d: %v", n, err)
	}
}

func TestInvitationPinsReloadInTransaction(t *testing.T) {
	rt := &access.Runtime{Store: newTestStore(t), Registry: bindingTestRegistry()}
	ctx := access.WithRuntime(t.Context(), rt)
	ns := scope.DefaultNamespace
	reg := rt.Registry
	remote, _ := reg.Get("remote")
	res := remote.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns)
	gs := fleetObject("GameServer", ns, "arena", "remote-uid")
	gs.SetAnnotations(map[string]string{ownerIDAnnotation: "42"})
	if _, err := res.Create(ctx, gs, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	p, ok := pinMemberTarget(ctx, rt, "remote", ns, "arena", "remote-uid")
	if !ok {
		t.Fatal("failed to pin selected workload")
	}
	gs.SetAnnotations(map[string]string{ownerIDAnnotation: "43"})
	if _, err := res.Update(ctx, gs, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	tx, err := rt.Store.BeginUserManagement(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	pins := []memberTarget{p}
	if servers, ok := currentMemberTargets(ctx, rt.Store, tx, pins); !ok || len(servers) != 1 || servers[0].Target.OwnerID != 43 {
		t.Fatal("renewal or acceptance could use the stale owner")
	}
	reg.SetWithUID("remote", "remote-generation", &kube.Client{Dynamic: remote.Dynamic, Typed: remote.Typed})
	if _, ok := currentMemberTargets(ctx, rt.Store, tx, pins); ok {
		t.Fatal("a new client inherited a reviewed invitation")
	}
}
