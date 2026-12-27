//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"
)

// TestAPI_RBAC_MCPTokenReads proves that a personal MCP token carries exactly
// the caller's own RBAC: reads follow the user's namespace grant, writes are
// refused by the token guard, an admin can list (without secrets) and revoke
// the user's tokens, and revocation, removing the grant, and an admin password
// reset each cut the token off. Budget: two logins (the
// e2e-admin fixture and the throwaway user).
func TestAPI_RBAC_MCPTokenReads(t *testing.T) {
	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	admin := envInstance.cleanupAPIClient(t, adminUsername, adminPassword)
	admin.retryMutationLimit = true

	suffix := time.Now().UnixNano()
	const grantedNS = "gameplane-games"
	otherNS := fmt.Sprintf("e2e-mcp-other-%d", suffix)
	readerRole := fmt.Sprintf("e2e-mcp-rd-%d", suffix)
	// The user's primary role is mirrored as a cluster-wide binding, so it
	// must carry no permissions; the namespace grant comes from readerRole.
	emptyRole := fmt.Sprintf("e2e-mcp-none-%d", suffix)

	resp, body, err := admin.Post("/roles", map[string]any{
		"name":        readerRole,
		"description": "MCP token read helper",
		"permissions": []string{"servers:read"},
	})
	if err != nil {
		t.Fatalf("create reader role: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create reader role: status=%d body=%s", resp.StatusCode, body)
	}
	t.Cleanup(func() {
		checkedWorkloadRequest(t, admin, http.MethodDelete, "/roles/"+readerRole, nil, http.StatusNoContent)
	})

	resp, body, err = admin.Post("/roles", map[string]any{
		"name":        emptyRole,
		"description": "MCP token no-permission primary role",
		"permissions": []string{},
	})
	if err != nil {
		t.Fatalf("create empty role: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create empty role: status=%d body=%s", resp.StatusCode, body)
	}
	t.Cleanup(func() {
		checkedWorkloadRequest(t, admin, http.MethodDelete, "/roles/"+emptyRole, nil, http.StatusNoContent)
	})

	userName, userPW, userID := envInstance.CreateUser(t, admin, emptyRole, "e2e-mcp-reads")
	t.Cleanup(func() {
		checkedWorkloadRequest(t, admin, http.MethodDelete, "/users/"+userID, nil, http.StatusNoContent)
	})

	assignE2EWorkloadRole(t, admin, userID, readerRole, "local", grantedNS)

	// Log in after the binding (binding changes keep existing sessions).
	user := envInstance.APIClient(t, userName, userPW)
	user.retryMutationLimit = true
	defer user.Close()

	// Create all tokens before exercising their responses to binding
	// removal, explicit token revocation, and password reset.
	readID, tokenRead := mcpTokenReadsCreate(t, user, fmt.Sprintf("e2e-mcp-read-%d", suffix))
	revokeID, tokenRevoke := mcpTokenReadsCreate(t, user, fmt.Sprintf("e2e-mcp-revoke-%d", suffix))
	resetID, tokenReset := mcpTokenReadsCreate(t, user, fmt.Sprintf("e2e-mcp-reset-%d", suffix))
	checkList := func(client *APIClient, owner string, revoked bool) {
		t.Helper()
		raw := credentialRequest(t, client, http.MethodGet, "/users/"+owner+"/mcp-tokens", nil, http.StatusOK)
		requireTokensHidden(t, raw, tokenRead, tokenRevoke, tokenReset)
		var listed struct {
			Items []struct {
				ID        int64
				RevokedAt *time.Time
				Token     json.RawMessage
				Digest    json.RawMessage
			}
		}
		want := map[int64]bool{readID: false, revokeID: revoked, resetID: false}
		if json.Unmarshal(raw, &listed) != nil || len(listed.Items) != 3 {
			t.Fatal("expected the three MCP token records")
		}
		for _, it := range listed.Items {
			if removed, ok := want[it.ID]; !ok || (it.RevokedAt != nil) != removed || it.Token != nil || it.Digest != nil {
				t.Fatalf("unexpected MCP token metadata or revocation state for ID %d", it.ID)
			}
			delete(want, it.ID)
		}
	}
	checkList(user, "me", false)

	// --- Reads and refusals with the granted token ---------------------------
	status, b := mcpTokenReadsCall(t, user.BaseURL, tokenRead, http.MethodGet, "/servers")
	if status != http.StatusOK {
		t.Errorf("GET /servers with token: status=%d want 200 body=%s", status, b)
	} else {
		var list struct {
			Items []struct {
				Metadata struct {
					Namespace string `json:"namespace"`
				} `json:"metadata"`
			} `json:"items"`
		}
		if err := json.Unmarshal(b, &list); err != nil {
			t.Errorf("GET /servers with token: decode: %v body=%s", err, b)
		}
		for _, item := range list.Items {
			if item.Metadata.Namespace != grantedNS {
				t.Errorf("GET /servers with token listed namespace %q outside grant %q", item.Metadata.Namespace, grantedNS)
			}
		}
	}

	status, b = mcpTokenReadsCall(t, user.BaseURL, tokenRead, http.MethodGet, "/pods?namespace="+grantedNS)
	if status != http.StatusOK {
		t.Errorf("GET /pods granted ns with token: status=%d want 200 body=%s", status, b)
	}

	status, b = mcpTokenReadsCall(t, user.BaseURL, tokenRead, http.MethodGet, "/pods?namespace="+otherNS)
	// An ungranted namespace is refused before the handler (400 namespace not permitted).
	if status != http.StatusBadRequest && status != http.StatusForbidden {
		t.Errorf("GET /pods ungranted ns with token: status=%d want a 400/403 refusal body=%s", status, b)
	}

	status, b = mcpTokenReadsCall(t, user.BaseURL, tokenRead, http.MethodGet, "/kube-events?namespace="+grantedNS)
	if status != http.StatusOK {
		t.Errorf("GET /kube-events granted ns with token: status=%d want 200 body=%s", status, b)
	}

	status, b = mcpTokenReadsCall(t, user.BaseURL, tokenRead, http.MethodPost, "/servers")
	if status != http.StatusForbidden {
		t.Errorf("POST /servers with token: status=%d want 403 body=%s", status, b)
	}

	// --- Revocation by the owner ---------------------------------------------
	credentialRequest(t, user, http.MethodDelete, fmt.Sprintf("/users/me/mcp-tokens/%d", revokeID), nil, http.StatusNoContent)
	checkList(user, "me", true)
	status, b = mcpTokenReadsCall(t, user.BaseURL, tokenRevoke, http.MethodGet, "/servers")
	if status != http.StatusUnauthorized {
		t.Errorf("GET /servers with revoked token: status=%d want 401 body=%s", status, b)
	}

	// --- Admin removes the namespace grant -----------------------------------
	revokeE2EWorkloadRole(t, admin, userID, readerRole, "local", grantedNS)
	status, b = mcpTokenReadsCall(t, user.BaseURL, tokenRead, http.MethodGet, "/pods?namespace="+grantedNS)
	// With no grant left on the cluster, the token gets the unknown-cluster
	// answer (FR-021: 400 cluster not permitted).
	if status != http.StatusBadRequest && status != http.StatusForbidden {
		t.Errorf("GET /pods after grant removed: status=%d want a 400/403 refusal body=%s", status, b)
	}

	// --- Admin lists the user's tokens and revokes one -----------------------
	checkList(admin, userID, true)
	credentialRequest(t, admin, http.MethodDelete, fmt.Sprintf("/users/%s/mcp-tokens/%d", userID, readID), nil, http.StatusNoContent)
	status, b = mcpTokenReadsCall(t, user.BaseURL, tokenRead, http.MethodGet, "/users/me")
	if status != http.StatusUnauthorized {
		t.Errorf("GET /users/me with admin-revoked token: status=%d want 401 body=%s", status, b)
	}

	// --- Admin password reset ends remaining tokens --------------------------
	const newPW = "e2e-mcp-reset-password-1234"
	credentialRequest(t, admin, http.MethodPost, "/users/"+userID+"/reset-password", map[string]string{
		"password": newPW,
	}, http.StatusNoContent)
	status, b = mcpTokenReadsCall(t, user.BaseURL, tokenReset, http.MethodGet, "/users/me")
	if status != http.StatusUnauthorized {
		t.Errorf("GET /users/me with token after password reset: status=%d want 401 body=%s", status, b)
	}
}

// mcpTokenReadsCreate creates a 30-day personal MCP token through the user's
// session and returns its id and the one-time token string.
func mcpTokenReadsCreate(t *testing.T, cli *APIClient, name string) (int64, string) {
	t.Helper()
	return issueTestToken(t, cli, "/users/me/mcp-tokens", map[string]any{
		"name":          name,
		"expiresInDays": 30,
	}, "gpmcp_")
}

// mcpTokenReadsCall sends a request authenticated only by the bearer token:
// no session cookie and no CSRF header.
func mcpTokenReadsCall(t *testing.T, baseURL, token, method, path string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, baseURL+path, nil)
	if err != nil {
		t.Fatalf("new request %s %s: %v", method, path, err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	cli := &http.Client{Timeout: 60 * time.Second}
	resp, err := cli.Do(req)
	if err != nil {
		t.Fatalf("do %s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s %s: %v", method, path, err)
	}
	return resp.StatusCode, b
}
