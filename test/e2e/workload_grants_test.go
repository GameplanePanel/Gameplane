//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"net/url"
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

func createE2EWorkloadRole(t *testing.T, admin *APIClient, name, cluster, namespace string, permissions []string, serverRoles ...string) {
	t.Helper()
	query := "?" + url.Values{"cluster": {cluster}, "namespace": {namespace}}.Encode()
	body := map[string]any{"name": name, "operation": "create", "permissions": permissions, "serverRoleIds": append([]string{}, serverRoles...)}
	body["preview"] = workloadPreviewToken(t, admin, "/scope-roles/preview"+query, body)
	checkedWorkloadRequest(t, admin, http.MethodPost, "/scope-roles"+query, body, http.StatusCreated)
}

func assignE2EWorkloadRole(t *testing.T, admin *APIClient, userID, name, cluster, namespace string) {
	t.Helper()
	path := "/users/" + url.PathEscape(userID) + "/bindings"
	body := map[string]any{"roleName": name, "kind": "workload", "cluster": cluster, "namespace": namespace, "operation": "assign"}
	body["preview"] = workloadPreviewToken(t, admin, path+"/preview", body)
	checkedWorkloadRequest(t, admin, http.MethodPost, path, body, http.StatusCreated)
}

func revokeE2EWorkloadRole(t *testing.T, admin *APIClient, userID, name, cluster, namespace string) {
	t.Helper()
	path := "/users/" + url.PathEscape(userID) + "/bindings"
	body := map[string]any{"roleName": name, "kind": "workload", "cluster": cluster, "namespace": namespace, "operation": "revoke"}
	token := workloadPreviewToken(t, admin, path+"/preview", body)
	query := url.Values{"cluster": {cluster}, "kind": {"workload"}, "preview": {token}}.Encode()
	checkedWorkloadRequest(t, admin, http.MethodDelete, path+"/"+url.PathEscape(name)+"/"+url.PathEscape(namespace)+"?"+query, nil, http.StatusNoContent)
}
