//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// publicShareGet resolves a share token anonymously and returns the status
// and body.
func publicShareGet(ctx context.Context, t *testing.T, apiBase, token string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiBase+"/shares/"+token, nil)
	if err != nil {
		t.Fatalf("build anonymous share request (URL withheld): %T", err)
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second, CheckRedirect: oidcNoRedirect}).Do(req)
	if err != nil {
		t.Fatalf("GET /shares/<token> (URL withheld): %T", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("share response must disable caching")
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil || bytes.Contains(body, []byte(token)) {
		t.Fatal("unreadable share response or exposed bearer token")
	}
	return resp.StatusCode, body
}

// TestAPI_AccountRemoval_RevokesSharesAndAllowsSSOReprovision checks what
// deleting a user account removes: a share link the user created stops
// resolving, and the same IdP subject can sign in again afterwards, as a
// fresh user.
//
// Budget: one e2e-admin login (APIClient) and two OIDC callbacks
// (auth.OIDCCallbackLimiter, burst 10/min). The SSO user is put in the
// Helm-seeded admin group so it can create a share link; e2e-admin remains
// a user manager, so the delete passes the lockout guard. Writes no auth
// config and no roleMappings.
func TestAPI_AccountRemoval_RevokesSharesAndAllowsSSOReprovision(t *testing.T) {
	t.Parallel()

	const ns = "gameplane-games"
	ctx := t.Context()
	suffix := strconv.FormatInt(time.Now().UnixNano(), 10)
	sub := "e2e-account-removal-" + suffix
	email := sub + "@e2e.example"

	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	admin := envInstance.cleanupAPIClient(t, adminUsername, adminPassword)
	admin.retryMutationLimit = true

	apiBase, idpBase := oidcHelmPorts(t)

	// --- An SSO user who owns a GameServer and shares it ------------------
	sso, first := oidcHelmSession(t, apiBase, idpBase, sub, email, []string{oidcHelmAdminGroup})
	firstID := first.ID
	sso.retryMutationLimit = true
	t.Cleanup(func() {
		r, _, _ := admin.Delete("/users/" + strconv.FormatInt(firstID, 10))
		if r != nil {
			_ = r.Body.Close()
		}
	})
	if first.Role != "admin" {
		t.Fatalf("initial role = %q, want admin", first.Role)
	}

	tmplName := "e2e-acct-rm-tmpl-" + suffix
	templates := envInstance.Dyn.Resource(gameTemplateGVR)
	tmpl, err := templates.Create(ctx, newBusyboxTemplate(tmplName), metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("create template %s: %v", tmplName, err)
	}
	cleanupCreatedCR(ctx, t, templates, tmplName, tmpl.GetUID())

	gsName := "e2e-acct-rm-gs-" + suffix
	gs := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameServer",
		"metadata": map[string]any{
			"name":      gsName,
			"namespace": ns,
			"annotations": map[string]any{
				"gameplane.local/owner-id": strconv.FormatInt(firstID, 10),
				"gameplane.local/owner":    email,
			},
		},
		"spec": map[string]any{"templateRef": map[string]any{"name": tmplName}},
	}}
	servers := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns)
	createdServer, err := servers.Create(ctx, gs, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("create gameserver %s/%s: %v", ns, gsName, err)
	}
	uid := createdServer.GetUID()
	cleanupCreatedCR(ctx, t, servers, gsName, uid)
	// A share must see one verified object version. Finish the controller's
	// initial pin and status updates before issuing or exercising the token.
	waitForAccessTemplate(t, ns, gsName, tmplName, uid)

	resp, body, err := sso.Post("/servers/"+gsName+":shares", map[string]any{"canStart": false, "neverExpires": true})
	if err != nil {
		t.Fatalf("POST /servers/%s:shares: %v", gsName, err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /servers/%s:shares: status=%d (body withheld)", gsName, resp.StatusCode)
	}
	var created struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(body, &created); err != nil || created.Token == "" {
		t.Fatal("missing or malformed share token")
	}
	status, view := publicShareGet(ctx, t, apiBase, created.Token)
	if status != http.StatusOK {
		t.Fatalf("GET /shares/<token> before account removal: status=%d, want 200", status)
	}
	var shared struct {
		ServerName string `json:"serverName"`
		CanStart   *bool  `json:"canStart"`
	}
	if json.Unmarshal(view, &shared) != nil || shared.ServerName != gsName || shared.CanStart == nil || *shared.CanStart {
		t.Fatal("expected a read-only share for the original server")
	}

	// --- Remove the account ------------------------------------------------
	resp, body, err = admin.Delete("/users/" + strconv.FormatInt(firstID, 10))
	if err != nil {
		t.Fatalf("DELETE /users/%d: %v", firstID, err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE /users/%d: status=%d body=%s", firstID, resp.StatusCode, string(body))
	}

	// The share link stops resolving, with the uniform not-found body.
	requireRevoked := func(stage string) {
		t.Helper()
		status, b := publicShareGet(ctx, t, apiBase, created.Token)
		if status != http.StatusNotFound || !bytes.Equal(b, []byte(`{"error":"not found"}`+"\n")) {
			t.Errorf("GET /shares/<token> after %s: status=%d, want the uniform 404", stage, status)
		}
		live, err := servers.Get(ctx, gsName, metav1.GetOptions{})
		if err != nil || live.GetUID() != uid || live.GetDeletionTimestamp() != nil {
			t.Fatalf("original server missing or replaced after %s: %v", stage, err)
		}
	}
	requireRevoked("account removal")

	// --- The same IdP subject signs in again, as a fresh user --------------
	_, second := oidcHelmSession(t, apiBase, idpBase, sub, email, []string{"some-unmapped-group"})
	secondID := second.ID
	t.Cleanup(func() {
		r, _, _ := admin.Delete("/users/" + strconv.FormatInt(secondID, 10))
		if r != nil {
			_ = r.Body.Close()
		}
	})
	if secondID == firstID {
		t.Fatalf("sign-in after account removal returned the removed user id %d", firstID)
	}
	if second.Role != "viewer" {
		t.Fatalf("reprovisioned role = %q, want viewer", second.Role)
	}
	requireRevoked("SSO reprovisioning")
}
