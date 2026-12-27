//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// TestAPI_OwnerCollaboratorAccess exercises ownership, the retired annotation
// route and an explicitly previewed replacement assignment against the API.
func TestAPI_OwnerCollaboratorAccess(t *testing.T) {
	t.Parallel()

	const ns = "gameplane-games"
	const tmpl = "e2e-owner-collab-tmpl"
	gsName := fmt.Sprintf("e2e-access-survival-%d", time.Now().UnixNano())

	// Bootstrap and create admin client.
	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	admin := envInstance.cleanupAPIClient(t, adminUsername, adminPassword)
	admin.retryMutationLimit = true

	// Both accounts have an empty panel role. Ownership and a subsequent
	// UID-scoped assignment must be sufficient on their own.
	// Registered for cleanup before the users so it is deleted after them
	// (role deletion requires no remaining bindings).
	noPermRole := fmt.Sprintf("e2e-owner-collab-noperm-%d", time.Now().UnixNano())
	t.Cleanup(func() {
		r, _, _ := admin.Delete("/roles/" + noPermRole)
		if r != nil {
			r.Body.Close()
		}
	})
	roleResp, roleBody, err := admin.Post("/roles", map[string]any{
		"name":        noPermRole,
		"description": "e2e: zero permissions (ownership fallback tests)",
		"permissions": []string{},
	})
	if err != nil {
		t.Fatalf("create no-perm role: %v", err)
	}
	defer roleResp.Body.Close()
	if roleResp.StatusCode != http.StatusCreated {
		t.Fatalf("create no-perm role: status=%d body=%s", roleResp.StatusCode, string(roleBody))
	}

	// Start with neither account assigned to any workload.
	ownerName, ownerPW, ownerID := envInstance.CreateUser(t, admin, noPermRole, "e2e-owner-collab-owner")
	collabName, collabPW, collabID := envInstance.CreateUser(t, admin, noPermRole, "e2e-owner-collab-collab")

	t.Cleanup(func() {
		r, _, _ := admin.Delete("/users/" + ownerID)
		if r != nil {
			r.Body.Close()
		}
	})
	t.Cleanup(func() {
		r, _, _ := admin.Delete("/users/" + collabID)
		if r != nil {
			r.Body.Close()
		}
	})

	applyBusyboxTemplate(t, tmpl)
	createdUID := createGameServerViaAPI(t, admin, ns, gsName, tmpl)
	waitForAccessTemplate(t, ns, gsName, tmpl, createdUID)
	servers := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns)
	// The controller can update the server between authorization and a
	// conditional write. Retry only conflicts on the original test server.
	requireWrite := func(t *testing.T, cli *APIClient, method, action string, payload any) {
		t.Helper()
		path := "/servers/" + gsName + action + "?namespace=" + ns
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			current, err := servers.Get(ctx, gsName, metav1.GetOptions{})
			if err != nil {
				t.Fatalf("get server before %s %s: %v", method, path, err)
			}
			if current.GetUID() != createdUID {
				t.Fatalf("server UID changed from %s to %s", createdUID, current.GetUID())
			}
			resp, body, err := cli.DoContext(ctx, method, path, payload)
			if err != nil {
				t.Fatalf("%s %s: %v", method, path, err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusConflict {
				return false, fmt.Sprintf("%s %s conflicted: %s", method, path, body)
			}
			if resp.StatusCode != http.StatusNoContent {
				t.Fatalf("%s %s: status=%d want=204 body=%s", method, path, resp.StatusCode, body)
			}
			return true, ""
		})
	}

	// Transfer ownership to owner-user.
	ownerIDInt, err := strconv.ParseInt(ownerID, 10, 64)
	if err != nil || ownerIDInt <= 0 {
		t.Fatalf("owner id %q: %v", ownerID, err)
	}
	requireWrite(t, admin, http.MethodPost, ":transfer", map[string]any{
		"userId": ownerIDInt,
	})

	collabIDInt, err := strconv.ParseInt(collabID, 10, 64)
	if err != nil || collabIDInt <= 0 {
		t.Fatalf("member id %q: %v", collabID, err)
	}

	// Create authenticated clients for owner and collaborator.
	owner := envInstance.APIClient(t, ownerName, ownerPW)
	owner.retryMutationLimit = true
	defer owner.Close()

	collab := envInstance.APIClient(t, collabName, collabPW)
	collab.retryMutationLimit = true
	defer collab.Close()

	// Test: owner can GET the server despite having no namespace role bindings.
	t.Run("owner can GET server", func(t *testing.T) {
		resp, body, err := owner.Get("/servers/" + gsName + "?namespace=" + ns)
		if err != nil {
			t.Errorf("owner GET server: %v", err)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("owner GET server: status=%d body=%s", resp.StatusCode, string(body))
		}
	})

	// A private UID stays hidden even when a client knows its name.
	t.Run("unassigned user cannot discover server", func(t *testing.T) {
		assertAPIStatus(t, collab, "/servers/"+gsName+"?namespace="+ns, http.StatusNotFound)
		assertHiddenEventScope(t, collab, "local", ns)
	})
	t.Run("owner sees the retired API with its successor", func(t *testing.T) {
		resp, body, err := owner.Do(http.MethodPut, "/servers/"+gsName+":collaborators?namespace="+ns, map[string]any{"userIds": []int64{collabIDInt}})
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusGone || !strings.Contains(resp.Header.Get("Link"), "/servers/"+gsName+"/access/members") {
			t.Fatalf("retired route %d %s", resp.StatusCode, body)
		}
		assertAPIStatus(t, collab, "/servers/"+gsName+"?namespace="+ns, http.StatusNotFound)
	})
	t.Run("server invitation alone does not expose unassigned accounts", func(t *testing.T) {
		for _, subject := range []int64{collabIDInt, 9000000000} {
			resp, body, err := owner.Post("/servers/"+gsName+"/access/members/preview?namespace="+ns, map[string]any{
				"operation": "invite", "userId": subject, "grants": []map[string]string{{"action": "server.view"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("invite preview by server owner returned %d: %s", resp.StatusCode, body)
			}
		}
	})
	if !t.Run("admin previews and assigns Power User to one UID", func(t *testing.T) {
		selected := *admin
		selected.serverUID = string(createdUID)
		changeDirectMember(t, &selected, gsName, ns, collabIDInt, "invite", []string{"power-user"})
	}) {
		return
	}

	// Test: owner can GET /users/me/servers and it includes the server.
	t.Run("owner GET /users/me/servers includes owned server", func(t *testing.T) {
		resp, body, err := owner.Get("/users/me/servers")
		if err != nil {
			t.Errorf("owner GET /users/me/servers: %v", err)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("owner GET /users/me/servers: status=%d body=%s", resp.StatusCode, string(body))
			return
		}
		if !strings.Contains(string(body), gsName) {
			t.Errorf("owner /users/me/servers does not include owned server %s: body=%s", gsName, string(body))
		}
	})

	// Test: collaborator can now GET the server (after being added).
	t.Run("collab can GET server after being added", func(t *testing.T) {
		resp, body, err := collab.Get("/servers/" + gsName + "?namespace=" + ns)
		if err != nil {
			t.Errorf("collab GET server: %v", err)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("collab GET server after add: status=%d want=200 body=%s", resp.StatusCode, string(body))
		}
	})

	t.Run("assigned Power User can start server", func(t *testing.T) {
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			resp, body, err := collab.Post("/servers/"+gsName+":start?namespace="+ns, nil)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusConflict {
				return false, "concurrent status update"
			}
			if resp.StatusCode != http.StatusAccepted {
				t.Fatalf("Power User start: status=%d body=%s", resp.StatusCode, body)
			}
			return true, ""
		})
	})

	// Test: collaborator can GET /users/me/servers and it includes the server.
	t.Run("collab GET /users/me/servers includes collaborated server", func(t *testing.T) {
		resp, body, err := collab.Get("/users/me/servers")
		if err != nil {
			t.Errorf("collab GET /users/me/servers: %v", err)
			return
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("collab GET /users/me/servers: status=%d body=%s", resp.StatusCode, string(body))
			return
		}
		if !strings.Contains(string(body), gsName) {
			t.Errorf("collab /users/me/servers does not include collaborated server %s: body=%s", gsName, string(body))
		}
	})

	// Test: collaborator gets 403 on POST :transfer (owner-only).
	t.Run("collab gets 403 on :transfer", func(t *testing.T) {
		resp, body, err := collab.Post("/servers/"+gsName+":transfer?namespace="+ns, map[string]any{
			"userId": ownerIDInt,
		})
		if err != nil {
			t.Errorf("collab POST :transfer: %v", err)
			return
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("collab POST :transfer: status=%d want=403 body=%s", resp.StatusCode, string(body))
		}
	})

	// Test: collaborator gets 403 on PUT :collaborators (owner-only).
	t.Run("collab gets 403 on :collaborators", func(t *testing.T) {
		resp, body, err := collab.Do(http.MethodPut, "/servers/"+gsName+":collaborators?namespace="+ns, map[string]any{
			"userIds": []int64{},
		})
		if err != nil {
			t.Errorf("collab PUT :collaborators: %v", err)
			return
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("collab PUT :collaborators: status=%d want=403 body=%s", resp.StatusCode, string(body))
		}
	})

	// Test: collaborator gets 403 on DELETE (owner-only).
	t.Run("collab gets 403 on DELETE", func(t *testing.T) {
		resp, body, err := collab.Delete("/servers/" + gsName + "?namespace=" + ns)
		if err != nil {
			t.Errorf("collab DELETE server: %v", err)
			return
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("collab DELETE server: status=%d want=403 body=%s", resp.StatusCode, string(body))
		}
	})

	t.Run("Alex on Survival Staging and Production", func(t *testing.T) {
		alexServerAccessJourney(t, admin, collab, collabIDInt, ns, gsName, tmpl, createdUID)
	})

	t.Run("delegate one uploaded PTY action without console access", func(t *testing.T) {
		checkUploadedPTYDelegation(t, admin, collab, collabIDInt, ns)
	})

	// Test: owner can DELETE the server (cleanup + permission check).
	t.Run("owner can DELETE server", func(t *testing.T) {
		requireWrite(t, owner, http.MethodDelete, "", nil)
	})
}

func assertHiddenEventScope(t *testing.T, viewer *APIClient, hidden, ns string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var missing string
	for _, cluster := range []string{"unknown", hidden} {
		resp, data, err := viewer.DoContext(ctx, http.MethodGet, "/events?namespace="+ns+"&cluster="+cluster, nil)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest || len(data) == 0 || cluster == hidden && string(data) != missing {
			t.Fatalf("event admission for %s returned %d: %s", cluster, resp.StatusCode, data)
		}
		missing = string(data)
	}
}

// The preview, commit and every retry must use the same live server.
func membershipClient(t *testing.T, caller *APIClient, path, query string) *APIClient {
	t.Helper()
	selected := *caller
	raw := checkedWorkloadRequest(t, caller, http.MethodGet, strings.TrimSuffix(path, "/members")+query, nil, http.StatusOK)
	var controls struct{ Target struct{ UID string } }
	if err := json.Unmarshal(raw, &controls); err != nil || controls.Target.UID == "" {
		t.Fatalf("missing membership target for %s: %s (%v)", path, raw, err)
	}
	if caller.serverUID != "" && caller.serverUID != controls.Target.UID {
		t.Fatalf("membership target changed from %s to %s", caller.serverUID, controls.Target.UID)
	}
	selected.serverUID = controls.Target.UID
	return &selected
}

// changeDirectMember exercises the same preview/commit contract on remote and
// local panels and repeats only when the server changed between requests.
func changeDirectMember(t *testing.T, admin *APIClient, server, ns string, subject int64, operation string, roles []string, grants ...any) {
	t.Helper()
	path := "/servers/" + server + "/access/members"
	query := "?namespace=" + ns
	changeDirectMemberAt(t, admin, path, query, subject, operation, roles, grants...)
}

func changeDirectMemberAt(t *testing.T, admin *APIClient, path, query string, subject int64, operation string, roles []string, grants ...any) {
	t.Helper()
	admin = membershipClient(t, admin, path, query)
	var stalePreview string
	envInstance.Eventually(t, time.Minute, func() (bool, string) {
		body := map[string]any{"operation": operation, "userId": subject}
		if len(grants) > 0 {
			body["grants"] = grants
		} else if operation != "remove" {
			body["roleIds"] = roles
		}
		resp, data, err := admin.Post(path+"/preview"+query, body)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("member preview status %d: %s", resp.StatusCode, data)
		}
		var proposal struct{ Preview, UID string }
		if err := json.Unmarshal(data, &proposal); err != nil || proposal.Preview == "" || proposal.UID != admin.serverUID {
			t.Fatalf("unexpected membership review for %s: %s (%v)", admin.serverUID, data, err)
		}
		if proposal.Preview == stalePreview {
			t.Fatal("server reported a stale review but returned the identical token")
		}
		body["preview"] = proposal.Preview
		method, target := http.MethodPost, path
		if operation == "edit" {
			method, target = http.MethodPut, path+"/"+strconv.FormatInt(subject, 10)
		}
		if operation == "remove" {
			method, target = http.MethodDelete, path+"/"+strconv.FormatInt(subject, 10)
		}
		resp, data, err = admin.Do(method, target+query, body)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusConflict && strings.TrimSpace(string(data)) == "access changed or is still referenced" {
			stalePreview = proposal.Preview
			return false, "server or policy changed while reviewing assignment"
		}
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("member commit status %d: %s", resp.StatusCode, data)
		}
		return true, ""
	})
}
