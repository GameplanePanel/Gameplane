//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/pki"
)

const featureAccessSystemNS = "gameplane-system"

func featureAccessName(prefix string) string {
	return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
}

// featureAccessApply applies a testdata manifest with {{KEY}} placeholders
// filled in, and deletes it again when the test ends.
func featureAccessApply(t *testing.T, file string, vars map[string]string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "features", "access", file))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	manifest := string(raw)
	for k, v := range vars {
		manifest = strings.ReplaceAll(manifest, "{{"+k+"}}", v)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 2*time.Minute)
		defer cancel()
		if out, err := envInstance.KubectlWithStdin(ctx, manifest, "delete", "--ignore-not-found", "--wait=false", "-f", "-"); err != nil {
			t.Errorf("delete %s: %v\n%s", file, err, out)
		}
	})
	if out, err := envInstance.KubectlWithStdin(t.Context(), manifest, "apply", "-f", "-"); err != nil {
		t.Fatalf("apply %s: %v\n%s", file, err, out)
	}
}

func featureAccessRollout(t *testing.T, ns, deployment string) {
	t.Helper()
	if out, err := envInstance.Kubectl(t.Context(), "-n", ns, "rollout", "status",
		"deployment/"+deployment, "--timeout=6m"); err != nil {
		t.Fatalf("rollout of %s: %v\n%s", deployment, err, out)
	}
}

// featureAccessImage is the loaded test image of a split component, named
// after the API's own image.
func featureAccessImage(t *testing.T, component string) string {
	t.Helper()
	dep, err := envInstance.K8s.AppsV1().Deployments(featureAccessSystemNS).Get(t.Context(), "gameplane-api", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get the API deployment: %v", err)
	}
	image := dep.Spec.Template.Spec.Containers[0].Image
	slash, colon := strings.LastIndex(image, "/"), strings.LastIndex(image, ":")
	if slash < 0 || colon < slash {
		t.Fatalf("unexpected API image %q", image)
	}
	return image[:slash+1] + component + image[colon:]
}

// featureAccessCertificate issues a certificate from the install's CA and puts
// it in a Secret of ns until the test ends.
func featureAccessCertificate(t *testing.T, ns, name string, request pki.Request) {
	t.Helper()
	material, err := envInstance.issueCertificate(t.Context(), featureAccessSystemNS, request)
	if err != nil {
		t.Fatal(err)
	}
	secrets := envInstance.K8s.CoreV1().Secrets(ns)
	if _, err := secrets.Create(t.Context(), &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name}, Data: map[string][]byte{
		pki.CertFile: material.Cert, pki.KeyFile: material.Key, pki.CAFile: material.CA,
	}}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create Secret %s: %v", name, err)
	}
	t.Cleanup(func() { _ = secrets.Delete(context.WithoutCancel(t.Context()), name, metav1.DeleteOptions{}) })
}

// featureAccessReply is a response whose body is already read and closed.
type featureAccessReply struct {
	StatusCode int
	Header     http.Header
	Cookies    []*http.Cookie
}

// featureAccessSend sends one raw request and returns its answer and body.
func featureAccessSend(t *testing.T, cli *http.Client, method, url, body string, header map[string]string) (featureAccessReply, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatalf("new request %s %s: %v", method, url, err)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := cli.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s %s: %v", method, url, err)
	}
	return featureAccessReply{StatusCode: resp.StatusCode, Header: resp.Header, Cookies: resp.Cookies()}, raw
}

type featureAccessEvent struct {
	ID     int64  `json:"id"`
	TS     string `json:"ts"`
	Actor  string `json:"actor"`
	Method string `json:"method"`
	Path   string `json:"path"`
	Target string `json:"target"`
	Status int    `json:"status"`
	IP     string `json:"ip"`
	Reason string `json:"reason"`
}

func featureAccessAudit(t *testing.T, c *APIClient, query string) []featureAccessEvent {
	t.Helper()
	raw := checkedWorkloadRequest(t, c, http.MethodGet, "/admin/audit"+query, nil, http.StatusOK)
	var events []featureAccessEvent
	if err := json.Unmarshal(raw, &events); err != nil {
		t.Fatalf("decode audit page: %v", err)
	}
	return events
}

// featureAccessWaitAudit waits for the newest event that match accepts.
func featureAccessWaitAudit(t *testing.T, c *APIClient, what string, match func(featureAccessEvent) bool) featureAccessEvent {
	t.Helper()
	var found featureAccessEvent
	envInstance.Eventually(t, time.Minute, func() (bool, string) {
		for _, e := range featureAccessAudit(t, c, "?limit=500") {
			if match(e) {
				found = e
				return true, ""
			}
		}
		return false, "no audit event yet: " + what
	})
	return found
}

// featureAccessDelete removes an API object at cleanup, whatever the test did.
func featureAccessDelete(t *testing.T, c *APIClient, path string) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 2*time.Minute)
		defer cancel()
		resp, _, err := c.DoContext(ctx, http.MethodDelete, path, nil)
		if err != nil {
			t.Errorf("cleanup DELETE %s: %v", path, err)
			return
		}
		_ = resp.Body.Close()
		if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotFound {
			t.Errorf("cleanup DELETE %s: HTTP %d", path, resp.StatusCode)
		}
	})
}
