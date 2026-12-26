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
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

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
