//go:build e2e

package e2e

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func checkedWorkloadRequest(t *testing.T, admin *APIClient, method, path string, body any, want int) []byte {
	t.Helper()
	resp, raw, err := admin.Do(method, path, body)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != want {
		t.Fatalf("%s %s: HTTP %d, want %d: %s", method, path, resp.StatusCode, want, raw)
	}
	return raw
}

func workloadPreviewToken(t *testing.T, admin *APIClient, path string, body map[string]any) string {
	t.Helper()
	raw := checkedWorkloadRequest(t, admin, http.MethodPost, path, body, http.StatusOK)
	var result struct {
		Preview string `json:"preview"`
	}
	if err := json.Unmarshal(raw, &result); err != nil || result.Preview == "" {
		t.Fatalf("missing preview from %s: %s (%v)", path, raw, err)
	}
	return result.Preview
}

// Independent e2e cases update the panel-wide policy revision in parallel.
// Retry only the API's explicit stale receipt, with an entirely new preview
// of the same proposed scope and subject. A repeated digest is a real error.
func confirmWorkloadChange(t *testing.T, admin *APIClient, previewPath, path string, body map[string]any, method string, want int) {
	t.Helper()
	var prior string
	for range 5 {
		token := workloadPreviewToken(t, admin, previewPath, body)
		if token == prior {
			t.Fatal("refreshed workload preview returned the same rejected digest")
		}
		prior = token
		target := path
		var request any
		if method == http.MethodDelete {
			target += "&preview=" + url.QueryEscape(token)
		} else {
			change := maps.Clone(body)
			change["preview"] = token
			request = change
		}
		resp, raw, err := admin.Do(method, target, request)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode == want {
			return
		}
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(raw), "refresh the impact preview") {
			t.Fatalf("%s %s: HTTP %d, want %d: %s", method, path, resp.StatusCode, want, raw)
		}
		t.Logf("refreshing stale workload preview for %s %s", method, path)
	}
	t.Fatalf("workload policy did not stabilize for %s %s", method, path)
}

func createE2EWorkloadRole(t *testing.T, admin *APIClient, name, cluster, namespace string, permissions []string, serverRoles ...string) {
	t.Helper()
	query := "?" + url.Values{"cluster": {cluster}, "namespace": {namespace}}.Encode()
	body := map[string]any{"name": name, "operation": "create", "permissions": permissions, "serverRoleIds": append([]string{}, serverRoles...)}
	confirmWorkloadChange(t, admin, "/scope-roles/preview"+query, "/scope-roles"+query, body, http.MethodPost, http.StatusCreated)
}

func assignE2EWorkloadRole(t *testing.T, admin *APIClient, userID, name, cluster, namespace string) {
	t.Helper()
	path := "/users/" + url.PathEscape(userID) + "/bindings"
	body := map[string]any{"roleName": name, "kind": "workload", "cluster": cluster, "namespace": namespace, "operation": "assign"}
	confirmWorkloadChange(t, admin, path+"/preview", path, body, http.MethodPost, http.StatusCreated)
}

func revokeE2EWorkloadRole(t *testing.T, admin *APIClient, userID, name, cluster, namespace string) {
	t.Helper()
	path := "/users/" + url.PathEscape(userID) + "/bindings"
	body := map[string]any{"roleName": name, "kind": "workload", "cluster": cluster, "namespace": namespace, "operation": "revoke"}
	query := url.Values{"cluster": {cluster}, "kind": {"workload"}}.Encode()
	target := path + "/" + url.PathEscape(name) + "/" + url.PathEscape(namespace) + "?" + query
	confirmWorkloadChange(t, admin, path+"/preview", target, body, http.MethodDelete, http.StatusNoContent)
}
