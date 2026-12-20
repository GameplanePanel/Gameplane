package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestClonePasswordProtectionSurvivesCatalogRaceAndMutation(t *testing.T) {
	for _, cluster := range []string{scope.DefaultCluster, "remote"} {
		t.Run(cluster, func(t *testing.T) {
			k := fakeKubeClient(redactTemplate())
			src := serverWithConfig("alpha", plainConfig())
			pinRedactionTemplate(t, k, src, redactTemplate())
			if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(redactNS).Create(t.Context(), src, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			fake := k.Dynamic.(*dynamicfake.FakeDynamicClient)
			fake.PrependReactor("create", "gameservers", func(action clienttesting.Action) (bool, runtime.Object, error) {
				obj := action.(clienttesting.CreateAction).GetObject().(*unstructured.Unstructured)
				obj.SetUID(types.UID("clone-" + obj.GetName())) // Force the real API server's post-Create cache miss.
				return false, nil, fake.Tracker().Update(kube.GVRs["templates"], catalogWithoutPasswords(), "")
			})
			rt := fakeWorkloadRuntime(t, k, cluster)
			reg, store := rt.Registry, rt.Store
			user := workloadTestActor(t, store, "clone-admin", "admin")
			router := authenticatedWorkloadRoutes(rt, user)
			MountOwnership(router, reg, store)
			query := "?cluster=" + cluster
			rr := doWithUser(t, router, http.MethodPost, "/servers/alpha:clone"+query, map[string]any{"newName": "beta"}, user)
			if rr.Code != http.StatusOK {
				t.Fatalf("clone: %d %s", rr.Code, rr.Body)
			}
			assertNoSecretLeak(t, rr.Body.String())
			clone, err := k.GetServer(t.Context(), redactNS, "beta")
			if err != nil {
				t.Fatal(err)
			}
			keys, err := kube.ProtectedConfigKeys(clone.GetAnnotations())
			if err != nil || !reflect.DeepEqual(keys, []string{"ADMIN_PASSWORD", "RCON_PASSWORD"}) {
				t.Fatalf("clone lost inherited password classification: %v %v", keys, err)
			}
			for _, path := range []string{"/servers/beta", "/servers/"} {
				rr = doWithUser(t, router, http.MethodGet, path+query, nil, user)
				if rr.Code != http.StatusOK {
					t.Fatalf("read: %d %s", rr.Code, rr.Body)
				}
				assertNoSecretLeak(t, rr.Body.String())
			}
			body := updateBody(map[string]any{"MOTD": "hello", "RCON_PASSWORD": configRedactedMarker, "ADMIN_PASSWORD": configRedactedMarker})
			body["metadata"].(map[string]any)["name"] = clone.GetName()
			body["metadata"].(map[string]any)["resourceVersion"] = clone.GetResourceVersion()
			body["metadata"].(map[string]any)["uid"] = string(clone.GetUID())
			body["metadata"].(map[string]any)["annotations"] = map[string]any{kube.ProtectedConfigKeysAnnotation: "[]"}
			rr = doWithUser(t, router, http.MethodPut, "/servers/beta"+query, body, user)
			if rr.Code != http.StatusOK {
				t.Fatalf("PUT: %d %s", rr.Code, rr.Body)
			}
			assertNoSecretLeak(t, rr.Body.String())
			if !reflect.DeepEqual(storedConfig(t, k, "beta"), plainConfig()) {
				t.Fatal("PUT lost stored secrets")
			}
			bob := seedUser(t, store, "bob", "viewer", "recipient-password")
			rr = doWithUser(t, router, http.MethodPost, "/servers/beta:transfer"+query, map[string]any{"userId": bob}, user)
			if rr.Code != http.StatusNoContent {
				t.Fatalf("transfer: %d %s", rr.Code, rr.Body)
			}
			rr = doWithUser(t, router, http.MethodGet, "/servers/beta"+query, nil, user)
			assertNoSecretLeak(t, rr.Body.String())
			// A second-generation clone must inherit the source classification,
			// even though that source has no pin yet.
			if err := fake.Tracker().Update(kube.GVRs["templates"], redactTemplate(), ""); err != nil {
				t.Fatal(err)
			}
			rr = doWithUser(t, router, http.MethodPost, "/servers/beta:clone"+query, map[string]any{"newName": "gamma"}, user)
			if rr.Code != http.StatusOK {
				t.Fatalf("second clone: %d %s", rr.Code, rr.Body)
			}
			assertNoSecretLeak(t, rr.Body.String())
			grandchild, err := k.GetServer(t.Context(), redactNS, "gamma")
			if err != nil {
				t.Fatal(err)
			}
			if grandchild.GetAnnotations()[kube.ProtectedConfigKeysAnnotation] != clone.GetAnnotations()[kube.ProtectedConfigKeysAnnotation] {
				t.Fatal("clone of clone lost password classification")
			}
		})
	}
}

func TestProtectedConfigMetadataFailsClosedAndCannotBeForged(t *testing.T) {
	for _, raw := range []string{"", "null", `"PASSWORD"`, `[1]`, `[""]`} {
		gs := serverWithConfig("alpha", plainConfig())
		gs.SetAnnotations(map[string]string{kube.ProtectedConfigKeysAnnotation: raw})
		newConfigRuleCache(fakeKubeClient(catalogWithoutPasswords())).redact(t.Context(), gs)
		for key, value := range specConfig(t, gs.Object) {
			if value != configRedactedMarker {
				t.Fatalf("malformed metadata exposed %s", key)
			}
		}
	}
	gs := serverWithConfig("alpha", plainConfig())
	gs.SetAnnotations(map[string]string{kube.ProtectedConfigKeysAnnotation: `["MOTD"]`})
	k := fakeKubeClient(redactTemplate())
	rr := do(t, adminWorkloadRoutes(t, k), http.MethodPost, "/servers/", gs.Object)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rr.Code, rr.Body)
	}
	stored, err := k.GetServer(t.Context(), redactNS, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	keys, err := kube.ProtectedConfigKeys(stored.GetAnnotations())
	if err != nil || !reflect.DeepEqual(keys, []string{"ADMIN_PASSWORD", "RCON_PASSWORD"}) {
		t.Fatalf("generic create did not replace client metadata with verified password keys: %v %v", keys, err)
	}
}

func TestCloneAndCSIRespectSourceContentBlock(t *testing.T) {
	for _, field := range []string{"mods", "modpack"} {
		t.Run(field, func(t *testing.T) {
			rt, user, k, gs := inlineTestPlacement(t, "servers:read", "servers:write", "templates:read")
			resources := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(gs.GetNamespace())
			templates := k.Dynamic.Resource(kube.GVRs["templates"])
			tmpl, err := templates.Get(t.Context(), "game", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			tmpl.Object["spec"] = map[string]any{"capabilities": map[string]any{"mods": map[string]any{
				"idList":   map[string]any{"env": "MODS"},
				"registry": map[string]any{"providers": []any{map[string]any{"provider": "modrinth", "modpacks": map[string]any{"refEnv": "PACK"}}}},
			}}}
			if _, err := templates.Update(t.Context(), tmpl, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			if field == "mods" {
				writeModIDs(gs, []ModID{{ID: "private"}})
			} else {
				_ = unstructured.SetNestedMap(gs.Object, map[string]any{"provider": "modrinth", "project": "private", "version": "v1"}, "spec", "modpack")
			}
			if _, err := resources.Update(t.Context(), gs, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			check := func(visible bool) {
				t.Helper()
				ctx := auth.WithUser(t.Context(), user)
				b, err := rt.RecoveryBinding(ctx, user.ID, "local", gs.GetNamespace(), gs.GetName(), string(gs.GetUID()))
				if err != nil {
					t.Fatal(err)
				}
				for _, backup := range []bool{false, true} {
					if copySettingsVisible(ctx, b, gs, backup) != visible {
						t.Fatalf("wrong visibility backup %v, expected %v", backup, visible)
					}
				}
			}
			check(true)
			if err := blockContentAction(t.Context(), rt, user.ID, "content.view"); err != nil {
				t.Fatal(err)
			}
			check(false)
			r := chi.NewRouter()
			r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
			MountLifecycle(r, rt.Registry)
			rr := doWithUser(t, r, http.MethodPost, "/servers/arena:clone", map[string]any{"newName": "copy"}, user)
			if rr.Code != 403 {
				t.Fatalf("clone %d %s", rr.Code, rr.Body)
			}
			if _, err := resources.Get(t.Context(), "copy", metav1.GetOptions{}); err == nil {
				t.Fatal("copied hidden content")
			}
		})
	}
}

func TestCloneRejectsSourceChangeBeforeAdmission(t *testing.T) {
	for _, change := range []string{"label", "permission", "delete"} {
		t.Run(change, func(t *testing.T) {
			rt, user, k, gs := inlineTestPlacement(t, "servers:read", "servers:write", "templates:read")
			dynamic := k.Dynamic.(*dynamicfake.FakeDynamicClient)
			reads := 0
			dynamic.PrependReactor("get", "gameservers", func(clienttesting.Action) (bool, runtime.Object, error) {
				reads++
				if reads != 2 {
					return false, nil, nil
				}
				target := gs.DeepCopy()
				switch change {
				case "permission":
					if err := blockContentAction(t.Context(), rt, user.ID, "server.view"); err != nil {
						t.Fatal(err)
					}
				case "label":
					target.SetLabels(map[string]string{"game": "changed"})
				case "delete":
					now := metav1.Now()
					target.SetDeletionTimestamp(&now)
				}
				return true, target, nil
			})
			r := chi.NewRouter()
			r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
			MountLifecycle(r, rt.Registry)
			rec := doWithUser(t, r, "POST", "/servers/arena:clone", map[string]any{"newName": "copy"}, user)
			if rec.Code < 400 || reads < 2 {
				t.Fatalf("%s got %d %s", change, rec.Code, rec.Body)
			}
			if _, err := k.GetServer(t.Context(), gs.GetNamespace(), "copy"); err == nil {
				t.Fatal("created rejected clone")
			}
		})
	}
}

func TestCloneReceiptRequiresCurrentDestination(t *testing.T) {
	for _, change := range []string{"unchanged", "block", "replacement", "namespace", "management"} {
		t.Run(change, func(t *testing.T) {
			const ns = scope.DefaultNamespace
			ctx := t.Context()
			k := fakeKubeClient(redactTemplate(), serverWithConfig("alpha", plainConfig()))
			rt := fakeWorkloadRuntime(t, k, scope.DefaultCluster)
			actor := workloadTestActor(t, rt.Store, "creator", "admin")
			id, err := rt.Registry.ResolveWorkloadScope(ctx, scope.DefaultCluster, ns)
			if err != nil {
				t.Fatal(err)
			}
			dyn := k.Dynamic.(*dynamicfake.FakeDynamicClient)
			dyn.PrependReactor("create", "gameservers", func(a clienttesting.Action) (bool, runtime.Object, error) {
				created := a.(clienttesting.CreateAction).GetObject().(*unstructured.Unstructured).DeepCopy()
				testObjectIdentity(created)
				stored := created.DeepCopy()
				switch change {
				case "block":
					_, err := rt.Store.DB.ExecContext(ctx, `INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
						VALUES('clone-view',?,?,?,?,?,?,?,'server.view','[]')`, actor.ID, id.Cluster, id.RegistrationUID, ns, id.NamespaceUID, created.GetName(), string(created.GetUID()))
					if err != nil {
						t.Fatal(err)
					}
				case "replacement":
					stored.SetUID("replacement")
				case "namespace":
					namespaces := k.Typed.CoreV1().Namespaces()
					row, err := namespaces.Get(ctx, ns, metav1.GetOptions{})
					if err != nil {
						t.Fatal(err)
					}
					row.UID = "new-namespace"
					if _, err = namespaces.Update(ctx, row, metav1.UpdateOptions{}); err != nil {
						t.Fatal(err)
					}
				case "management":
					rt.Registry.SetManagement(&kube.Client{Typed: k.Typed, Dynamic: k.Dynamic})
				}
				return true, created, dyn.Tracker().Create(kube.GVRs["servers"], stored, ns)
			})
			rec := do(t, authenticatedWorkloadRoutes(rt, actor), http.MethodPost, "/servers/alpha:clone", map[string]any{"newName": "beta"})
			if rec.Code != http.StatusOK || !reflect.DeepEqual(storedConfig(t, k, "beta"), plainConfig()) {
				t.Fatalf("clone did not commit: %d %s", rec.Code, rec.Body)
			}
			if change == "unchanged" {
				var receipt metav1.PartialObjectMetadata
				if err := json.Unmarshal(rec.Body.Bytes(), &receipt); err != nil || receipt.UID != "uid-beta" {
					t.Fatalf("missing clone UID: %v %s", err, rec.Body)
				}
			} else if rec.Body.Len() != 0 {
				t.Fatalf("disclosed a clone after %s: %s", change, rec.Body)
			}
		})
	}
}

func TestCloneRecheckUsesUnstampedInputForProvisionOnlyOwner(t *testing.T) {
	rt, user, k, gs := inlineTestPlacement(t, "servers:read", "servers:create", "templates:read")
	owner := httptest.NewRequestWithContext(auth.WithUser(t.Context(), user), http.MethodPost, "/servers/arena:clone", nil)
	stampOwner(gs, owner)
	if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(gs.GetNamespace()).Update(t.Context(), gs, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	MountLifecycle(r, rt.Registry)
	rec := doWithUser(t, r, "POST", "/servers/arena:clone", map[string]any{"newName": "copy"}, user)
	if rec.Code != 200 {
		t.Fatalf("valid owner clone %d %s", rec.Code, rec.Body)
	}
}
