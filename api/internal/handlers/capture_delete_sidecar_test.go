package handlers

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// roundTripFunc adapts a function to http.RoundTripper, letting tests stub
// the transport a *http.Client uses without a real listener.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func localCaptureObjects(t *testing.T, server, capture string) (*unstructured.Unstructured, *unstructured.Unstructured) {
	t.Helper()
	srv := newCaptureServerObj(server, true)
	srv.SetUID("server-uid")
	nc := newCompletedNetworkCapture(t, capture, server, time.Minute, 86400)
	nc.SetUID("capture-uid")
	nc.SetResourceVersion("22")
	nc.SetOwnerReferences([]metav1.OwnerReference{*metav1.NewControllerRef(srv, srv.GroupVersionKind())})
	return srv, nc
}

// TestCaptureDelete_CallsSidecarToFreeVolumeBudget is the regression test for
// F-261: deleting a NetworkCapture through the API must also ask the sidecar
// to remove its backing file, not just delete the CR - otherwise the file
// keeps counting against the sidecar's volume budget (CAPTURE_VOLUME_BUDGET_BYTES,
// F-187) until the pod restarts, even though the dashboard shows the capture
// as gone.
func TestCaptureDelete_CallsSidecarToFreeVolumeBudget(t *testing.T) {
	srv, nc := localCaptureObjects(t, "del-sidecar", "cap-del")
	k := fakeCaptureClient(srv, nc)

	var gotMethod, gotPath, gotHost string
	tlsClient := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		gotMethod = req.Method
		gotPath = req.URL.Path
		gotHost = req.URL.Host
		return &http.Response{
			StatusCode: http.StatusNoContent,
			Body:       io.NopCloser(strings.NewReader("")),
			Header:     make(http.Header),
		}, nil
	})}

	reg := kube.NewRegistry(scope.DefaultCluster)
	reg.Set(scope.DefaultCluster, k)
	h := &captureHandler{reg: reg, auditor: newCaptureAuditor(t), cfg: captureTestCfg, tlsClient: tlsClient}
	r := captureTestRouter(t, reg, h.auditor)
	r.Delete("/servers/{name}:capture", h.captureDelete)

	rr := do(t, r, http.MethodDelete, "/servers/del-sidecar:capture?id=cap-del", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("delete status = %d, want 200; body=%s", rr.Code, rr.Body)
	}

	if gotMethod != http.MethodDelete {
		t.Errorf("sidecar call method = %q, want DELETE", gotMethod)
	}
	if gotPath != "/v1/targets/server-uid/captures/cap-del/uids/capture-uid/file" {
		t.Errorf("sidecar call path did not pin the server and capture: %q", gotPath)
	}
	if !strings.Contains(gotHost, "del-sidecar") {
		t.Errorf("sidecar call host = %q, want it to name the server del-sidecar", gotHost)
	}

	// The CR itself must be gone regardless of the sidecar call's outcome -
	// the sidecar cleanup is a courtesy alongside the CR delete, not a
	// precondition for it.
	got, err := k.GetNetworkCapture(t.Context(), scope.DefaultNamespace, "cap-del")
	if err != nil {
		t.Fatalf("get network capture after delete: %v", err)
	}
	if got != nil {
		t.Fatal("NetworkCapture CR still exists after delete")
	}
}

// TestCaptureDelete_SidecarUnreachableStillDeletesCR verifies that a sidecar
// that cannot be reached (pod already gone, network error) does not block
// deleting the CR - the cleanup call is best-effort, and a delete that
// always failed on a torn-down pod would make normal cleanup impossible.
func TestCaptureDelete_SidecarUnreachableStillDeletesCR(t *testing.T) {
	srv, nc := localCaptureObjects(t, "del-unreachable", "cap-del")
	k := fakeCaptureClient(srv, nc)

	tlsClient := &http.Client{Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
		return nil, errSimulatedSidecarUnreachable
	})}

	reg := kube.NewRegistry(scope.DefaultCluster)
	reg.Set(scope.DefaultCluster, k)
	h := &captureHandler{reg: reg, auditor: newCaptureAuditor(t), cfg: captureTestCfg, tlsClient: tlsClient}
	r := captureTestRouter(t, reg, h.auditor)
	r.Delete("/servers/{name}:capture", h.captureDelete)

	rr := do(t, r, http.MethodDelete, "/servers/del-unreachable:capture?id=cap-del", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("delete status = %d, want 200 even though the sidecar is unreachable; body=%s", rr.Code, rr.Body)
	}

	got, err := k.GetNetworkCapture(t.Context(), scope.DefaultNamespace, "cap-del")
	if err != nil {
		t.Fatalf("get network capture after delete: %v", err)
	}
	if got != nil {
		t.Fatal("NetworkCapture CR still exists after delete")
	}
}

// errSimulatedSidecarUnreachable is a sentinel error the transport stub
// above returns to simulate an unreachable sidecar (e.g. the pod is already
// gone by the time the API tries to clean up its capture file).
var errSimulatedSidecarUnreachable = errors.New("simulated: sidecar unreachable")

func TestLocalCaptureNeverFallsBackToNameOnlySidecar(t *testing.T) {
	for _, tc := range []string{"legacy", "wrong-owner", "missing-uid", "missing-completion"} {
		t.Run(tc, func(t *testing.T) {
			srv, nc := localCaptureObjects(t, "mc", "cap-1")
			switch tc {
			case "wrong-owner":
				srv.SetUID("replacement")
			case "missing-uid":
				nc.SetUID("")
			case "missing-completion":
				unstructured.RemoveNestedField(nc.Object, "status", "completionTime")
			}
			k := fakeCaptureClient(srv, nc)
			reg := kube.NewRegistry(scope.DefaultCluster)
			reg.Set(scope.DefaultCluster, k)
			calls := 0
			client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.URL.Path != "/v1/targets/server-uid/captures/cap-1/uids/capture-uid/file" || req.URL.RawQuery != "" {
					t.Fatalf("unsafe sidecar path %v", req.URL)
				}
				resp := captureFileResponse("internal-only")
				resp.StatusCode = 404
				return resp, nil
			})}
			h := &captureHandler{reg: reg, cfg: captureTestCfg, auditor: newCaptureAuditor(t), tlsClient: client}
			r := captureTestRouter(t, reg, h.auditor)
			r.Get("/servers/{name}:capture-file", h.captureDownload)
			r.Delete("/servers/{name}:capture", h.captureDelete)
			rr := do(t, r, http.MethodGet, "/servers/mc:capture-file?id=cap-1", nil)
			if rr.Code != 404 || strings.Contains(rr.Body.String(), "internal-only") {
				t.Fatalf("download = %d %s", rr.Code, rr.Body)
			}
			if tc == "missing-completion" {
				if calls != 0 {
					t.Fatal("served file without verifiable retention")
				}
				return
			}
			rr = do(t, r, http.MethodDelete, "/servers/mc:capture?id=cap-1", nil)
			if tc == "legacy" {
				if rr.Code != 200 || calls != 2 || !strings.Contains(rr.Body.String(), `"fileCleanupUnconfirmed":true`) {
					t.Fatalf("cleanup %d %s calls=%d", rr.Code, rr.Body, calls)
				}
			} else if rr.Code != 404 || calls != 0 {
				t.Fatalf("invalid identity reached cleanup %d, calls=%d", rr.Code, calls)
			}
		})
	}
}
