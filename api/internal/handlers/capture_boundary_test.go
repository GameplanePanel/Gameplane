package handlers

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/go-chi/chi/v5"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestRetentionUsesOwnedWorkloadAndPreservesOptIn(t *testing.T) {
	rt, u, k, gs := inlineTestPlacement(t, "servers:read", "servers:write")
	ctx := t.Context()
	const ns = scope.DefaultNamespace
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	MountResources(r, rt.Registry, rt.Store)
	save := func(capture map[string]any, want int) {
		t.Helper()
		desired := gs.DeepCopy()
		if err := unstructured.SetNestedMap(desired.Object, capture, "spec", "capture"); err != nil {
			t.Fatal(err)
		}
		rr := doWithUserContext(ctx, t, r, http.MethodPut, "/servers/arena", desired.Object, u)
		if rr.Code != want {
			t.Fatalf("save capture %#v: %d %s want %d", capture, rr.Code, rr.Body, want)
		}
		if want == 200 {
			var err error
			gs, err = k.GetServer(ctx, ns, "arena")
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	ttl := map[string]any{"retentionSeconds": int64(600)}
	save(ttl, 403)
	u.Perms["local"][ns] = map[string]struct{}{"captures:manage": {}}
	control := true
	sets := k.Typed.AppsV1().StatefulSets(ns)
	ss := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "arena", Namespace: ns, UID: "set", OwnerReferences: []metav1.OwnerReference{{APIVersion: "gameplane.local/v1alpha1", Kind: "GameServer", Name: "arena", UID: "replaced", Controller: &control}}}}
	if _, err := sets.Create(ctx, ss, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	pods := k.Typed.CoreV1().Pods(ns)
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "arena-0", Namespace: ns, UID: "pod", OwnerReferences: []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "StatefulSet", Name: "arena", UID: ss.UID, Controller: &control}}}}
	if _, err := pods.Create(ctx, pod, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	save(ttl, 403)
	ss.OwnerReferences[0].UID = gs.GetUID()
	if _, err := sets.Update(ctx, ss, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	save(ttl, 200)
	save(map[string]any{"enabled": true, "retentionSeconds": int64(900)}, 403)
	save(map[string]any{"retentionSeconds": int64(59)}, 403)
	save(map[string]any{"retentionSeconds": int64(604801)}, 403)
	save(map[string]any{"retentionSeconds": 600.5}, 403)
	save(map[string]any{}, 200)
	pod.Annotations = map[string]string{"gameplane.local/workload-security": "restricted"}
	if _, err := pods.Update(ctx, pod, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	save(ttl, 403)
	u.Perms["local"]["*"]["captures:manage"] = struct{}{}
	save(ttl, 200)
	live := gs.DeepCopy()
	_ = unstructured.SetNestedField(live.Object, true, "spec", "capture", "enabled")
	changed := live.DeepCopy()
	unstructured.RemoveNestedField(changed.Object, "spec", "capture", "enabled")
	if err := validateAndProtectGameServer(auth.WithUser(ctx, u), k, "local", ns, "arena", changed, live); err != nil {
		t.Fatal(err)
	}
	if enabled, _, _ := unstructured.NestedBool(changed.Object, "spec", "capture", "enabled"); !enabled {
		t.Fatal("omission disabled capture")
	}
	_ = unstructured.SetNestedField(changed.Object, false, "spec", "capture", "enabled")
	if err := validateAndProtectGameServer(auth.WithUser(ctx, u), k, "local", ns, "arena", changed, live); err == nil {
		t.Fatal("generic update disabled capture")
	}
}

func TestCaptureMutationsRejectAmbiguousInstructions(t *testing.T) {
	k := fakeCaptureClient(newCaptureServerObj("fresh", true), newCaptureServerObj("busy", true),
		newCaptureNetworkCapture("cap-busy", "busy", "Running"))
	store := newTestStore(t)
	router := mountCaptureTestRouter(k, captureTestCfg, audit.New(store))
	const start = `{"maxDurationSeconds":60,"maxSizeBytes":1024}`
	const stop = `{"captureId":"cap-busy"}`
	for _, op := range []struct {
		path, body, additional string
	}{
		{"fresh:capture-start", start, `"MaXDurationSeconds":1`},
		{"busy:capture-stop", stop, `"captureID":"other"`},
	} {
		bodies := []string{
			"null", op.body + " {}", op.body + strings.Repeat(" ", 1<<16),
			"{" + op.additional + "," + op.body[1:],
			`{"unknown":true,` + op.body[1:],
			`{"filter":null,` + op.body[1:],
		}
		for i, body := range bodies {
			rr := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/servers/"+op.path, strings.NewReader(body))
			router.ServeHTTP(rr, req)
			if rr.Code != http.StatusBadRequest {
				t.Fatalf("%s case %d accepted ambiguous body: %d %s", op.path, i, rr.Code, rr.Body)
			}
		}
		var count int
		if err := store.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM audit_events WHERE path=? AND reason='invalid_body' AND status=400", "/servers/"+op.path).Scan(&count); err != nil || count != len(bodies) {
			t.Fatalf("%s recorded %d of %d invalid bodies: %v", op.path, count, len(bodies), err)
		}
	}
	if rows, err := k.ListNetworkCaptures(t.Context(), scope.DefaultNamespace, "fresh"); err != nil || len(rows) != 0 {
		t.Fatalf("malformed request started a capture: %v %v", rows, err)
	}
	if _, set := getCaptureObj(t, k, "cap-busy").GetAnnotations()[kube.CaptureStopRequestedAnnotation]; set {
		t.Fatal("malformed request stopped the existing capture")
	}
}

func TestCaptureStartRejectsLocallyDisabledFeature(t *testing.T) {
	k := fakeCaptureClient(newCaptureServerObj("arena", true))
	cfg := captureTestCfg
	cfg.FeatureEnabled = false
	r := mountCaptureTestRouter(k, cfg, newCaptureAuditor(t))
	rr := do(t, r, http.MethodPost, "/servers/arena:capture-start", captureStartReq{MaxDurationSeconds: 60, MaxSizeBytes: 1024})
	if rr.Code != http.StatusNotImplemented {
		t.Fatalf("start ignored disabled feature: %d %s", rr.Code, rr.Body)
	}
	if rows, err := k.ListNetworkCaptures(t.Context(), scope.DefaultNamespace, "arena"); err != nil || len(rows) != 0 {
		t.Fatalf("disabled feature created captures: %v %v", rows, err)
	}
}

func TestCaptureStreamRevalidatesBeforeHeadersAndRejectsUpgrade(t *testing.T) {
	for _, code := range []int{101, 200, 206, 304} {
		ctx := auth.WithUser(t.Context(), &auth.User{ID: 5})
		ctx = access.WithBinding(ctx, access.Binding{Revalidate: func(context.Context, int64) bool { return code == 101 }})
		rr := httptest.NewRecorder()
		resp := &http.Response{StatusCode: code, Header: http.Header{"Etag": {"hidden"}}, Body: io.NopCloser(strings.NewReader("capture payload"))}
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
		status := streamCaptureResponse(rr, req, resp, "cap-123")
		if status < 400 || rr.Code < 400 || rr.Header().Get("Etag") != "" || strings.Contains(rr.Body.String(), "capture payload") {
			t.Fatalf("upstream %d leaked headers or content: %d %v %s", code, status, rr.Header(), rr.Body)
		}
	}
}

func TestCaptureEndpointsRejectReplacementAfterBinding(t *testing.T) {
	gs := newCaptureServerObj("arena", true)
	gs.SetUID("replacement-server")
	nc := newCompletedNetworkCapture(t, "cap-one", "arena", time.Minute, 3600)
	nc.SetUID("capture-uid")
	nc.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "gameplane.local/v1alpha1", Kind: "GameServer", Name: "arena", UID: "original-server"}})
	k := fakeCaptureClient(gs, nc)
	router := mountCaptureTestRouter(k, captureTestCfg, newCaptureAuditor(t))
	ctx := access.WithBinding(t.Context(), access.Binding{Server: access.Server{
		Target: access.Target{Cluster: "local", Namespace: scope.DefaultNamespace, Name: "arena", UID: "original-server"},
	}})
	for _, tc := range []struct{ method, path string }{
		{"GET", ":captures"}, {"GET", ":capture?id=cap-one"}, {"GET", ":capture-file?id=cap-one"}, {"DELETE", ":capture?id=cap-one"},
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, tc.method, "/servers/arena"+tc.path, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s %s accepted after replacement: %d", tc.method, tc.path, rec.Code)
		}
	}
	if _, err := k.Dynamic.Resource(kube.GVRNetworkCapture).Namespace(scope.DefaultNamespace).Get(ctx, nc.GetName(), metav1.GetOptions{}); err != nil {
		t.Fatalf("replaced target reached capture deletion: %v", err)
	}
}
