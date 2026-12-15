package handlers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/GameplanePanel/gameplane/api/internal/ws"
)

func TestCapabilitiesRequireSameTargetAndAccountAfterGateway(t *testing.T) {
	for _, change := range []string{"none", "membership", "session", "client", "management", "server", "namespace"} {
		t.Run(change, func(t *testing.T) {
			ctx := t.Context()
			const ns = scope.DefaultNamespace
			rt, actor, home, _ := inlineTestPlacement(t)
			remote, _ := rt.Registry.Get("remote")
			gs := fleetObject("GameServer", ns, "arena", "remote-server")
			gs.SetResourceVersion("26")
			servers := remote.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns)
			if _, err := servers.Create(ctx, gs, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			if _, err := rt.Store.DB.ExecContext(ctx, `INSERT INTO server_access_memberships(user_id,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,grants)
				VALUES(?,'remote','remote-generation',?,?,'arena','remote-server','[{"action":"server.view"}]')`, actor.ID, ns, "uid-"+ns); err != nil {
				t.Fatal(err)
			}
			probes := 0
			probe := captureProbeFunc(func(ctx context.Context, cluster, namespace, name string) (ws.CaptureGatewayCapabilities, error) {
				probes++
				if cluster != "remote" || namespace != ns || name != "arena" {
					t.Fatal("probe crossed the selected placement")
				}
				var err error
				switch change {
				case "membership":
					_, err = rt.Store.DB.ExecContext(ctx, "DELETE FROM server_access_memberships WHERE user_id=?", actor.ID)
				case "session":
					_, err = rt.Store.DB.ExecContext(ctx, "UPDATE users SET session_epoch=session_epoch+1 WHERE id=?", actor.ID)
				case "client":
					rt.Registry.SetWithUID("remote", "remote-generation", &kube.Client{Typed: remote.Typed, Dynamic: remote.Dynamic})
				case "management":
					rt.Registry.SetManagement(&kube.Client{Typed: home.Typed, Dynamic: home.Dynamic})
				case "server":
					next := gs.DeepCopy()
					next.SetUID("replacement")
					_, err = servers.Update(ctx, next, metav1.UpdateOptions{})
				case "namespace":
					collection := remote.Typed.CoreV1().Namespaces()
					row, getErr := collection.Get(ctx, ns, metav1.GetOptions{})
					if getErr != nil {
						t.Fatal(getErr)
					}
					row.UID = "replacement"
					_, err = collection.Update(ctx, row, metav1.UpdateOptions{})
				}
				if err != nil {
					t.Fatal(err)
				}
				return ws.CaptureGatewayCapabilities{Protocol: "v1", TargetUID: true, CaptureFiles: true, CaptureEnabled: true, DefaultRetentionSeconds: 120, MaxRetentionSeconds: 3600, DefaultMaxDurationSecs: 60, DefaultMaxSizeBytes: 1024}, nil
			})
			r := chi.NewRouter()
			r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
			MountServerCapabilities(r, rt.Registry, probe, captureTestCfg)
			rr := doWithUser(t, r, http.MethodGet, "/servers/arena/capabilities?cluster=remote", nil, actor)
			if probes != 1 {
				t.Fatalf("probes=%d status=%d %s", probes, rr.Code, rr.Body)
			}
			if change == "none" {
				var got serverCapabilities
				if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &got) != nil || got.Target.UID != "remote-server" || !got.Capture.Enabled {
					t.Fatalf("valid capability read: %d %s", rr.Code, rr.Body)
				}
			} else if rr.Code != 404 || strings.Contains(rr.Body.String(), "remote-server") || strings.Contains(rr.Body.String(), "defaultMaxSizeBytes") {
				t.Fatalf("returned stale capabilities: %d %s", rr.Code, rr.Body)
			}
		})
	}
}

func capturePolicyFixture(t *testing.T, privilege string, running bool) (*access.Runtime, *auth.User, *kube.Client, *dynamicfake.FakeDynamicClient) {
	t.Helper()
	rt, actor, k, _ := inlineTestPlacement(t, privilege)
	gs, nc := localCaptureObjects(t, "arena", "cap-visible")
	gs.SetResourceVersion("15")
	nc.SetAnnotations(map[string]string{kube.CaptureBackendAnnotation: "server"})
	if running {
		nc.Object["status"] = map[string]any{"phase": "Running"}
	}
	k.Dynamic = fakeCaptureClient(gs, nc).Dynamic
	return rt, actor, k, k.Dynamic.(*dynamicfake.FakeDynamicClient)
}

func TestCaptureDispatchRechecksPolicyAfterKubernetesRead(t *testing.T) {
	const id = "cap-visible"
	for _, action := range []string{"list", "detail", "delete", "stop", "disable", "start", "enable"} {
		for _, revoke := range []bool{false, true} {
			mode := "permitted"
			if revoke {
				mode = "revoked"
			}
			t.Run(action+"/"+mode, func(t *testing.T) {
				rt, actor, k, dyn := capturePolicyFixture(t, "captures:manage", action == "stop" || action == "disable")
				r := chi.NewRouter()
				auditor := audit.New(rt.Store)
				r.Use(rbac.MiddlewareWithServerAccess(rt, nil, auditor))
				MountCapture(r, rt.Registry, auditor, captureTestCfg, "", "", "")
				method, path, want := http.MethodPost, ":capture-"+action, http.StatusOK
				var body any
				verb, resource, trigger := "get", "networkcaptures", 1
				switch action {
				case "list":
					method, path, verb = http.MethodGet, ":captures", "list"
				case "detail":
					method, path = http.MethodGet, ":capture?id="+id
				case "delete":
					method, path = http.MethodDelete, ":capture?id="+id
				case "stop":
					body = map[string]string{"captureId": id}
					trigger = 2
				case "start":
					body = captureStartReq{MaxDurationSeconds: 60, MaxSizeBytes: 1024}
					verb, want = "list", http.StatusAccepted
				case "disable":
					verb = "list"
				case "enable":
					resource, trigger = "gameservers", 2
				}
				reads := 0
				dyn.PrependReactor(verb, resource, func(clienttesting.Action) (bool, runtime.Object, error) {
					reads++
					if reads == trigger && revoke {
						if _, err := rt.Store.DB.ExecContext(t.Context(), "DELETE FROM role_permissions WHERE role_name=? AND permission='captures:manage'", actor.Role); err != nil {
							t.Fatal(err)
						}
					}
					return false, nil, nil
				})
				rr := doWithUser(t, r, method, "/servers/arena"+path, body, actor)
				if revoke {
					want = http.StatusForbidden
				}
				if reads < trigger || rr.Code != want {
					t.Fatalf("reads=%d status=%d want=%d %s", reads, rr.Code, want, rr.Body)
				}
				if revoke {
					if strings.Contains(rr.Body.String(), id) {
						t.Fatal("capture metadata escaped after revocation")
					}
					for _, a := range dyn.Actions() {
						if a.GetVerb() != "get" && a.GetVerb() != "list" {
							t.Fatalf("revoked operation dispatched %s %s", a.GetVerb(), a.GetResource())
						}
					}
					return
				}
				if action == "stop" || action == "disable" {
					if getCaptureObj(t, k, id).GetAnnotations()[kube.CaptureStopRequestedAnnotation] == "" {
						t.Fatal("authorized capture stop was lost")
					}
				}
				if action == "list" || action == "detail" {
					if !strings.Contains(rr.Body.String(), id) {
						t.Fatal("authorized capture missing")
					}
				}
			})
		}
	}
}

func TestCaptureCleanupRechecksDeletionAfterSidecar(t *testing.T) {
	rt, actor, k, dyn := capturePolicyFixture(t, "captures:manage", false)
	calls := 0
	h := &captureHandler{reg: rt.Registry, auditor: audit.New(rt.Store), cfg: captureTestCfg}
	h.tlsClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Method != "DELETE" || req.URL.Path != "/v1/targets/server-uid/captures/cap-visible/uids/capture-uid/file" {
			t.Fatalf("unbound cleanup: %v", req.URL)
		}
		if _, err := rt.Store.DB.ExecContext(t.Context(), "UPDATE users SET suspended=1 WHERE id=?", actor.ID); err != nil {
			t.Fatal(err)
		}
		return &http.Response{StatusCode: 204, Body: io.NopCloser(strings.NewReader(""))}, nil
	})}
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil, h.auditor))
	r.Delete("/servers/{name}:capture", h.captureDelete)
	rr := doWithUser(t, r, http.MethodDelete, "/servers/arena:capture?id=cap-visible", nil, actor)
	if calls != 1 || rr.Code != 403 {
		t.Fatalf("calls=%d status=%d %s", calls, rr.Code, rr.Body)
	}
	for _, a := range dyn.Actions() {
		if a.GetVerb() == "delete" {
			t.Fatal("capture deleted after account suspension")
		}
	}
	if nc, err := k.GetNetworkCapture(t.Context(), scope.DefaultNamespace, "cap-visible"); err != nil || nc == nil || nc.UID != "capture-uid" {
		t.Fatalf("record not preserved: %v %v", nc, err)
	}
}

func TestCaptureListIgnoresOtherServerAndRejectsPartialInventory(t *testing.T) {
	rt, actor, _, dyn := capturePolicyFixture(t, "captures:server:read", false)
	_, nc := localCaptureObjects(t, "arena", "cap-visible")
	nc.SetAnnotations(map[string]string{kube.CaptureBackendAnnotation: "server"})
	other := newCaptureNetworkCapture("cap-hidden", "private", "Completed")
	other.Object["status"] = "unrelated malformed status"
	incomplete := false
	dyn.PrependReactor("list", "networkcaptures", func(clienttesting.Action) (bool, runtime.Object, error) {
		list := &unstructured.UnstructuredList{Items: []unstructured.Unstructured{*other, *nc}}
		if incomplete {
			n := int64(1)
			list.SetRemainingItemCount(&n)
		}
		return true, list, nil
	})
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	MountCapture(r, rt.Registry, audit.New(rt.Store), captureTestCfg, "", "", "")
	const path = "/servers/arena:captures"
	rr := doWithUser(t, r, "GET", path, nil, actor)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), "cap-visible") || strings.Contains(rr.Body.String(), "cap-hidden") {
		t.Fatalf("unexpected scoped capture list: %d %s", rr.Code, rr.Body)
	}
	incomplete = true
	rr = doWithUser(t, r, "GET", path, nil, actor)
	if rr.Code < 500 || strings.Contains(rr.Body.String(), "cap-") {
		t.Fatalf("partial list released: %d %s", rr.Code, rr.Body)
	}
}
