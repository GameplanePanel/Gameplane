package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestEventsRecheckPolicyAfterFinalScopeRead(t *testing.T) {
	for _, tc := range []struct {
		path      string
		deleted   bool
		finalRead int
	}{
		{"servers", false, 2},
		{"servers", true, 3},
		{"backups", false, 3},
		{"backups", true, 3},
		{"restores", false, 3},
		{"schedules", false, 3},
		{"templates", false, 1},
	} {
		name := tc.path
		if tc.deleted {
			name += "/deleted"
		}
		for _, revoke := range []bool{false, true} {
			scenario, want := "unchanged", 2
			if revoke {
				scenario, want = "revoked", 1
			}
			t.Run(name+"/"+scenario, func(t *testing.T) {
				ctx := t.Context()
				k, rows := eventObjects()
				rt := fleetTestRuntime(t, clusterTestRegistry(k))
				caller := &auth.User{
					ID: 9, Username: "events-reader",
					Perms: map[string]map[string]map[string]struct{}{
						scope.DefaultCluster: {"*": eventsPermSet("servers:read", "templates:read", "backups:read", "schedules:read")},
					},
				}
				seedFleetActor(t, rt, caller)
				router := eventSessionRouter(t, rt, caller.ID)
				gvr := kube.GVRs[tc.path]
				obj := rows[gvr.Resource]
				fw := watch.NewFakeWithChanSize(2, false)
				fw.Add(obj.DeepCopy())
				if tc.deleted {
					fw.Delete(obj.DeepCopy())
				} else {
					fw.Modify(obj.DeepCopy())
				}
				fw.Stop()
				k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependWatchReactor("*", func(a ktesting.Action) (bool, watch.Interface, error) {
					if a.GetResource() == gvr {
						return true, fw, nil
					}
					return true, watch.NewEmptyWatch(), nil
				})

				reads := 0
				w := &deleteOnFlush{ResponseRecorder: httptest.NewRecorder(), afterFirst: func() {
					if tc.deleted {
						if err := k.Dynamic.Resource(gvr).Namespace(scope.DefaultNamespace).Delete(ctx, obj.GetName(), metav1.DeleteOptions{}); err != nil {
							t.Error(err)
						}
					}
					k.Typed.(*kubefake.Clientset).PrependReactor("get", "namespaces", func(a ktesting.Action) (bool, runtime.Object, error) {
						get, ok := a.(ktesting.GetAction)
						if !ok || get.GetName() != scope.DefaultNamespace {
							return false, nil, nil
						}
						reads++
						if revoke && reads == tc.finalRead {
							var err error
							if tc.path == "templates" {
								_, err = rt.Store.DB.ExecContext(ctx, "DELETE FROM user_role_bindings WHERE user_id=?", caller.ID)
							} else {
								_, err = rt.Store.DB.ExecContext(ctx, `INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
									VALUES('frame',?,'local','local-generation',?,?,'world','server-uid','server.view','[]')`, caller.ID, scope.DefaultNamespace, "uid-"+scope.DefaultNamespace)
							}
							if err != nil {
								t.Error(err)
							}
						}
						return false, nil, nil
					})
				}}
				router.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "/events", nil))
				if w.Code != http.StatusOK || reads != tc.finalRead {
					t.Fatalf("status %d, namespace reads %d, want 200 and %d", w.Code, reads, tc.finalRead)
				}
				body := w.Body.String()
				_, frames, _ := strings.Cut(body, "data: ")
				first, _, _ := strings.Cut(frames, "data: ")
				if !strings.Contains(first, `"eventType":"ADDED"`) || strings.Count(body, "data: ") != want {
					t.Fatalf("want %d frames starting with ADDED, got %q", want, body)
				}
			})
		}
	}
}

func TestLocalServerEventRefreshesEachFrameUnderWatchPin(t *testing.T) {
	for _, mode := range []string{"updated", "server", "registration", "namespace", "handoff"} {
		t.Run(mode, func(t *testing.T) {
			gs := serverWithConfig("alpha", plainConfig())
			testObjectIdentity(gs)
			k := fleetTestClient(redactTemplate(), gs)
			// Both notifications describe the first version. Only the verified
			// live object may contribute values to the second frame.
			queueServerEvents(k, gs, gs)
			r := eventFixture(t, clusterTestRegistry(k), testAdminUser())
			typed := k.Typed.(*kubefake.Clientset)
			var system, games int
			w := &deleteOnFlush{ResponseRecorder: httptest.NewRecorder(), afterFirst: func() {
				live := gs.DeepCopy()
				live.SetResourceVersion("2")
				if mode == "server" {
					live.SetUID("replacement")
				}
				if err := unstructured.SetNestedField(live.Object, "current-description", "spec", "config", "MOTD"); err != nil {
					t.Fatal(err)
				}
				if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(gs.GetNamespace()).Update(t.Context(), live, metav1.UpdateOptions{}); err != nil {
					t.Fatal(err)
				}
				typed.PrependReactor("get", "namespaces", func(a ktesting.Action) (bool, runtime.Object, error) {
					name := a.(ktesting.GetAction).GetName()
					var replace bool
					switch name {
					case metav1.NamespaceSystem:
						system++
						replace = mode == "registration"
					case scope.DefaultNamespace:
						games++
						replace = mode == "namespace" || mode == "handoff" && games == 2
					}
					if replace {
						return true, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, UID: "replacement"}}, nil
					}
					return false, nil, nil
				})
			}}
			r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/events", nil))
			body := w.Body.String()
			assertNoSecretLeak(t, body)
			frames := strings.Count(body, "data: ")
			if mode == "updated" {
				if frames != 2 || system != 2 || games != 2 || !strings.Contains(body, "current-description") {
					t.Fatalf("got %d frames and %d/%d live UID checks, want two each and the latest description", frames, system, games)
				}
				return
			}
			if frames != 1 || strings.Contains(body, "current-description") || (mode == "handoff" && games != 2) {
				t.Fatalf("unexpected frame after replacement, got %d frames and %d/%d scope reads", frames, system, games)
			}
		})
	}
}
