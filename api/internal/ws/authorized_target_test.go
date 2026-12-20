package ws

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

type authorizationSnapshot struct{ uid string }

func (authorizationSnapshot) IDs() []string { return []string{"local", "remote"} }
func (a authorizationSnapshot) GetServer(context.Context, string, string, string) (*unstructured.Unstructured, error) {
	return &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "alpha", "namespace": "gameplane-games", "uid": a.uid,
			"annotations": map[string]any{"gameplane.local/owner-id": "42"}},
	}}, nil
}

func TestStreamOwnershipCannotRebindToReplacementServer(t *testing.T) {
	k := &kube.Client{}
	reg := streamTestRegistry(k)
	_, authorize := logSession(t, reg, "local", liveLogGrants)
	handler := authorize(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		const ns = "gameplane-games"
		if _, err := serverPod(ctx, k, ns, "alpha"); err != nil {
			t.Fatal(err)
		}
		// Replace the server and repair its entire ownership chain. The same
		// name is a valid workload again, but the original grant must fail.
		gs := streamTestServer()
		gs.SetUID("replacement")
		if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Update(ctx, gs, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		sets := k.Typed.AppsV1().StatefulSets(ns)
		ss, err := sets.Get(ctx, "alpha", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		ss.OwnerReferences[0].UID = gs.GetUID()
		if _, err := sets.Update(ctx, ss, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		if _, err := k.ServerPod(ctx, ns, "alpha", gs.GetUID()); err != nil {
			t.Fatal(err)
		}
		if _, err := serverPod(ctx, k, ns, "alpha"); err == nil || StreamAuthorized(ctx) {
			t.Fatal("authorization rebound to a same-named replacement")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/ws/servers/alpha/logs/pod", nil))
	if response.Code != http.StatusNoContent {
		t.Fatalf("authorization fixture did not reach handler: %d", response.Code)
	}
}

func TestStreamDispatchCannotChangeOperationOrPlacement(t *testing.T) {
	k := &kube.Client{}
	reg := streamTestRegistry(k)
	other := &kube.Client{}
	otherReg := streamTestRegistry(other)
	reg.Set("remote", other)
	_, authorize := logSession(t, reg, "local", "")
	if rbac.LogReplayAllowed(t.Context()) || rbac.SetupLogsAllowed(t.Context()) {
		t.Fatal("missing dispatch granted history or setup output")
	}
	for _, change := range []string{"query", "path", "client", "registry", "non-stream"} {
		t.Run(change, func(t *testing.T) {
			path := "/ws/servers/alpha/logs/pod"
			if change == "non-stream" {
				path = "/servers/alpha"
			}
			rec := httptest.NewRecorder()
			called := false
			authorize(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				called = true
				if change != "non-stream" && rbac.LogClient(req) != k {
					t.Fatal("missing authorized client")
				}
				selected := reg
				switch change {
				case "query":
					req.URL.RawQuery = "cluster=remote"
				case "path":
					req.URL.Path = "/ws/servers/alpha/console-pty"
				case "client":
					reg.Set("local", other)
					defer reg.Set("local", k)
				case "registry":
					selected = otherReg
				case "non-stream":
					req.URL.Path = "/ws/servers/alpha/logs/pod"
				}
				if _, ok := streamClient(w, req, selected); ok {
					t.Error("accepted different stream operation or cluster")
				}
			})).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
			if !called || rec.Code != http.StatusForbidden {
				t.Fatalf("called=%v, status=%d", called, rec.Code)
			}
		})
	}
}
