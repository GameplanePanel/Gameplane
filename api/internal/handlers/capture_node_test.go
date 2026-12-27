package handlers

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

func TestNodeCaptureOptOutDrainsOnlyThisServersNodeWorkers(t *testing.T) {
	server := newCaptureServerObj("game", true)
	server.SetUID("server-uid")
	if err := unstructured.SetNestedField(server.Object, true, "spec", "capture", "nodeDiagnostic"); err != nil {
		t.Fatal(err)
	}
	child := func(name, phase, backend string, owner types.UID) *unstructured.Unstructured {
		c := newCaptureNetworkCapture(name, "game", phase)
		c.SetUID(types.UID(name))
		c.SetAnnotations(map[string]string{kube.CaptureBackendAnnotation: backend})
		c.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "gameplane.local/v1alpha1", Kind: "GameServer", Name: "game", UID: owner}})
		return c
	}
	k := fakeCaptureClient(server, child("node", "Running", "node", server.GetUID()), child("starting", "", "node", server.GetUID()),
		child("server", "Running", "server", server.GetUID()), child("previous", "Running", "node", "previous-uid"),
		child("finished", "Completed", "node", server.GetUID()))
	target := access.Target{Name: "game", Namespace: scope.DefaultNamespace, UID: string(server.GetUID())}
	if active, err := activeCapturesForDisable(t.Context(), k, target, rbac.CaptureDuty{Node: true}, false); !errors.Is(err, errScopeDenied) || len(active) != 0 {
		t.Fatalf("generic disable on mixed active backends must fail before stopping any: %v, %v", active, err)
	}
	router := mountCaptureTestRouter(t, k, CaptureConfig{FeatureEnabled: true}, newCaptureAuditor(t))
	res := doWithUser(t, router, http.MethodPost, "/servers/game:capture-node-disable", nil, testAdminUser())
	if res.Code != http.StatusOK {
		t.Fatalf("disable node workers: %d %s", res.Code, res.Body)
	}
	for name, stop := range map[string]bool{"node": true, "starting": true, "server": false, "previous": false, "finished": false} {
		c, err := k.GetNetworkCapture(t.Context(), scope.DefaultNamespace, name)
		if err != nil || c.StopRequested() != stop {
			t.Fatalf("capture %s: want stop=%v, got %+v err=%v", name, stop, c, err)
		}
	}
}

func TestNodeCaptureExceptionRequiresAuditedAdministrator(t *testing.T) {
	for _, admin := range []bool{false, true} {
		t.Run(map[bool]string{false: "capture-manager", true: "administrator"}[admin], func(t *testing.T) {
			gs := newCaptureServerObj("game", true)
			gs.SetUID("server-uid")
			k := fakeCaptureClient(gs)
			store := newTestStore(t)
			user := compatPrincipal(scope.DefaultNamespace, "captures:manage", "servers:read")
			want := http.StatusForbidden
			if admin {
				user = testAdminUser()
				want = http.StatusOK
			}
			router := mountCaptureTestRouter(t, k, captureTestCfg, audit.New(store), user)
			rr := doWithUser(t, router, http.MethodPost, "/servers/game:capture-node-enable", nil, user)
			if rr.Code != want {
				t.Fatalf("status %d %s", rr.Code, rr.Body)
			}
			live, err := k.GetServer(t.Context(), scope.DefaultNamespace, "game")
			if err != nil {
				t.Fatal(err)
			}
			enabled, _, _ := unstructured.NestedBool(live.Object, "spec", "capture", "nodeDiagnostic")
			if enabled != admin {
				t.Fatalf("opt-in=%t", enabled)
			}
			if admin {
				var count int
				if err := store.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM audit_events WHERE reason = ?", "node_diagnostics_opt_in_host_privileges").Scan(&count); err != nil || count != 1 {
					t.Fatalf("missing explicit audit event count=%d err=%v", count, err)
				}
			}
		})
	}
}

func TestNodeExceptionRequiresAdministratorOnSelectedCluster(t *testing.T) {
	for _, test := range []struct {
		name, target, grantCluster, grantNamespace string
		allowed                                    bool
	}{
		{"other-cluster", "cluster-b", "cluster-a", "*", false},
		{"namespace-only", "cluster-b", "cluster-b", "gameplane-games", false},
		{"scoped-wildcard", "cluster-b", "cluster-b", "*", false},
		{"selected-cluster", "cluster-b", "*", "*", true},
		{"default-local", "", "*", "*", true},
		{"explicit-local", "local", "*", "*", true},
		{"normalized-local", " local ", "*", "*", true},
		{"other-cluster-local-target", "local", "cluster-a", "*", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			gs := newCaptureServerObj("game", true)
			gs.SetUID("server-uid")
			k := fakeCaptureClient(gs)
			reg := clusterTestRegistry(fakeCaptureClient(gs.DeepCopy()))
			reg.Set("cluster-a", fakeCaptureClient())
			reg.Set("cluster-b", fakeCaptureClient(gs.DeepCopy()))
			user := &auth.User{ID: 23, Username: "custom-admin", Role: "custom", Perms: map[string]map[string]map[string]struct{}{test.grantCluster: {test.grantNamespace: {"*": {}}}}}
			target := strings.TrimSpace(test.target)
			if target == "" {
				target = "local"
			}
			reg.Set(target, k)
			if test.allowed {
				user = testAdminUser()
			} else {
				if user.Perms[target] == nil {
					user.Perms[target] = map[string]map[string]struct{}{}
				}
				if user.Perms[target]["*"] == nil {
					user.Perms[target]["*"] = map[string]struct{}{}
				}
				user.Perms[target]["*"]["captures:manage"] = struct{}{}
				user.Perms[target]["*"]["servers:read"] = struct{}{}
			}
			auditor := newCaptureAuditor(t)
			router := captureTestRouter(t, reg, auditor, user)
			MountCapture(router, reg, auditor, captureTestCfg, "", "", "")
			path := "/servers/game:capture-node-enable"
			if test.target != "" {
				path += "?cluster=" + url.QueryEscape(test.target)
			}
			rr := doWithUser(t, router, http.MethodPost, path, nil, user)
			want := http.StatusForbidden
			if test.allowed {
				want = http.StatusOK
			}
			if rr.Code != want {
				t.Fatalf("status %d want %d: %s", rr.Code, want, rr.Body)
			}
			live, err := k.GetServer(t.Context(), scope.DefaultNamespace, "game")
			if err != nil {
				t.Fatal(err)
			}
			enabled, _, _ := unstructured.NestedBool(live.Object, "spec", "capture", "nodeDiagnostic")
			if enabled != test.allowed {
				t.Fatal("wrong scope granted host exception")
			}
		})
	}
}

func TestNodeExceptionLocalAdministratorCannotEscalateRemoteCaptureGrant(t *testing.T) {
	gs := newCaptureServerObj("game", true)
	gs.SetUID("remote-server-uid")
	remote := fakeCaptureClient(gs)
	reg := kube.NewRegistry(scope.DefaultCluster)
	reg.Set(scope.DefaultCluster, fakeCaptureClient())
	reg.Set("remote", remote)
	store := newTestStore(t)
	user := &auth.User{ID: 25, Role: "custom", Perms: map[string]map[string]map[string]struct{}{
		"local":  {"*": {"*": {}}},
		"remote": {"*": {"captures:manage": {}, "servers:read": {}}},
	}}
	auditor := audit.New(store)
	router := captureTestRouter(t, reg, auditor, user)
	MountCapture(router, reg, auditor, captureTestCfg, "", "", "")
	rr := doWithUser(t, router, http.MethodPost, "/servers/game:capture-node-enable?cluster=remote", nil, user)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("home administrator acquired remote host privileges: %d %s", rr.Code, rr.Body)
	}
	live, err := remote.GetServer(t.Context(), scope.DefaultNamespace, "game")
	if err != nil {
		t.Fatal(err)
	}
	if enabled, _, _ := unstructured.NestedBool(live.Object, "spec", "capture", "nodeDiagnostic"); enabled {
		t.Fatal("denied request granted the remote diagnostic exception")
	}
	var denied int
	if err := store.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM audit_events WHERE reason = ? AND status = ?", "node_diagnostics_admin_required", http.StatusForbidden).Scan(&denied); err != nil || denied != 1 {
		t.Fatalf("denial was not audited: count=%d err=%v", denied, err)
	}
}

func TestNodeExceptionCannotBeGrantedByGenericEditOrClone(t *testing.T) {
	src := newServerObj("gameplane-games", "alpha")
	if err := unstructured.SetNestedMap(src.Object, map[string]any{"enabled": true, "retentionSeconds": int64(1800)}, "spec", "capture"); err != nil {
		t.Fatal(err)
	}
	if err := unstructured.SetNestedField(src.Object, true, "spec", "capture", "nodeDiagnostic"); err != nil {
		t.Fatal(err)
	}
	k := fakeKubeClient(src, templateObj("minecraft", nil))
	err := validateAndProtectGameServer(auth.WithUser(t.Context(), testAdminUser()), k, "local", "gameplane-games", "new", src, nil)
	if err == nil || !strings.Contains(err.Error(), "capture-node-enable") {
		t.Fatalf("generic create granted exception: %v", err)
	}
	rr := doWithUser(t, adminWorkloadRoutes(t, k), http.MethodPost, "/servers/alpha:clone", map[string]any{"newName": "beta"}, testAdminUser())
	if rr.Code != http.StatusOK {
		t.Fatalf("clone: %d %s", rr.Code, rr.Body)
	}
	clone, err := k.GetServer(t.Context(), "gameplane-games", "beta")
	if err != nil {
		t.Fatal(err)
	}
	if enabled, _, _ := unstructured.NestedBool(clone.Object, "spec", "capture", "nodeDiagnostic"); enabled {
		t.Fatal("clone inherited node exception")
	}
	if enabled, _, _ := unstructured.NestedBool(clone.Object, "spec", "capture", "enabled"); enabled {
		t.Fatal("clone inherited capture opt-in")
	}
	if ttl, _, _ := unstructured.NestedInt64(clone.Object, "spec", "capture", "retentionSeconds"); ttl != 1800 {
		t.Fatalf("allowed retention lost: %d", ttl)
	}
}

func TestNodeExceptionGenericEditPreservesOmittedOptIn(t *testing.T) {
	manager := &auth.User{Username: "manager", Role: "custom", Perms: map[string]map[string]map[string]struct{}{"local": {"gameplane-games": {"captures:manage": {}}}}}
	for _, user := range []*auth.User{testAdminUser(), manager} {
		for _, enabled := range []bool{false, true} {
			live := newServerObj("gameplane-games", "alpha")
			if err := unstructured.SetNestedField(live.Object, enabled, "spec", "capture", "nodeDiagnostic"); err != nil {
				t.Fatal(err)
			}
			for _, omitCapture := range []bool{false, true} {
				desired := live.DeepCopy()
				unstructured.RemoveNestedField(desired.Object, "spec", "capture", "nodeDiagnostic")
				if omitCapture {
					unstructured.RemoveNestedField(desired.Object, "spec", "capture")
				}
				if err := validateAndProtectGameServer(auth.WithUser(t.Context(), user), fakeKubeClient(live), "local", "gameplane-games", "alpha", desired, live); err != nil {
					t.Fatalf("omitted exception rejected for %s, enabled=%t: %v", user.Role, enabled, err)
				}
				got, _, _ := unstructured.NestedBool(desired.Object, "spec", "capture", "nodeDiagnostic")
				if got != enabled {
					t.Fatal("generic edit changed an omitted exception")
				}
			}
			desired := live.DeepCopy()
			if err := unstructured.SetNestedField(desired.Object, !enabled, "spec", "capture", "nodeDiagnostic"); err != nil {
				t.Fatal(err)
			}
			if err := validateAndProtectGameServer(auth.WithUser(t.Context(), user), fakeKubeClient(live), "local", "gameplane-games", "alpha", desired, live); err == nil || !strings.Contains(err.Error(), "capture-node-enable") {
				t.Fatalf("generic edit changed explicit exception for %s: %v", user.Role, err)
			}
		}
	}
}

func TestNodeCaptureExceptionAuditFailureDoesNotGrant(t *testing.T) {
	gs := newCaptureServerObj("game", true)
	gs.SetUID("server-uid")
	k := fakeCaptureClient(gs)
	store := newTestStore(t)
	auditor := audit.New(store)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	rr := doWithUser(t, mountCaptureTestRouter(t, k, CaptureConfig{FeatureEnabled: true}, auditor), http.MethodPost, "/servers/game:capture-node-enable", nil, testAdminUser())
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("status %d", rr.Code)
	}
	live, err := k.GetServer(t.Context(), scope.DefaultNamespace, "game")
	if err != nil {
		t.Fatal(err)
	}
	enabled, _, _ := unstructured.NestedBool(live.Object, "spec", "capture", "nodeDiagnostic")
	if enabled {
		t.Fatal("granted exception without audit")
	}
}
