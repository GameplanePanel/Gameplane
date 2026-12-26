//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

// The first reconciliation switches from the installed template to an
// immutable snapshot. An access read spanning that change can fail closed.
// Wait on Kubernetes, then require the first panel read to succeed.
func waitForAccessTemplate(t *testing.T, ns, name, tmpl string, uid types.UID) {
	t.Helper()
	servers := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns)
	envInstance.Eventually(t, time.Minute, func() (bool, string) {
		obj, err := servers.Get(t.Context(), name, metav1.GetOptions{})
		if err != nil {
			t.Fatalf("get new server %s: %v", name, err)
		}
		ref, _, _ := unstructured.NestedString(obj.Object, "spec", "templateRef", "name")
		if obj.GetUID() != uid || obj.GetDeletionTimestamp() != nil || ref != tmpl {
			t.Fatalf("unexpected server or template for %s at UID %s", name, uid)
		}
		pin := obj.GetAnnotations()["gameplane.local/effective-template-revision"]
		effective, _, _ := unstructured.NestedString(obj.Object, "status", "templateRevision", "effective")
		return pin != "" && pin == effective, "waiting for the admitted template on " + name
	})
}

// Run against the deployed API using the browser session and a personal MCP
// token. Kubernetes confirms which server was restarted and which fields changed.
func alexServerAccessJourney(t *testing.T, admin, alex *APIClient, subject int64, ns, survival, tmpl string, survivalUID types.UID) {
	ctx := t.Context()
	servers := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns)
	suffix := strings.TrimPrefix(survival, "e2e-access-survival-")
	staging := "e2e-access-staging-" + suffix
	production := "e2e-access-production-" + suffix
	stagingUID := createGameServerViaAPI(t, admin, ns, staging, tmpl)
	productionUID := createGameServerViaAPI(t, admin, ns, production, tmpl)
	waitForAccessTemplate(t, ns, staging, tmpl, stagingUID)
	waitForAccessTemplate(t, ns, production, tmpl, productionUID)
	selected := *admin
	selected.serverUID = string(stagingUID)
	simple := func(action string) any { return map[string]any{"action": action} }
	field := func(action string) any {
		return map[string]any{"action": action, "selectors": []any{map[string]any{"field": "hostname"}}}
	}
	changeDirectMember(t, &selected, staging, ns, subject, "invite", nil, simple("server.view"), field("settings.networking.view"), field("settings.networking.edit"))
	q := "?namespace=" + ns
	call := func(method, path string, payload any) (int, string) {
		t.Helper()
		resp, body, err := alex.Do(method, path+q, payload)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode, string(body)
	}
	for _, path := range []string{"/servers", "/users/me/servers", "/fleet/servers"} {
		code, body := call(http.MethodGet, path, nil)
		if code != 200 || strings.Contains(body, production) || !strings.Contains(body, survival) || !strings.Contains(body, staging) {
			t.Fatalf("browser discovery %s: %d %s", path, code, body)
		}
	}
	checkScopedEvents(t, alex, ns, survival, staging, production)
	_, token := mcpTokenReadsCreate(t, alex, "alex-journey-"+suffix)
	for _, path := range []string{"/servers", "/users/me/servers"} {
		code, body := mcpTokenReadsCall(t, alex.BaseURL, token, http.MethodGet, path+q)
		if code != 200 || strings.Contains(string(body), production) || !strings.Contains(string(body), survival) || !strings.Contains(string(body), staging) {
			t.Fatalf("MCP discovery %s: %d %s", path, code, body)
		}
	}
	for _, path := range []string{"/servers/" + production, "/servers/" + production + "/events", "/servers/" + production + "/pods"} {
		code, body := mcpTokenReadsCall(t, alex.BaseURL, token, http.MethodGet, path+q)
		if code != http.StatusNotFound {
			t.Fatalf("MCP hidden detail %s: %d %s", path, code, body)
		}
		if code, body := call("GET", path, nil); code != http.StatusNotFound {
			t.Fatalf("browser hidden detail %s: %d %s", path, code, body)
		}
	}
	logPath := "/ws/servers/" + production + "/logs/pod" + q
	ws, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(alex.BaseURL, "http")+logPath, &websocket.DialOptions{HTTPClient: alex.HTTP, HTTPHeader: http.Header{"X-Gameplane-CSRF": {alex.CSRF}}})
	if ws != nil {
		_ = ws.CloseNow()
	}
	if resp != nil {
		_ = resp.Body.Close()
	}
	if err == nil || resp == nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("private log stream was discoverable: %v, %v", resp, err)
	}

	if code, body := call("POST", "/servers/"+staging+":restart", nil); code != 403 {
		t.Fatalf("staging power: %d %s", code, body)
	}
	requireAgentReady(t, ns, survival)
	pod, err := envInstance.K8s.CoreV1().Pods(ns).Get(ctx, survival+"-0", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	envInstance.Eventually(t, time.Minute, func() (bool, string) {
		code, body := call("POST", "/servers/"+survival+":restart", nil)
		if code == 409 {
			return false, "concurrent status update"
		}
		if code != 202 {
			t.Fatalf("restart: %d %s", code, body)
		}
		return true, ""
	})
	envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
		next, err := envInstance.K8s.CoreV1().Pods(ns).Get(ctx, pod.Name, metav1.GetOptions{})
		return err == nil && next.UID != pod.UID, "waiting for a new Survival pod UID"
	})
	hostname := "staging-" + suffix + ".example.test"
	settings := func(name string, fields map[string]any, want int) {
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			gs, err := servers.Get(ctx, name, metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			code, body := call("PUT", "/servers/"+name+"/settings/networking", map[string]any{"uid": gs.GetUID(), "resourceVersion": gs.GetResourceVersion(), "fields": fields})
			if code == 409 {
				return false, "concurrent status update"
			}
			if code != want {
				t.Fatalf("settings %s: %d %s", name, code, body)
			}
			return true, ""
		})
	}
	settings(staging, map[string]any{"hostname": hostname, "expose": "LoadBalancer"}, 403)
	settings(survival, map[string]any{"hostname": hostname}, 403)
	settings(staging, map[string]any{"hostname": hostname}, 200)
	gs, err := servers.Get(ctx, staging, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if gs.GetUID() != stagingUID {
		t.Fatal("Staging was replaced before verifying the edit")
	}
	got, _, _ := unstructured.NestedString(gs.Object, "spec", "networking", "hostname")
	if got != hostname {
		t.Fatalf("stored Staging hostname %q", got)
	}
	expose, _, _ := unstructured.NestedString(gs.Object, "spec", "networking", "expose")
	if expose == "LoadBalancer" {
		t.Fatal("mixed unauthorized edit changed exposure")
	}

	// Change the assignment through its preview. Backups must record the
	// selected immutable game UID and reject the same effect on Production.
	selected.serverUID = string(survivalUID)
	changeDirectMember(t, &selected, survival, ns, subject, "edit", nil, simple("server.view"), simple("backups.view"), simple("backups.create"))
	backups := envInstance.Dyn.Resource(backupGVR).Namespace(ns)
	for _, test := range []struct {
		server string
		code   int
	}{{survival, 201}, {production, 403}} {
		name := "e2e-backup-" + strings.TrimPrefix(test.server, "e2e-access-")
		code, body := call("POST", "/backups", map[string]any{"apiVersion": "gameplane.local/v1alpha1", "kind": "Backup", "metadata": map[string]any{"name": name, "namespace": ns}, "spec": map[string]any{"serverRef": map[string]string{"name": test.server}, "strategy": "volume-snapshot"}})
		if code != test.code {
			t.Fatalf("backup %s: %d %s", test.server, code, body)
		}
		bk, err := backups.Get(ctx, name, metav1.GetOptions{})
		if code == 403 {
			if !apierrors.IsNotFound(err) {
				t.Fatalf("denied Backup persisted: %v", err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		bkUID := trackCreatedResource(t, backups, ns, name, []byte(body))
		if bk.GetUID() != bkUID || bk.GetAnnotations()["gameplane.local/access-server-uid"] != string(survivalUID) {
			t.Fatal("Backup source UID did not match its game")
		}
		status, data := mcpTokenReadsCall(t, alex.BaseURL, token, "GET", "/backups/"+name+q)
		if status != 200 || !strings.Contains(string(data), fmt.Sprintf("%q", name)) {
			t.Fatalf("MCP backup projection: %d %s", status, data)
		}
	}
}

func checkScopedEvents(t *testing.T, alex *APIClient, ns, survival, staging, production string) {
	t.Helper()
	servers := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns)
	trigger := func(ctx context.Context) error {
		patch := fmt.Appendf(nil, `{"metadata":{"annotations":{"gameplane.local/e2e-stream":"%d"}}}`, time.Now().UnixNano())
		// Update the private server first on each tick so its frames would be
		// interleaved with the permitted ones on an unfiltered watch.
		for _, name := range []string{production, staging} {
			if _, err := servers.Patch(ctx, name, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
				return fmt.Errorf("trigger event on %s: %w", name, err)
			}
		}
		return nil
	}
	check := func(kind, name string) bool {
		if kind != "servers" || name != survival && name != staging {
			t.Fatalf("received unauthorized event for %s/%s", kind, name)
		}
		return name == staging
	}
	if _, found := streamEventKinds(t, alex, ns, check, 3*time.Second, trigger); !found {
		t.Fatal("no event for the assigned Staging server")
	}
}
