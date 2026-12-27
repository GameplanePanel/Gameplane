//go:build e2e

package e2e

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// uploadBudgetBundle builds a tar.gz module bundle for module name, plus the
// given extra members.
func uploadBudgetBundle(t *testing.T, name string, extra map[string][]byte) []byte {
	t.Helper()
	files := map[string][]byte{
		name + "/module.yaml": []byte("apiVersion: gameplane.local/module/v1\nname: " + name +
			"\ndisplayName: E2E upload budget\nversion: 1.0.0\ngame: busybox\n"),
		name + "/template.yaml": []byte("apiVersion: gameplane.local/v1alpha1\nkind: GameTemplate\nspec:\n" +
			"  displayName: E2E upload budget\n  game: busybox\n  version: 1.0.0\n  image: busybox:1.36\n"),
	}
	for k, v := range extra {
		files[k] = v
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for fname, content := range files {
		if err := tw.WriteHeader(&tar.Header{
			Name: fname, Mode: 0o644, Size: int64(len(content)), Typeflag: tar.TypeReg,
		}); err != nil {
			t.Fatalf("tar header: %v", err)
		}
		if _, err := tw.Write(content); err != nil {
			t.Fatalf("tar write: %v", err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

// postUploadBudgetBundle uses the session's mutation policy for raw uploads.
func postUploadBudgetBundle(t *testing.T, cli *APIClient, path string, body []byte) (int, string) {
	t.Helper()
	resp, rb, err := cli.DoContext(t.Context(), http.MethodPost, path, gzipBody(body))
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode, string(rb)
}

type mutationRetryTransport func(*http.Request) (*http.Response, error)

func (send mutationRetryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return send(req)
}

func TestAPIClient_MutationRetry(t *testing.T) {
	t.Parallel()
	const path = "/modules/sources/fixture/upload?dryRun=true"
	archive := uploadBudgetBundle(t, "fixture", nil)
	for _, tc := range []struct {
		name        string
		optIn, read bool
		retryAfter  string
		statuses    []int
	}{
		{"created", true, false, "30", []int{429, 201}},
		{"consecutive limits", true, false, "30", []int{429, 429, 201}},
		{"denied", true, false, "30", []int{429, 403}},
		{"conflict", true, false, "30", []int{429, 409}},
		{"unavailable", true, false, "30", []int{429, 503}},
		{"default client", false, false, "30", []int{429}},
		{"read", true, true, "30", []int{429}},
		{"missing delay", true, false, "", []int{429}},
		{"invalid delay", true, false, "later", []int{429}},
		{"zero delay", true, false, "0", []int{429}},
		{"excessive delay", true, false, "91", []int{429}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				calls := 0
				send := mutationRetryTransport(func(req *http.Request) (*http.Response, error) {
					if req.Body != nil {
						defer req.Body.Close()
					}
					if calls >= len(tc.statuses) || req.URL.RequestURI() != path || req.Header.Get("X-Gameplane-Server-UID") != "target" {
						t.Fatalf("unexpected attempt %d: %s %s", calls+1, req.Method, req.URL)
					}
					if tc.read {
						if req.Method != http.MethodGet || req.Body != nil || req.Header.Get("X-Gameplane-CSRF") != "" {
							t.Fatal("read sent as a mutation")
						}
					} else {
						if req.Method != http.MethodPost || req.Body == nil || req.Header.Get("Content-Type") != "application/gzip" ||
							req.Header.Get("X-Gameplane-CSRF") != "fixture-csrf" {
							t.Fatalf("attempt %d lost the upload method, body or headers", calls+1)
						}
						got, err := io.ReadAll(req.Body)
						if err != nil || !bytes.Equal(got, archive) || req.ContentLength != int64(len(archive)) {
							t.Fatalf("attempt %d changed the binary body: %d bytes, %v", calls+1, len(got), err)
						}
						if deadline, ok := req.Context().Deadline(); tc.optIn && (!ok || !deadline.Equal(start.Add(90*time.Second))) {
							t.Fatal("mutation did not retain its original retry deadline")
						}
					}
					status := tc.statuses[calls]
					calls++
					headers := make(http.Header)
					if tc.retryAfter != "" {
						headers.Set("Retry-After", tc.retryAfter)
					}
					return &http.Response{StatusCode: status, Header: headers, Body: io.NopCloser(strings.NewReader(http.StatusText(status)))}, nil
				})
				cli := &APIClient{BaseURL: "https://fixture.invalid", HTTP: &http.Client{Transport: send},
					CSRF: "fixture-csrf", serverUID: "target", retryMutationLimit: tc.optIn}
				var status int
				var body string
				if tc.read {
					resp, data, err := cli.DoContext(t.Context(), http.MethodGet, path, nil)
					if err != nil {
						t.Fatal(err)
					}
					defer resp.Body.Close()
					status, body = resp.StatusCode, string(data)
				} else {
					status, body = postUploadBudgetBundle(t, cli, path, archive)
				}
				want := tc.statuses[len(tc.statuses)-1]
				wait := time.Duration(len(tc.statuses)-1) * 30 * time.Second
				if status != want || body != http.StatusText(want) || calls != len(tc.statuses) || time.Since(start) != wait {
					t.Fatalf("got %d %q after %d calls in %s, want %v in %s", status, body, calls, time.Since(start), tc.statuses, wait)
				}
			})
		})
	}
	t.Run("invalid preferences", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			calls := 0
			send := mutationRetryTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.Body == nil {
					t.Fatalf("attempt %d: missing preferences body", calls)
				}
				data, err := io.ReadAll(req.Body)
				if closeErr := req.Body.Close(); closeErr != nil {
					t.Fatal(closeErr)
				}
				if err != nil {
					t.Fatal(err)
				}
				if req.Method != http.MethodPut || req.URL.RequestURI() != "/users/me/preferences" {
					t.Fatalf("attempt %d: got %s %s", calls, req.Method, req.URL.RequestURI())
				}
				if req.Header.Get("X-Gameplane-CSRF") != "fixture-csrf" || string(data) != `{"presetId":"pink","themeType":"preset"}` {
					t.Fatalf("attempt %d: missing CSRF or incorrect preferences body %q", calls, data)
				}
				if calls == 1 {
					return &http.Response{
						StatusCode: http.StatusTooManyRequests,
						Header:     http.Header{"Retry-After": {"30"}},
						Body:       http.NoBody,
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusBadRequest,
					Body:       io.NopCloser(strings.NewReader("missing appearanceMode")),
				}, nil
			})
			cli := &APIClient{
				BaseURL:            "https://fixture.invalid",
				HTTP:               &http.Client{Transport: send},
				CSRF:               "fixture-csrf",
				retryMutationLimit: true,
			}
			status, body := putThemePrefs(t, cli, map[string]any{"themeType": "preset", "presetId": "pink"})
			requireRuleError(t, status, body, "appearanceMode")
			if elapsed := time.Since(start); calls != 2 || elapsed != 30*time.Second {
				t.Fatalf("got %d attempts in %v, want 2 in 30s", calls, elapsed)
			}
		})
	})
	t.Run("problem response", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const problem = "application/problem+json"
			calls := 0
			send := mutationRetryTransport(func(req *http.Request) (*http.Response, error) {
				if req.Body == nil {
					t.Fatal("missing JSON request body")
				}
				defer req.Body.Close()
				calls++
				raw, err := io.ReadAll(req.Body)
				if calls > 2 || err != nil || string(raw) != `{"enabled":false}` || req.Method != http.MethodPut ||
					req.Header.Get("X-Gameplane-CSRF") != "fixture-csrf" || req.Header.Get("Accept") != problem ||
					req.Header.Get("Content-Type") != "application/json" {
					t.Fatalf("attempt %d lost the negotiated JSON request", calls)
				}
				if calls == 1 {
					return &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{"Retry-After": {"1"}}, Body: http.NoBody}, nil
				}
				return &http.Response{StatusCode: http.StatusForbidden, Header: http.Header{"Content-Type": {problem}},
					Body: io.NopCloser(strings.NewReader(`{"messageId":"server.forbidden"}`))}, nil
			})
			cli := &APIClient{BaseURL: "https://fixture.invalid", HTTP: &http.Client{Transport: send},
				CSRF: "fixture-csrf", retryMutationLimit: true}
			status, id, _ := ssoRulesProblem(t, cli, http.MethodPut, "/admin/config/auth", map[string]bool{"enabled": false})
			if status != http.StatusForbidden || id != "server.forbidden" || calls != 2 || cli.accept != "" {
				t.Fatalf("problem response or client changed: %d %q, %d attempts, Accept %q", status, id, calls, cli.accept)
			}
		})
	})
}

// TestAPI_ModuleUpload_ExtractionStaysWithinBudget checks, through the real
// API, that a valid module bundle upload is stored, and that a bundle whose
// archive expands past the total extraction budget is refused with 400 and
// nothing is stored.
func TestAPI_ModuleUpload_ExtractionStaysWithinBudget(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	suffix := strconv.FormatInt(time.Now().UnixNano()%1_000_000_000, 10)
	srcName := "e2e-upload-budget-" + suffix
	okModule := "e2e-upload-ok-" + suffix
	bigModule := "e2e-upload-big-" + suffix

	srcGVR := schema.GroupVersionResource{Group: "gameplane.local", Version: "v1alpha1", Resource: "modulesources"}
	src := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "ModuleSource",
		"metadata":   map[string]any{"name": srcName},
		"spec":       map[string]any{"type": "upload"},
	}}
	if _, err := envInstance.Dyn.Resource(srcGVR).Create(ctx, src, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create upload ModuleSource: %v", err)
	}
	t.Cleanup(func() {
		for _, m := range []string{okModule, bigModule} {
			_ = envInstance.K8s.CoreV1().ConfigMaps(credentialsNS).Delete(context.Background(), "module-upload-"+m, metav1.DeleteOptions{})
		}
		_ = envInstance.Dyn.Resource(srcGVR).Delete(context.Background(), srcName, metav1.DeleteOptions{})
	})

	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	cli := envInstance.APIClient(t, adminUsername, adminPassword)
	cli.retryMutationLimit = true
	defer cli.Close()

	uploadPath := "/modules/sources/" + srcName + "/upload"

	// A valid bundle is stored as a labeled ConfigMap.
	status, body := postUploadBudgetBundle(t, cli, uploadPath, uploadBudgetBundle(t, okModule, nil))
	if status != http.StatusCreated {
		t.Fatalf("valid upload: got %d body=%q, want 201", status, body)
	}
	cm, err := envInstance.K8s.CoreV1().ConfigMaps(credentialsNS).Get(ctx, "module-upload-"+okModule, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get stored bundle: %v", err)
	}
	if cm.Labels["gameplane.local/module-upload"] != "true" ||
		!strings.Contains(string(cm.BinaryData["template.yaml"]), "busybox:1.36") {
		t.Fatalf("stored bundle labels=%v keys=%d", cm.Labels, len(cm.BinaryData))
	}

	// A bundle whose members each fit the per-member cap but together
	// expand past the total budget is refused and not stored.
	pad := bytes.Repeat([]byte{0}, 800<<10)
	extra := map[string][]byte{}
	for i := range 6 {
		extra[fmt.Sprintf("%s/extra/%02d.bin", bigModule, i)] = pad
	}
	big := uploadBudgetBundle(t, bigModule, extra)
	if len(big) > 900<<10 {
		t.Fatalf("over-budget fixture compressed to %d bytes; it must fit the request cap", len(big))
	}
	status, body = postUploadBudgetBundle(t, cli, uploadPath, big)
	if status != http.StatusBadRequest {
		t.Fatalf("over-budget upload: got %d body=%q, want 400", status, body)
	}
	if _, err := envInstance.K8s.CoreV1().ConfigMaps(credentialsNS).Get(ctx, "module-upload-"+bigModule, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("over-budget upload was stored (get err = %v)", err)
	}

	// Removing the stored bundle through the API cleans it up.
	delResp, delBody, err := cli.Delete(uploadPath + "/" + okModule)
	if err != nil {
		t.Fatalf("DELETE upload: %v", err)
	}
	defer delResp.Body.Close()
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE upload: got %d body=%q, want 204", delResp.StatusCode, string(delBody))
	}
}
