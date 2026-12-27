package handlers

import (
	"net/http"
	"reflect"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestCreatePasswordProtectionSurvivesCatalogRace(t *testing.T) {
	for _, cluster := range []string{scope.DefaultCluster, "remote"} {
		for _, schema := range []string{"available", "missing", "malformed"} {
			t.Run(cluster+"/"+schema, func(t *testing.T) {
				tmpl := redactTemplate()
				if schema == "malformed" {
					tmpl.Object["spec"].(map[string]any)["configSchema"] = "invalid"
				}
				k := fakeKubeClient(tmpl)
				if schema == "missing" {
					k = fakeKubeClient()
				}
				fake := k.Dynamic.(*dynamicfake.FakeDynamicClient)
				fake.PrependReactor("create", "gameservers", func(action clienttesting.Action) (bool, runtime.Object, error) {
					obj := action.(clienttesting.CreateAction).GetObject().(*unstructured.Unstructured)
					obj.SetUID(types.UID("created-" + obj.GetName()))
					// Change the catalog after classification but before persistence,
					// then force redaction to resolve rules using the new server UID.
					return false, nil, fake.Tracker().Update(kube.GVRs["templates"], catalogWithoutPasswords(), "")
				})
				rt := fakeWorkloadRuntime(t, k, cluster)
				user := workloadTestActor(t, rt.Store, "config-admin", "admin")
				router := authenticatedWorkloadRoutes(rt, user)
				query := "?cluster=" + cluster
				gs := serverWithConfig("alpha", plainConfig())
				gs.SetAnnotations(map[string]string{kube.ProtectedConfigKeysAnnotation: "[]"})
				rr := doWithUser(t, router, http.MethodPost, "/servers/"+query, gs.Object, user)
				if schema != "available" {
					if rr.Code != http.StatusForbidden {
						t.Fatalf("created against an unverified catalog: %d %s", rr.Code, rr.Body)
					}
					if _, err := k.GetServer(t.Context(), redactNS, "alpha"); !apierrors.IsNotFound(err) {
						t.Fatalf("unverified creation reached Kubernetes: %v", err)
					}
					return
				}
				if rr.Code != http.StatusCreated {
					t.Fatalf("create: %d %s", rr.Code, rr.Body)
				}
				assertNoSecretLeak(t, rr.Body.String())
				if configFromBody(t, rr.Body.Bytes())["MOTD"] != "hello" {
					t.Fatal("verified ordinary field was needlessly redacted")
				}
				created, err := k.GetServer(t.Context(), redactNS, "alpha")
				if err != nil {
					t.Fatal(err)
				}
				keys, err := kube.ProtectedConfigKeys(created.GetAnnotations())
				want := []string{"ADMIN_PASSWORD", "RCON_PASSWORD"}
				if err != nil || !reflect.DeepEqual(keys, want) {
					t.Fatalf("creation lost password classification: %v %v", keys, err)
				}
				if !reflect.DeepEqual(storedConfig(t, k, "alpha"), plainConfig()) {
					t.Fatal("creation changed stored config")
				}
				for _, path := range []string{"/servers/alpha", "/servers/"} {
					rr = doWithUser(t, router, http.MethodGet, path+query, nil, user)
					if rr.Code != http.StatusOK {
						t.Fatalf("read: %d %s", rr.Code, rr.Body)
					}
					assertNoSecretLeak(t, rr.Body.String())
				}
			})
		}
	}
}

func TestCreateDoesNotProtectEmptyOrOrdinaryValues(t *testing.T) {
	k := fakeKubeClient(redactTemplate())
	gs := serverWithConfig("alpha", map[string]any{"MOTD": "hello", "RCON_PASSWORD": "", "ADMIN_PASSWORD": ""})
	rr := do(t, adminWorkloadRoutes(t, k), http.MethodPost, "/servers/", gs.Object)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rr.Code, rr.Body)
	}
	created, err := k.GetServer(t.Context(), redactNS, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	if _, found := created.GetAnnotations()[kube.ProtectedConfigKeysAnnotation]; found {
		t.Fatal("empty or ordinary value acquired persistent password protection")
	}
}

func TestUnpinnedUpdateProtectsNewPasswordsUsingLiveRules(t *testing.T) {
	for _, cluster := range []string{scope.DefaultCluster, "remote"} {
		for _, failedLookup := range []bool{false, true} {
			name := cluster + "/available"
			if failedLookup {
				name = cluster + "/unavailable"
			}
			t.Run(name, func(t *testing.T) {
				gs := serverWithConfig("alpha", map[string]any{"MOTD": "hello", "RCON_PASSWORD": "", "ADMIN_PASSWORD": ""})
				gs.SetUID("uid-alpha")
				// Empty protection is retired only at an authoritative pin update.
				gs.SetAnnotations(map[string]string{kube.ProtectedConfigKeysAnnotation: `["OLD_PASSWORD"]`})
				k := fakeKubeClient(redactTemplate(), gs)
				fake := k.Dynamic.(*dynamicfake.FakeDynamicClient)
				rt := fakeWorkloadRuntime(t, k, cluster)
				user := workloadTestActor(t, rt.Store, "config-admin", "admin")
				router := authenticatedWorkloadRoutes(rt, user)
				if failedLookup {
					// The route authorization lost its schema. A later valid
					// catalog cannot supply authority retroactively.
					firstRead := true
					fake.PrependReactor("get", "gametemplates", func(clienttesting.Action) (bool, runtime.Object, error) {
						if firstRead {
							firstRead = false
							return true, nil, apierrors.NewServiceUnavailable("transient catalog error")
						}
						return false, nil, nil
					})
				}
				body := updateBody(plainConfig())
				delete(body["metadata"].(map[string]any), "namespace")
				// Replace the schema during persistence. The response must retain
				// password protection even though the subsequent read sees strings.
				fake.PrependReactor("update", "gameservers", func(action clienttesting.Action) (bool, runtime.Object, error) {
					if action.(clienttesting.UpdateAction).GetObject().(*unstructured.Unstructured).GetUID() != gs.GetUID() {
						t.Error("update did not pin the live server UID")
					}
					return false, nil, fake.Tracker().Update(kube.GVRs["templates"], catalogWithoutPasswords(), "")
				})
				query := "?cluster=" + cluster
				rr := doWithUser(t, router, http.MethodPut, "/servers/alpha"+query, body, user)
				if failedLookup {
					if rr.Code != http.StatusForbidden || !reflect.DeepEqual(storedConfig(t, k, "alpha"), specConfig(t, gs.Object)) {
						t.Fatalf("unverified update changed stored settings: %d %s", rr.Code, rr.Body)
					}
					assertNoSecretLeak(t, rr.Body.String())
					return
				}
				if rr.Code != http.StatusOK {
					t.Fatalf("update: %d %s", rr.Code, rr.Body)
				}
				assertNoSecretLeak(t, rr.Body.String())
				if configFromBody(t, rr.Body.Bytes())["MOTD"] != "hello" {
					t.Fatal("verified ordinary field was needlessly redacted")
				}
				stored, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(redactNS).Get(t.Context(), "alpha", metav1.GetOptions{})
				if err != nil {
					t.Fatal(err)
				}
				keys, err := kube.ProtectedConfigKeys(stored.GetAnnotations())
				want := []string{"ADMIN_PASSWORD", "OLD_PASSWORD", "RCON_PASSWORD"}
				if err != nil || !reflect.DeepEqual(keys, want) {
					t.Fatalf("update lost existing or newly populated password classification: %v %v", keys, err)
				}
				if !reflect.DeepEqual(storedConfig(t, k, "alpha"), plainConfig()) {
					t.Fatal("update changed stored config")
				}
				rr = doWithUser(t, router, http.MethodGet, "/servers/alpha"+query, nil, user)
				if rr.Code != http.StatusOK {
					t.Fatalf("read: %d %s", rr.Code, rr.Body)
				}
				assertNoSecretLeak(t, rr.Body.String())
			})
		}
	}
}

func TestUnpinnedUpdateKeepsMalformedProtectionFailClosed(t *testing.T) {
	gs := serverWithConfig("alpha", plainConfig())
	gs.SetAnnotations(map[string]string{kube.ProtectedConfigKeysAnnotation: "invalid"})
	k := fakeKubeClient(redactTemplate(), gs)
	rr := do(t, adminWorkloadRoutes(t, k), http.MethodPut, "/servers/alpha", updateBody(plainConfig()))
	if rr.Code != http.StatusOK {
		t.Fatalf("update: %d %s", rr.Code, rr.Body)
	}
	for key, value := range configFromBody(t, rr.Body.Bytes()) {
		if value != configRedactedMarker {
			t.Fatalf("malformed protection exposed %s", key)
		}
	}
	stored, err := k.GetServer(t.Context(), redactNS, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	if stored.GetAnnotations()[kube.ProtectedConfigKeysAnnotation] != "invalid" {
		t.Fatal("PUT repaired malformed protection without authoritative admission")
	}
}

func TestUnpinnedProtectedOrdinaryValueRequiresFreshReplacement(t *testing.T) {
	for _, value := range []string{"hello", configRedactedMarker, "fresh ordinary value"} {
		t.Run(value, func(t *testing.T) {
			gs := serverWithConfig("alpha", plainConfig())
			gs.SetAnnotations(map[string]string{kube.ProtectedConfigKeysAnnotation: `["MOTD","ADMIN_PASSWORD"]`})
			tmpl := redactTemplate()
			fields, _, _ := unstructured.NestedSlice(tmpl.Object, "spec", "configSchema")
			fields[0].(map[string]any)["required"] = true
			_ = unstructured.SetNestedSlice(tmpl.Object, fields, "spec", "configSchema")
			k := fakeKubeClient(tmpl, gs)
			cfg := plainConfig()
			cfg["MOTD"] = value
			rr := do(t, adminWorkloadRoutes(t, k), http.MethodPut, "/servers/alpha", updateBody(cfg))
			if rr.Code != http.StatusOK {
				t.Fatalf("update: %d %s", rr.Code, rr.Body)
			}
			stored, err := k.GetServer(t.Context(), redactNS, "alpha")
			if err != nil {
				t.Fatal(err)
			}
			keys, err := kube.ProtectedConfigKeys(stored.GetAnnotations())
			if err != nil {
				t.Fatal(err)
			}
			protected := false
			for _, key := range keys {
				protected = protected || key == "MOTD"
			}
			fresh := value == "fresh ordinary value"
			if protected == fresh {
				t.Fatalf("fresh=%v, protected=%v", fresh, protected)
			}
			want := any(configRedactedMarker)
			if fresh {
				want = value
			}
			if configFromBody(t, rr.Body.Bytes())["MOTD"] != want {
				t.Fatal("unsafe response classification")
			}
			assertNoSecretLeak(t, rr.Body.String())
		})
	}
}
