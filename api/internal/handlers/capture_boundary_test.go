package handlers

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/gatewayprotocol"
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
	// An in-memory grant alone cannot authorize a retention change.
	u.Perms["local"][ns] = map[string]struct{}{"captures:manage": {}}
	sessions := auth.NewSessionStore(rt.Store)
	sessions.SetWorkloadPolicy(rt.Registry, rbac.WorkloadPermissionAllowed)
	refresh := func() {
		t.Helper()
		perms, err := sessions.LoadPerms(ctx, u.ID)
		if err != nil {
			t.Fatal(err)
		}
		u.Perms = perms
	}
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
	save(ttl, 403)
	seedRole(t, rt.Store, "capture-retention", "captures:manage")
	if _, err := rt.Store.DB.ExecContext(ctx, `INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace,binding_kind,registration_uid,namespace_uid)
		VALUES(?,'capture-retention','local',?,'workload','local-generation',?)`, u.ID, ns, "uid-"+ns); err != nil {
		t.Fatal(err)
	}
	refresh()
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
	save(ttl, 403)
	if _, err := rt.Store.DB.ExecContext(ctx, "INSERT INTO role_permissions(role_name,permission) VALUES(?,?)", u.Role, "captures:manage"); err != nil {
		t.Fatal(err)
	}
	refresh()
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

func TestCaptureRetentionRequiresCurrentServerBinding(t *testing.T) {
	rt, actor, k, gs := inlineTestPlacement(t, "servers:read", "servers:write", "captures:manage")
	desired := gs.DeepCopy()
	if err := unstructured.SetNestedField(desired.Object, int64(1800), "spec", "capture", "retentionSeconds"); err != nil {
		t.Fatal(err)
	}
	check := func(ctx context.Context, k *kube.Client, live *unstructured.Unstructured, want bool) {
		t.Helper()
		err := protectCaptureSettings(ctx, k, "local", scope.DefaultNamespace, desired.DeepCopy(), live)
		if (err == nil) != want {
			t.Fatalf("retention granted=%t want=%t err=%v", err == nil, want, err)
		}
	}
	ctx := auth.WithUser(t.Context(), actor)
	check(ctx, k, gs, false)
	check(access.WithRuntime(ctx, rt), k, gs, false)
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	called := false
	r.Put("/servers/{name}", func(_ http.ResponseWriter, req *http.Request) {
		called = true
		ctx := req.Context()
		check(ctx, k, gs, true)
		check(ctx, fakeCaptureClient(gs), gs, false)
		replaced := gs.DeepCopy()
		replaced.SetUID("other-server")
		check(ctx, k, replaced, false)
		stale := gs.DeepCopy()
		stale.SetResourceVersion("older")
		check(ctx, k, stale, false)
		if _, err := rt.Store.DB.ExecContext(ctx, "DELETE FROM role_permissions WHERE role_name=? AND permission='captures:manage'", actor.Role); err != nil {
			t.Fatal(err)
		}
		check(ctx, k, gs, false)
	})
	rr := doWithUser(t, r, http.MethodPut, "/servers/arena", nil, actor)
	if !called || rr.Code != http.StatusOK {
		t.Fatalf("server admission: %d %s", rr.Code, rr.Body)
	}
}

func TestCaptureMutationsRejectAmbiguousInstructions(t *testing.T) {
	k := fakeCaptureClient(newCaptureServerObj("fresh", true), newCaptureServerObj("busy", true),
		newCaptureNetworkCapture("cap-busy", "busy", "Running"))
	store := newTestStore(t)
	router := mountCaptureTestRouter(t, k, captureTestCfg, audit.New(store))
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
	r := mountCaptureTestRouter(t, k, cfg, newCaptureAuditor(t))
	rr := do(t, r, http.MethodPost, "/servers/arena:capture-start", captureStartReq{MaxDurationSeconds: 60, MaxSizeBytes: 1024})
	if rr.Code != http.StatusNotImplemented {
		t.Fatalf("start ignored disabled feature: %d %s", rr.Code, rr.Body)
	}
	if rows, err := k.ListNetworkCaptures(t.Context(), scope.DefaultNamespace, "arena"); err != nil || len(rows) != 0 {
		t.Fatalf("disabled feature created captures: %v %v", rows, err)
	}
}

func admittedCaptureRequest(t *testing.T, path string) (*http.Request, gatewayprotocol.CaptureTarget, *access.Runtime) {
	t.Helper()
	rt, actor, _, _ := capturePolicyFixture(t, "captures:manage", false)
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil, audit.New(rt.Store)))
	var admitted *http.Request
	r.Get("/servers/{name}"+path, func(_ http.ResponseWriter, req *http.Request) {
		admitted = req.Clone(context.WithoutCancel(req.Context()))
	})
	rr := doWithUser(t, r, http.MethodGet, "/servers/arena"+path+"?id=cap-visible", nil, actor)
	if rr.Code != http.StatusOK || admitted == nil {
		t.Fatalf("capture admission: %d %s", rr.Code, rr.Body)
	}
	target := gatewayprotocol.CaptureTarget{Target: gatewayprotocol.Target{Cluster: scope.DefaultCluster, Namespace: scope.DefaultNamespace, Name: "arena", UID: "server-uid"}, Capture: "cap-visible", CaptureUID: "capture-uid"}
	return admitted, target, rt
}

func TestCaptureStreamRevalidatesBeforeHeadersAndRejectsUpgrade(t *testing.T) {
	for _, code := range []int{101, 200, 206, 304} {
		req, target, rt := admittedCaptureRequest(t, ":capture-file")
		want := http.StatusBadGateway
		if code != 101 {
			want = http.StatusForbidden
			if _, err := rt.Store.DB.ExecContext(t.Context(), "UPDATE users SET suspended=1 WHERE id=?", auth.UserFromContext(req.Context()).ID); err != nil {
				t.Fatal(err)
			}
		}
		rr := httptest.NewRecorder()
		resp := &http.Response{StatusCode: code, Header: http.Header{"Etag": {"hidden"}}, Body: io.NopCloser(strings.NewReader("capture payload"))}
		status := streamCaptureResponse(rr, req, resp, target)
		if status != want || rr.Code != want || rr.Header().Get("Etag") != "" || strings.Contains(rr.Body.String(), "capture payload") {
			t.Fatalf("upstream %d leaked headers or content: %d %v %s", code, status, rr.Header(), rr.Body)
		}
	}
}

func TestCaptureEndpointsRejectReplacementAfterBinding(t *testing.T) {
	for _, tc := range []struct{ method, path string }{
		{"GET", ":captures"}, {"GET", ":capture?id=cap-one"}, {"GET", ":capture-file?id=cap-one"}, {"DELETE", ":capture?id=cap-one"},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			gs, nc := localCaptureObjects(t, "arena", "cap-one")
			k := fakeCaptureClient(gs, nc)
			reg := clusterTestRegistry(k)
			auditor := newCaptureAuditor(t)
			r := captureTestRouter(t, reg, auditor)
			replaced := false
			r.Use(func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					replacement := gs.DeepCopy()
					replacement.SetUID("replacement-server")
					if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(scope.DefaultNamespace).Update(req.Context(), replacement, metav1.UpdateOptions{}); err != nil {
						t.Fatal(err)
					}
					replaced = true
					next.ServeHTTP(w, req)
				})
			})
			MountCapture(r, reg, auditor, captureTestCfg, "", "", "")
			rr := do(t, r, tc.method, "/servers/arena"+tc.path, nil)
			if !replaced || rr.Code != http.StatusNotFound {
				t.Fatalf("replacement=%v status=%d %s", replaced, rr.Code, rr.Body)
			}
			if kept, err := k.GetNetworkCapture(t.Context(), scope.DefaultNamespace, nc.GetName()); err != nil || kept == nil || kept.UID != nc.GetUID() {
				t.Fatalf("did not preserve the capture after replacement: %v %v", kept, err)
			}
		})
	}
}

func TestCaptureDownloadCannotReuseAnotherAdmission(t *testing.T) {
	for _, change := range []string{"metadata", "path", "method", "query", "cluster", "namespace", "name", "server-uid", "capture", "capture-uid", "client"} {
		t.Run(change, func(t *testing.T) {
			path := ":capture-file"
			if change == "metadata" {
				path = ":capture"
			}
			req, target, rt := admittedCaptureRequest(t, path)
			switch change {
			case "path":
				req.URL.Path = "/servers/other:capture-file"
			case "method":
				req.Method = http.MethodDelete
			case "query":
				req.URL.RawQuery += "&id=other"
			case "cluster":
				target.Cluster = "remote"
			case "namespace":
				target.Namespace = "other"
			case "name":
				target.Name = "other"
			case "server-uid":
				target.UID = "replacement"
			case "capture":
				target.Capture = "other"
			case "capture-uid":
				target.CaptureUID = "replacement"
			case "client":
				rt.Registry.Set(scope.DefaultCluster, fakeCaptureClient())
			}
			h := captureHandler{tlsClient: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				t.Fatal("opened a sidecar connection with mismatched dispatch")
				return nil, nil
			})}}
			host, ok := newValidatedHost("arena", scope.DefaultNamespace)
			if !ok {
				t.Fatal("invalid host fixture")
			}
			rr := httptest.NewRecorder()
			if status := h.proxyFileDownload(rr, req, host, target); status != http.StatusForbidden || rr.Code != status {
				t.Fatalf("proxy status=%d response=%d", status, rr.Code)
			}
			resp := captureFileResponse("private payload")
			defer resp.Body.Close()
			rr = httptest.NewRecorder()
			if status := streamCaptureResponse(rr, req, resp, target); status != http.StatusForbidden || rr.Code != status || strings.Contains(rr.Body.String(), "private payload") {
				t.Fatalf("stream status=%d response=%d %s", status, rr.Code, rr.Body)
			}
		})
	}
}
