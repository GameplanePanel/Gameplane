package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestOwnerDispatchRequiresVersionAndExcludesMembershipWrites(t *testing.T) {
	for _, op := range []string{"transfer", "wipe-data"} {
		for _, version := range []string{"", "34"} {
			t.Run(op+"/version-"+version, func(t *testing.T) {
				ctx := t.Context()
				server := ownedServerObj("alpha", nil)
				server.SetResourceVersion(version)
				k := fakeKubeClient(server)
				router, store := ownerOperationRoutes(t, clusterTestRegistry(k))
				body := map[string]any{"confirm": "alpha"}
				want, patches := http.StatusAccepted, 0
				if op == "transfer" {
					id := seedUser(t, store, "recipient", "viewer", "recipient-password")
					body, want = map[string]any{"userId": id}, http.StatusNoContent
				}
				if version == "" {
					want = http.StatusNotFound
				}
				k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("patch", "gameservers", func(a clienttesting.Action) (bool, runtime.Object, error) {
					patches++
					assertIdentityPatch(t, a, string(server.GetUID()), version)
					// Another management writer must wait until this compare-and-swap
					// has finished, including on a pooled PostgreSQL connection.
					wait, cancel := context.WithTimeout(ctx, 25*time.Millisecond)
					defer cancel()
					tx, err := store.BeginUserManagement(wait)
					if tx != nil {
						_ = tx.Rollback()
					}
					if !errors.Is(err, context.DeadlineExceeded) {
						t.Fatalf("concurrent account write admitted during %s: %v", op, err)
					}
					return false, nil, nil
				})
				rr := doWithUserContext(ctx, t, router, http.MethodPost, "/servers/alpha:"+op, body, serverOwnerUser())
				if rr.Code != want || version == "" && patches != 0 || version != "" && patches != 1 {
					t.Fatalf("got %d %s and %d patches", rr.Code, rr.Body, patches)
				}
				tx, err := store.BeginUserManagement(ctx)
				if err != nil {
					t.Fatal(err)
				}
				_ = tx.Rollback()
			})
		}
	}
}

func TestUnboundOwnerMutationsDoNotReachKubernetes(t *testing.T) {
	k := fakeKubeClient(ownedServerObj("alpha", nil))
	rt := fleetTestRuntime(t, clusterTestRegistry(k))
	owner := serverOwnerUser()
	seedFleetActor(t, rt, owner)
	for _, withRuntime := range []bool{false, true} {
		r := chi.NewRouter()
		want := http.StatusForbidden
		if withRuntime {
			r.Use(testRuntimeSession(rt, owner))
			want = http.StatusNotFound
		}
		MountOwnership(r, rt.Registry, rt.Store)
		MountLifecycle(r, rt.Registry)
		before := kubeClientCalls(t, k)
		for op, body := range map[string]any{"transfer": transferReq{UserID: 5}, "wipe-data": wipeDataReq{Confirm: "alpha"}} {
			if rr := doWithUser(t, r, http.MethodPost, "/servers/alpha:"+op, body, owner); rr.Code != want {
				t.Fatalf("%s runtime=%t: %d %s", op, withRuntime, rr.Code, rr.Body)
			}
		}
		if kubeClientCalls(t, k) != before {
			t.Fatal("unbound owner reached Kubernetes")
		}
	}
}

const ownerOnlyTestOwnerID int64 = 7

func ownerOperationRoutes(t *testing.T, reg *kube.Registry) (http.Handler, *db.Store) {
	t.Helper()
	rt := fleetTestRuntime(t, reg)
	router := fleetTestRoutes(t, rt, testAdminUser(), testOperatorUser(), serverOwnerUser(),
		namespaceAdminUser(), otherClusterAdminUser(), &auth.User{ID: otherOwnerID})
	// The callers have fixed IDs to match the server annotations. Unlike
	// SQLite, PostgreSQL does not advance the identity sequence on those
	// explicit inserts. Let it allocate the subsequent recipients above them.
	if rt.Store.Driver == "postgres" {
		if _, err := rt.Store.DB.ExecContext(t.Context(), "SELECT setval(pg_get_serial_sequence('users', 'id'), MAX(id)) FROM users"); err != nil {
			t.Fatal(err)
		}
	}
	return router, rt.Store
}

// ownedServerObj returns a GameServer fixture owned by ownerOnlyTestOwnerID,
// plus any extra annotations.
func ownedServerObj(name string, extra map[string]string) *unstructured.Unstructured {
	obj := newServerObj("gameplane-games", name)
	testObjectIdentity(obj)
	ann := map[string]string{ownerIDAnnotation: strconv.FormatInt(ownerOnlyTestOwnerID, 10)}
	for k, v := range extra {
		ann[k] = v
	}
	obj.SetAnnotations(ann)
	return obj
}

// serverOwnerUser is the owner of ownedServerObj fixtures; it holds no
// namespace permissions.
func serverOwnerUser() *auth.User {
	return &auth.User{ID: ownerOnlyTestOwnerID, Username: "owner_carol", Role: "viewer"}
}

// namespaceAdminUser holds "*" only in the default namespace of the home cluster.
func namespaceAdminUser() *auth.User {
	return &auth.User{ID: 11, Username: "ns_admin", Role: "custom", Perms: map[string]map[string]map[string]struct{}{
		scope.DefaultCluster: {scope.DefaultNamespace: {"*": {}}},
	}}
}

// otherClusterAdminUser holds "*" only on a cluster other than the target.
func otherClusterAdminUser() *auth.User {
	return &auth.User{ID: 12, Username: "remote_admin", Role: "custom", Perms: map[string]map[string]map[string]struct{}{
		"other": {"*": {"*": {}}},
	}}
}

func serverAnnotations(t *testing.T, k *kube.Client, name string) map[string]string {
	t.Helper()
	obj, err := k.Dynamic.Resource(kube.GVRs["servers"]).
		Namespace("gameplane-games").Get(t.Context(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get %s: %v", name, err)
	}
	return obj.GetAnnotations()
}

func TestOwnership_TransferRequiresOwnerOrAdmin(t *testing.T) {
	k := fakeKubeClient(ownedServerObj("alpha", nil))
	reg := kube.NewRegistry(scope.DefaultCluster)
	reg.Set(scope.DefaultCluster, k)
	r, store := ownerOperationRoutes(t, reg)
	target := seedUser(t, store, "dave", "viewer", "recipient-password")
	body := map[string]any{"userId": target}

	for _, tc := range []struct {
		name string
		user *auth.User
		want int
	}{
		{"unauthenticated", nil, http.StatusUnauthorized},
		{"servers:write holder who is not the owner", testOperatorUser(), http.StatusForbidden},
		{"admin of another cluster only", otherClusterAdminUser(), http.StatusNotFound},
		{"namespace wildcard", namespaceAdminUser(), http.StatusNotFound},
	} {
		t.Run(tc.name+" is refused", func(t *testing.T) {
			rr := doWithUser(t, r, "POST", "/servers/alpha:transfer", body, tc.user)
			if rr.Code != tc.want {
				t.Fatalf("got %d %s, want %d", rr.Code, rr.Body, tc.want)
			}
			if got := serverAnnotations(t, k, "alpha")[ownerIDAnnotation]; got != "7" {
				t.Fatalf("owner annotation = %q after a refused transfer, want 7", got)
			}
		})
	}

	t.Run("owner may transfer", func(t *testing.T) {
		rr := doWithUser(t, r, "POST", "/servers/alpha:transfer", body, serverOwnerUser())
		if rr.Code != http.StatusNoContent {
			t.Fatalf("got %d %s", rr.Code, rr.Body)
		}
		if got := serverAnnotations(t, k, "alpha")[ownerIDAnnotation]; got != strconv.FormatInt(target, 10) {
			t.Fatalf("owner annotation = %q, want %d", got, target)
		}
	})
	t.Run("primary administrator may transfer a server it does not own", func(t *testing.T) {
		recipient := seedUser(t, store, "second", "viewer", "recipient-password")
		rr := doWithUser(t, r, "POST", "/servers/alpha:transfer", transferReq{UserID: recipient}, testAdminUser())
		if rr.Code != http.StatusNoContent || serverAnnotations(t, k, "alpha")[ownerIDAnnotation] != strconv.FormatInt(recipient, 10) {
			t.Fatalf("administrative transfer: %d %s", rr.Code, rr.Body)
		}
	})
	t.Run("admin on a missing server gets 404", func(t *testing.T) {
		rr := doWithUser(t, r, "POST", "/servers/ghost:transfer", body, testAdminUser())
		if rr.Code != http.StatusNotFound {
			t.Fatalf("got %d %s", rr.Code, rr.Body)
		}
	})
}

func TestOwnership_SetCollaboratorsRequiresOwnerOrAdmin(t *testing.T) {
	// testOperatorUser (ID 2) is already a collaborator on this server.
	k := fakeKubeClient(ownedServerObj("alpha", map[string]string{collaboratorsAnnotation: "2"}))
	reg := kube.NewRegistry(scope.DefaultCluster)
	reg.Set(scope.DefaultCluster, k)
	r, store := ownerOperationRoutes(t, reg)
	erin := seedUser(t, store, "erin", "viewer", "")
	body := map[string]any{"userIds": []int64{erin}}

	for _, tc := range []struct {
		name string
		user *auth.User
		want int
	}{
		{"unauthenticated", nil, http.StatusUnauthorized},
		{"collaborator holding servers:write", testOperatorUser(), http.StatusForbidden},
		{"admin of another cluster only", otherClusterAdminUser(), http.StatusNotFound},
		{"namespace wildcard", namespaceAdminUser(), http.StatusNotFound},
	} {
		t.Run(tc.name+" is refused", func(t *testing.T) {
			rr := doWithUser(t, r, "PUT", "/servers/alpha:collaborators", body, tc.user)
			if rr.Code != tc.want {
				t.Fatalf("got %d %s, want %d", rr.Code, rr.Body, tc.want)
			}
			if got := serverAnnotations(t, k, "alpha")[collaboratorsAnnotation]; got != "2" {
				t.Fatalf("collaborators = %q after a refused edit, want 2", got)
			}
		})
	}

	for _, tc := range []struct {
		name string
		user *auth.User
	}{
		{"owner", serverOwnerUser()},
		{"primary administrator", testAdminUser()},
	} {
		t.Run(tc.name+" can discover the retired route", func(t *testing.T) {
			rr := doWithUser(t, r, "PUT", "/servers/alpha:collaborators", body, tc.user)
			if rr.Code != http.StatusGone {
				t.Fatalf("got %d %s", rr.Code, rr.Body)
			}
			if got := serverAnnotations(t, k, "alpha")[collaboratorsAnnotation]; got != "2" {
				t.Fatalf("retired route changed collaborators to %q", got)
			}
		})
	}
	t.Run("admin on a missing server gets 404", func(t *testing.T) {
		rr := doWithUser(t, r, "PUT", "/servers/ghost:collaborators", body, testAdminUser())
		if rr.Code != http.StatusNotFound {
			t.Fatalf("got %d %s", rr.Code, rr.Body)
		}
	})
}

func TestLifecycle_WipeDataRequiresOwnerOrAdmin(t *testing.T) {
	orphan := newServerObj("gameplane-games", "orphan")
	testObjectIdentity(orphan)
	k := fakeKubeClient(ownedServerObj("alpha", nil), orphan)
	r, _ := ownerOperationRoutes(t, clusterTestRegistry(k))
	confirm := func(name string) map[string]any { return map[string]any{"confirm": name} }

	for _, tc := range []struct {
		name   string
		server string
		user   *auth.User
		want   int
	}{
		{"unauthenticated", "alpha", nil, http.StatusUnauthorized},
		{"servers:write holder who is not the owner", "alpha", testOperatorUser(), http.StatusForbidden},
		{"admin of another cluster only", "alpha", otherClusterAdminUser(), http.StatusNotFound},
		{"namespace wildcard", "alpha", namespaceAdminUser(), http.StatusNotFound},
		{"servers:write holder on a server with no owner", "orphan", testOperatorUser(), http.StatusForbidden},
		{"owner of another server on a server with no owner", "orphan", serverOwnerUser(), http.StatusNotFound},
	} {
		t.Run(tc.name+" is refused", func(t *testing.T) {
			rr := doWithUser(t, r, "POST", "/servers/"+tc.server+":wipe-data", confirm(tc.server), tc.user)
			if rr.Code != tc.want {
				t.Fatalf("got %d %s, want %d", rr.Code, rr.Body, tc.want)
			}
			if got := serverAnnotations(t, k, tc.server)[wipeRequestedAnnotation]; got != "" {
				t.Fatalf("wipe annotation set after a refused request: %q", got)
			}
		})
	}

	for _, tc := range []struct {
		name   string
		server string
		user   *auth.User
	}{
		{"owner", "alpha", serverOwnerUser()},
		{"primary administrator", "alpha", testAdminUser()},
		{"admin on a server with no owner", "orphan", testAdminUser()},
	} {
		t.Run(tc.name+" may wipe", func(t *testing.T) {
			rr := doWithUser(t, r, "POST", "/servers/"+tc.server+":wipe-data", confirm(tc.server), tc.user)
			if rr.Code != http.StatusAccepted {
				t.Fatalf("got %d %s", rr.Code, rr.Body)
			}
		})
	}
	t.Run("admin on a missing server gets 404", func(t *testing.T) {
		rr := doWithUser(t, r, "POST", "/servers/ghost:wipe-data", confirm("ghost"), testAdminUser())
		if rr.Code != http.StatusNotFound {
			t.Fatalf("got %d %s", rr.Code, rr.Body)
		}
	})
}

// enforcePatchResourceVersion makes the fake dynamic client behave like the
// API server for GameServer merge patches that carry
// metadata.resourceVersion: a value that differs from the stored object's
// is rejected with 409 Conflict. The stock fake applies such patches
// unconditionally.
func enforcePatchResourceVersion(t *testing.T, k *kube.Client) {
	t.Helper()
	dyn, ok := k.Dynamic.(*dynamicfake.FakeDynamicClient)
	if !ok {
		t.Fatalf("dynamic client is %T, want *fake.FakeDynamicClient", k.Dynamic)
	}
	gvr := kube.GVRs["servers"]
	dyn.PrependReactor("patch", gvr.Resource, func(action clienttesting.Action) (bool, runtime.Object, error) {
		pa, ok := action.(clienttesting.PatchAction)
		if !ok {
			return false, nil, nil
		}
		var body struct {
			Metadata struct {
				ResourceVersion string `json:"resourceVersion"`
			} `json:"metadata"`
		}
		if err := json.Unmarshal(pa.GetPatch(), &body); err != nil {
			return true, nil, err
		}
		if body.Metadata.ResourceVersion == "" {
			return false, nil, nil
		}
		cur, err := dyn.Tracker().Get(gvr, pa.GetNamespace(), pa.GetName())
		if err != nil {
			return true, nil, err
		}
		m, err := meta.Accessor(cur)
		if err != nil {
			return true, nil, err
		}
		if m.GetResourceVersion() != body.Metadata.ResourceVersion {
			return true, nil, apierrors.NewConflict(gvr.GroupResource(), pa.GetName(),
				errors.New("the object has been modified; please apply your changes to the latest version and try again"))
		}
		return false, nil, nil
	})
}

// changeOwnerBeforePatches simulates a concurrent writer: before each of
// the first n GameServer patches reaches the store, it reassigns the named
// server to newOwnerID and bumps its resourceVersion, as an ownership
// transfer by another caller would. It returns a pointer to the number of
// patch attempts seen. Register it after enforcePatchResourceVersion so it
// runs first.
func changeOwnerBeforePatches(t *testing.T, k *kube.Client, name string, newOwnerID int64, n int) *int {
	t.Helper()
	dyn, ok := k.Dynamic.(*dynamicfake.FakeDynamicClient)
	if !ok {
		t.Fatalf("dynamic client is %T, want *fake.FakeDynamicClient", k.Dynamic)
	}
	gvr := kube.GVRs["servers"]
	patches := 0
	dyn.PrependReactor("patch", gvr.Resource, func(action clienttesting.Action) (bool, runtime.Object, error) {
		pa, ok := action.(clienttesting.PatchAction)
		if !ok || pa.GetName() != name {
			return false, nil, nil
		}
		patches++
		if patches > n {
			return false, nil, nil
		}
		cur, err := dyn.Tracker().Get(gvr, pa.GetNamespace(), name)
		if err != nil {
			return true, nil, err
		}
		obj, ok := cur.(*unstructured.Unstructured)
		if !ok {
			return true, nil, errors.New("stored server is not unstructured")
		}
		ann := obj.GetAnnotations()
		if ann == nil {
			ann = map[string]string{}
		}
		ann[ownerIDAnnotation] = strconv.FormatInt(newOwnerID, 10)
		obj.SetAnnotations(ann)
		rv, err := strconv.Atoi(obj.GetResourceVersion())
		if err != nil {
			return true, nil, err
		}
		obj.SetResourceVersion(strconv.Itoa(rv + 1))
		if err := dyn.Tracker().Update(gvr, obj, pa.GetNamespace()); err != nil {
			return true, nil, err
		}
		return false, nil, nil
	})
	return &patches
}

// versionedOwnedServerObj is ownedServerObj with a resourceVersion, as a
// server read from the API server always has.
func versionedOwnedServerObj(name string, extra map[string]string) *unstructured.Unstructured {
	obj := ownedServerObj(name, extra)
	obj.SetResourceVersion("1")
	return obj
}

// otherOwnerID is the user a concurrent transfer hands the server to.
const otherOwnerID int64 = 99

func TestOwnerOnlyOps_OwnershipLostBeforePatchIsRefused(t *testing.T) {
	other := strconv.FormatInt(otherOwnerID, 10)

	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   map[string]any
		// unchanged asserts the refused mutation left no trace.
		unchanged func(t *testing.T, obj *unstructured.Unstructured)
	}{
		{
			name: "transfer", method: "POST", path: "/servers/alpha:transfer",

			unchanged: func(t *testing.T, obj *unstructured.Unstructured) {
				if got := obj.GetAnnotations()[ownerIDAnnotation]; got != other {
					t.Fatalf("owner = %q, want the concurrent owner %s", got, other)
				}
			},
		},
		{
			name: "wipe", method: "POST", path: "/servers/alpha:wipe-data",
			body: map[string]any{"confirm": "alpha"},

			unchanged: func(t *testing.T, obj *unstructured.Unstructured) {
				if got := obj.GetAnnotations()[wipeRequestedAnnotation]; got != "" {
					t.Fatalf("wipe annotation = %q, want none", got)
				}
				if suspended, _, _ := unstructured.NestedBool(obj.Object, "spec", "suspend"); suspended {
					t.Fatal("server suspended by a refused wipe")
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := fakeKubeClient(versionedOwnedServerObj("alpha", nil))
			enforcePatchResourceVersion(t, k)
			patches := changeOwnerBeforePatches(t, k, "alpha", otherOwnerID, 1)
			reg := kube.NewRegistry(scope.DefaultCluster)
			reg.Set(scope.DefaultCluster, k)
			r, store := ownerOperationRoutes(t, reg)
			if tc.name == "transfer" {
				target := seedUser(t, store, "frank", "viewer", "recipient-password")
				tc.body = map[string]any{"userId": target}
			}

			rr := doWithUser(t, r, tc.method, tc.path, tc.body, serverOwnerUser())
			if rr.Code != http.StatusNotFound {
				t.Fatalf("former owner got %d %s, want 404", rr.Code, rr.Body)
			}
			if *patches != 1 {
				t.Fatalf("patch attempts = %d, want 1 (no retry after the re-check refuses)", *patches)
			}
			obj, err := k.Dynamic.Resource(kube.GVRs["servers"]).
				Namespace("gameplane-games").Get(t.Context(), "alpha", metav1.GetOptions{})
			if err != nil {
				t.Fatalf("get alpha: %v", err)
			}
			tc.unchanged(t, obj)
		})
	}
}

func TestOwnerOnlyOps_AdminRetriesAfterConcurrentChange(t *testing.T) {
	k := fakeKubeClient(versionedOwnedServerObj("alpha", nil))
	enforcePatchResourceVersion(t, k)
	patches := changeOwnerBeforePatches(t, k, "alpha", otherOwnerID, 1)
	reg := kube.NewRegistry(scope.DefaultCluster)
	reg.Set(scope.DefaultCluster, k)
	r, store := ownerOperationRoutes(t, reg)
	target := seedUser(t, store, "gina", "viewer", "recipient-password")

	rr := doWithUser(t, r, "POST", "/servers/alpha:transfer", map[string]any{"userId": target}, testAdminUser())
	if rr.Code != http.StatusNoContent {
		t.Fatalf("admin got %d %s, want 204 after a re-checked retry", rr.Code, rr.Body)
	}
	if *patches != 2 {
		t.Fatalf("patch attempts = %d, want 2 (conflict, then retry)", *patches)
	}
	if got := serverAnnotations(t, k, "alpha")[ownerIDAnnotation]; got != strconv.FormatInt(target, 10) {
		t.Fatalf("owner = %q, want %d", got, target)
	}
}

func TestOwnerOnlyOps_PersistentConflictReturns409(t *testing.T) {
	k := fakeKubeClient(versionedOwnedServerObj("alpha", nil))
	enforcePatchResourceVersion(t, k)
	// The admin stays authorized on every re-check, but the server changes
	// before every patch.
	patches := changeOwnerBeforePatches(t, k, "alpha", otherOwnerID, 1000)
	reg := kube.NewRegistry(scope.DefaultCluster)
	reg.Set(scope.DefaultCluster, k)
	r, store := ownerOperationRoutes(t, reg)
	target := seedUser(t, store, "hank", "viewer", "recipient-password")

	rr := doWithUser(t, r, "POST", "/servers/alpha:transfer", map[string]any{"userId": target}, testAdminUser())
	if rr.Code != http.StatusConflict {
		t.Fatalf("got %d %s, want 409", rr.Code, rr.Body)
	}
	if *patches != ownerOnlyPatchAttempts {
		t.Fatalf("patch attempts = %d, want %d", *patches, ownerOnlyPatchAttempts)
	}
	if got := serverAnnotations(t, k, "alpha")[ownerIDAnnotation]; got != strconv.FormatInt(otherOwnerID, 10) {
		t.Fatalf("owner = %q, want the concurrent owner %d", got, otherOwnerID)
	}
}

func TestOwnerOnlyOps_UnchangedServerPatchesWithResourceVersion(t *testing.T) {
	k := fakeKubeClient(versionedOwnedServerObj("alpha", nil), versionedOwnedServerObj("beta", nil))
	enforcePatchResourceVersion(t, k)
	reg := kube.NewRegistry(scope.DefaultCluster)
	reg.Set(scope.DefaultCluster, k)
	r, store := ownerOperationRoutes(t, reg)
	target := seedUser(t, store, "ivy", "viewer", "recipient-password")

	rr := doWithUser(t, r, "PUT", "/servers/alpha:collaborators", map[string]any{"userIds": []int64{target}}, serverOwnerUser())
	if rr.Code != http.StatusGone {
		t.Fatalf("collaborators: got %d %s", rr.Code, rr.Body)
	}
	if got := serverAnnotations(t, k, "alpha")[collaboratorsAnnotation]; got != "" {
		t.Fatalf("retired route changed collaborators to %q", got)
	}

	rr = doWithUser(t, r, "POST", "/servers/beta:wipe-data", map[string]any{"confirm": "beta"}, serverOwnerUser())
	if rr.Code != http.StatusAccepted {
		t.Fatalf("wipe: got %d %s", rr.Code, rr.Body)
	}
	if got := serverAnnotations(t, k, "beta")[wipeRequestedAnnotation]; got == "" {
		t.Fatal("wipe annotation not set")
	}

	rr = doWithUser(t, r, "POST", "/servers/alpha:transfer", map[string]any{"userId": target}, serverOwnerUser())
	if rr.Code != http.StatusNoContent {
		t.Fatalf("transfer: got %d %s", rr.Code, rr.Body)
	}
	if got := serverAnnotations(t, k, "alpha")[ownerIDAnnotation]; got != strconv.FormatInt(target, 10) {
		t.Fatalf("owner = %q, want %d", got, target)
	}
}
