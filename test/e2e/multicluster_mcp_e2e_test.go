//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"testing"
	"time"
)

// TestMultiCluster_TokenRemoteGrant checks the per-cluster tokens of a
// registered REMOTE cluster: the personal MCP token (below) and, in the
// sftp-remote-endpoint subtest, the remote cluster's SFTP endpoint and SFTP
// service tokens (remoteSFTPEndpointChecks, multicluster_sftp_e2e_test.go).
// Both share one admin login, because this bucket is at its login ceiling.
//
// The MCP part proves that a personal MCP token
// follows its owner's per-cluster grants on a registered REMOTE cluster, not
// just the home cluster. The owner has no local grant at all, and only a
// namespace-scoped servers:read grant on the remote cluster. With that token:
// a namespaced read on the remote cluster succeeds, the same read against the
// home cluster or against an unknown cluster id is refused with an identical
// status and body, and a cluster-wide read on the remote cluster (no
// namespace) is refused. Requires the dual-cluster setup described in the
// package doc of multicluster_e2e_test.go (see ensureClusterB).
//
// Budget: one e2e-admin login (the admin fixture) and one throwaway user login.
//
// Not parallel, on purpose (login budget): the multicluster bucket is at the
// per-IP login burst, and TestAPI_I18n_ProblemJSON's raw failed logins are not
// retried on 429. Go runs non-parallel tests before the parallel ones resume,
// so this test's two logins happen first, and it waits at the end until the
// limiter has refilled them (IP limiter: 5 per minute).
func TestMultiCluster_TokenRemoteGrant(t *testing.T) {
	_, clusterBName := ensureClusterB(t)

	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	admin := envInstance.cleanupAPIClient(t, adminUsername, adminPassword)

	suffix := time.Now().UnixNano()
	const ns = "gameplane-games"
	clusterID := fmt.Sprintf("e2e-mcp-mc-%d", suffix)
	readerRole := fmt.Sprintf("e2e-mcp-mc-rd-%d", suffix)
	// The user's primary role is mirrored as a cluster-wide binding on the
	// home cluster, so it carries no permissions: the only grant the user
	// holds is the remote namespace binding added below.
	emptyRole := fmt.Sprintf("e2e-mcp-mc-none-%d", suffix)
	unknownCluster := fmt.Sprintf("e2e-mcp-mc-does-not-exist-%d", suffix)

	createMulticlusterPanelRole(t, admin, emptyRole, []string{})

	mcpMCRegisterRemoteCluster(t, admin, clusterID, clusterBName)
	createE2EWorkloadRole(t, admin, readerRole, clusterID, ns, []string{"servers:read"})

	userName, userPW, userID := envInstance.CreateUser(t, admin, emptyRole, "e2e-mcp-mc")
	t.Cleanup(func() {
		r, _, _ := admin.Delete("/users/" + userID)
		if r != nil {
			_ = r.Body.Close()
		}
	})

	assignE2EWorkloadRole(t, admin, userID, readerRole, clusterID, ns)
	endpointRole := fmt.Sprintf("remote-endpoint-%d", suffix)
	createE2EWorkloadRole(t, admin, endpointRole, clusterID, "*", []string{"sftp:endpoint:read", "sftp:endpoint:edit"})
	assignE2EWorkloadRole(t, admin, userID, endpointRole, clusterID, "*")

	// Log in after the binding (binding changes keep existing sessions).
	user := envInstance.APIClient(t, userName, userPW)
	defer user.Close()
	lastLogin := time.Now()
	t.Cleanup(func() {
		// Hand the parallel tests a full login bucket: two logins refill in 24s.
		if d := 25*time.Second - time.Since(lastLogin); d > 0 {
			time.Sleep(d)
		}
	})

	_, token := mcpTokenReadsCreate(t, user, fmt.Sprintf("e2e-mcp-mc-%d", suffix))

	// --- Granted: a namespaced read on the remote cluster succeeds ----------
	status, b := mcpTokenReadsCall(t, user.BaseURL, token, http.MethodGet,
		"/pods?namespace="+ns+"&cluster="+clusterID)
	if status != http.StatusOK {
		t.Errorf("GET /pods granted ns on remote cluster with token: status=%d want 200 body=%s", status, b)
	}

	// --- Ungranted: the home cluster is refused, exactly like an unknown id --
	// The owner holds no grant on "local", so the request is refused there; an
	// unregistered id must answer with the same status and body, so the caller
	// cannot probe which cluster ids are registered.
	localStatus, localBody := mcpTokenReadsCall(t, user.BaseURL, token, http.MethodGet,
		"/pods?namespace="+ns+"&cluster=local")
	if localStatus < 400 || localStatus >= 500 {
		t.Errorf("GET /pods ungranted local cluster with token: status=%d want a 4xx refusal body=%s", localStatus, localBody)
	}
	unknownStatus, unknownBody := mcpTokenReadsCall(t, user.BaseURL, token, http.MethodGet,
		"/pods?namespace="+ns+"&cluster="+unknownCluster)
	if unknownStatus != localStatus || !bytes.Equal(unknownBody, localBody) {
		t.Errorf("GET /pods unknown cluster with token: status=%d body=%s; want identical to ungranted status=%d body=%s",
			unknownStatus, unknownBody, localStatus, localBody)
	}
	// The same holds for /namespaces, which has no permission of its own.
	nsLocalStatus, nsLocalBody := mcpTokenReadsCall(t, user.BaseURL, token, http.MethodGet, "/namespaces?cluster=local")
	nsUnknownStatus, nsUnknownBody := mcpTokenReadsCall(t, user.BaseURL, token, http.MethodGet, "/namespaces?cluster="+unknownCluster)
	if nsLocalStatus == http.StatusOK || nsLocalStatus != nsUnknownStatus || !bytes.Equal(nsLocalBody, nsUnknownBody) {
		t.Errorf("GET /namespaces with token: ungranted status=%d body=%s, unknown status=%d body=%s; want the same refusal",
			nsLocalStatus, nsLocalBody, nsUnknownStatus, nsUnknownBody)
	}

	browser := func(path string) (int, []byte) {
		resp, body, err := user.Get(path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode, body
	}
	localCode, localData := browser("/namespaces?cluster=local")
	missingCode, missingData := browser("/namespaces?cluster=" + unknownCluster)
	if localCode != http.StatusOK || missingCode != localCode || !bytes.Equal(localData, missingData) ||
		string(bytes.TrimSpace(localData)) != `{"namespaces":[]}` {
		t.Errorf("GET /namespaces with session: hidden status=%d, missing status=%d, want identical empty lists", localCode, missingCode)
	}

	checkHiddenCollections(t, "local", unknownCluster, func(path string) (int, []byte) {
		code, body := browser(path)
		status, data := mcpTokenReadsCall(t, user.BaseURL, token, http.MethodGet, path)
		if code != status || !bytes.Equal(body, data) {
			t.Errorf("GET %s: session status=%d, MCP status=%d, want identical responses", path, code, status)
		}
		return status, data
	})

	// --- Namespace-only grant: other namespaces on the remote cluster are refused ---
	status, b = mcpTokenReadsCall(t, user.BaseURL, token, http.MethodGet,
		"/pods?namespace=kube-system&cluster="+clusterID)
	if status != http.StatusBadRequest && status != http.StatusForbidden {
		t.Errorf("GET /pods kube-system on remote cluster with namespace-only grant: status=%d want a 400/403 refusal body=%s", status, b)
	}

	// --- Remote SFTP endpoint and service tokens (spec 040, T052) -----------
	t.Run("sftp-remote-endpoint", func(t *testing.T) {
		remoteSFTPEndpointChecks(t, admin, user, clusterID)
	})
}

// FR-09: a selected collection reveals neither cluster registration nor
// Kubernetes list metadata, through a session or a personal MCP token.
func checkHiddenCollections(t *testing.T, hidden, missing string, get func(string) (int, []byte)) {
	t.Helper()
	for _, list := range []struct{ path, kind string }{
		{"/servers", "GameServerList"},
		{"/users/me/servers", "GameServerList"},
		{"/backups", "BackupList"},
		{"/schedules", "BackupScheduleList"},
		{"/restores", "RestoreList"},
	} {
		hiddenStatus, hiddenBody := get(list.path + "?cluster=" + hidden)
		missingStatus, missingBody := get(list.path + "?cluster=" + missing)
		if hiddenStatus != http.StatusOK || missingStatus != http.StatusOK || !bytes.Equal(hiddenBody, missingBody) {
			t.Errorf("GET %s: hidden status=%d, missing status=%d, want identical 200 responses", list.path, hiddenStatus, missingStatus)
			continue
		}
		want := map[string]any{"apiVersion": "gameplane.local/v1alpha1", "kind": list.kind, "items": []any{}}
		var got map[string]any
		if err := json.Unmarshal(hiddenBody, &got); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("GET %s: expected an empty %s with only apiVersion, kind and items", list.path, list.kind)
		}
	}
}

// createMulticlusterPanelRole creates a custom role and removes it at cleanup.
func createMulticlusterPanelRole(t *testing.T, admin *APIClient, name string, permissions []string) {
	t.Helper()
	resp, body, err := admin.Post("/roles", map[string]any{
		"name":        name,
		"description": "Multicluster panel role",
		"permissions": permissions,
	})
	if err != nil {
		t.Fatalf("create role %s: %v", name, err)
	}
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create role %s: status=%d body=%s", name, resp.StatusCode, body)
	}
	_ = resp.Body.Close()
	t.Cleanup(func() {
		r, _, _ := admin.Delete("/roles/" + name)
		if r != nil {
			_ = r.Body.Close()
		}
	})
}

// mcpMCRegisterRemoteCluster registers the kind cluster kindName as a remote
// target under clusterID, waits until the API reports it Healthy, and
// deregisters it at cleanup.
func mcpMCRegisterRemoteCluster(t *testing.T, admin *APIClient, clusterID, kindName string) {
	t.Helper()
	kubeconfig := podReachableKubeconfig(t, kindName)
	resp, body, err := admin.Post("/clusters", map[string]string{
		"name":        clusterID,
		"displayName": "E2E MCP remote cluster",
		"kubeconfig":  string(kubeconfig),
	})
	if err != nil {
		t.Fatalf("POST /clusters: %v", err)
	}
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /clusters: status=%d body=%s", resp.StatusCode, string(body))
	}
	_ = resp.Body.Close()
	t.Cleanup(func() {
		r, _, _ := admin.Delete("/clusters/" + clusterID)
		if r != nil {
			_ = r.Body.Close()
		}
	})

	envInstance.Eventually(t, 60*time.Second, func() (bool, string) {
		resp, body, err := admin.Get("/clusters")
		if err != nil {
			return false, err.Error()
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			return false, fmt.Sprintf("GET /clusters: status=%d body=%s", resp.StatusCode, string(body))
		}
		var discovery struct {
			Items []struct {
				Name  string `json:"name"`
				Phase string `json:"phase"`
			} `json:"items"`
		}
		if err := json.Unmarshal(body, &discovery); err != nil {
			return false, err.Error()
		}
		for _, item := range discovery.Items {
			if item.Name == clusterID && item.Phase == "Healthy" {
				return true, ""
			}
		}
		return false, "cluster not yet healthy: " + string(body)
	})
}
