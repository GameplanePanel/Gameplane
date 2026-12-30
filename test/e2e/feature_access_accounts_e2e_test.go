//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

// featureAccessUser creates an account and removes it when the test ends.
func featureAccessUser(t *testing.T, admin *APIClient, role, prefix string) (name, password, id string) {
	t.Helper()
	name, password, id = envInstance.CreateUser(t, admin, role, prefix)
	featureAccessDelete(t, admin, "/users/"+id)
	return name, password, id
}

// Config management and custom roles never reach the duties reserved for the
// primary panel administrator.
func TestFeatureAccess_PrimaryAdminOnly(t *testing.T) {
	t.Parallel()
	admin := featureAdmin(t)
	roleName := featureAccessName("fa-delegate")
	featureAccessDelete(t, admin, "/roles/"+roleName)
	checkedWorkloadRequest(t, admin, http.MethodPost, "/roles",
		map[string]any{"name": roleName, "permissions": []string{"config:read", "config:manage"}}, http.StatusCreated)
	user, password, _ := featureAccessUser(t, admin, roleName, "fa-delegate")
	delegate := envInstance.cleanupAPIClient(t, user, password)

	checkedWorkloadRequest(t, delegate, http.MethodGet, "/admin/config", nil, http.StatusOK)

	type role struct {
		ID       string           `json:"id"`
		Name     string           `json:"name"`
		Grants   []map[string]any `json:"grants"`
		Revision int64            `json:"revision"`
	}
	viewer := func(t *testing.T) role {
		t.Helper()
		raw := checkedWorkloadRequest(t, admin, http.MethodGet, "/access/roles", nil, http.StatusOK)
		var library struct {
			Roles []role `json:"roles"`
		}
		if err := json.Unmarshal(raw, &library); err != nil {
			t.Fatalf("decode role library: %v", err)
		}
		i := slices.IndexFunc(library.Roles, func(r role) bool { return r.ID == "viewer" })
		if i < 0 || len(library.Roles[i].Grants) == 0 {
			t.Fatalf("shipped Viewer role: %s", raw)
		}
		return library.Roles[i]
	}

	t.Run("only_the_primary_admin_manages_sign_in_providers", func(t *testing.T) {
		checkedWorkloadRequest(t, delegate, http.MethodPut, "/admin/config/auth", featureAccessLocalLogin(true), http.StatusForbidden)
		checkedWorkloadRequest(t, delegate, http.MethodPut, "/admin/auth/providers/fa-delegate/secret", map[string]any{
			"clientSecret": "x", "kind": "oidc", "issuer": "https://idp.example.invalid", "clientID": "fa",
		}, http.StatusForbidden)
	})

	t.Run("only_the_primary_admin_edits_server_roles", func(t *testing.T) {
		before := viewer(t)
		path := "/access/roles/viewer"
		edit := map[string]any{"operation": "edit", "name": before.Name + " (e2e)", "grants": before.Grants[:len(before.Grants)-1]}
		checkedWorkloadRequest(t, delegate, http.MethodGet, "/access/roles", nil, http.StatusForbidden)
		checkedWorkloadRequest(t, delegate, http.MethodPost, path+"/preview", edit, http.StatusForbidden)
		checkedWorkloadRequest(t, delegate, http.MethodPut, path, edit, http.StatusForbidden)

		// The API refuses a save when an account, a role or any game server
		// changed after the preview. Other tests here do that all the time, so
		// preview again then, as an admin would.
		save := func(change map[string]any) {
			envInstance.Eventually(t, time.Minute, func() (bool, string) {
				request := maps.Clone(change)
				request["preview"] = workloadPreviewToken(t, admin, path+"/preview", change)
				resp, raw, err := admin.Do(http.MethodPut, path, request)
				if err != nil {
					t.Fatalf("PUT %s: %v", path, err)
				}
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusConflict {
					t.Fatalf("PUT %s: %d %s", path, resp.StatusCode, raw)
				}
				return resp.StatusCode == http.StatusOK, string(raw)
			})
		}
		t.Cleanup(func() {
			now := viewer(t)
			if now.Name == before.Name && len(now.Grants) == len(before.Grants) {
				return
			}
			save(map[string]any{"operation": "edit", "name": before.Name, "grants": before.Grants})
		})

		stale := maps.Clone(edit)
		stale["preview"] = workloadPreviewToken(t, admin, path+"/preview", edit)
		tmpl, server := featureAccessName("fa-role-tmpl"), featureAccessName("fa-role")
		applyBusyboxTemplate(t, tmpl)
		applyBusyboxGameServer(t, featureAccessGames, server, tmpl)
		raw := checkedWorkloadRequest(t, admin, http.MethodPut, path, stale, http.StatusConflict)
		if !strings.Contains(string(raw), "access changed") {
			t.Fatalf("save after a new server appeared: %s", raw)
		}

		save(edit)
		after := viewer(t)
		if after.Name != before.Name+" (e2e)" || len(after.Grants) != len(before.Grants)-1 || after.Revision <= before.Revision {
			t.Fatalf("edited shipped role: before %+v after %+v", before, after)
		}
	})

	t.Run("theme_sources_need_themes_manage", func(t *testing.T) {
		name := featureAccessName("fa-theme")
		body := map[string]any{"name": name, "type": "http",
			"spec": map[string]any{"http": map[string]any{"url": "https://themes.example.invalid/t.tar.gz"}}}
		checkedWorkloadRequest(t, delegate, http.MethodPost, "/themes/sources", body, http.StatusForbidden)
		checkedWorkloadRequest(t, delegate, http.MethodDelete, "/themes/sources/official", nil, http.StatusForbidden)
	})
}

func TestFeatureAccess_AccountRemoval(t *testing.T) {
	t.Parallel()
	admin := featureAdmin(t)
	anon := featureAnonymous(t)
	user, password, id := featureAccessUser(t, admin, "viewer", "fa-removed")

	// A hand-made login, to see the cookies the panel sets.
	body, err := json.Marshal(map[string]string{"username": user, "password": password})
	if err != nil {
		t.Fatal(err)
	}
	resp, raw := featureAccessSend(t, anon.HTTP, http.MethodPost, anon.BaseURL+"/auth/login", string(body),
		map[string]string{"Content-Type": "application/json"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login: %d %s", resp.StatusCode, raw)
	}
	session := &APIClient{BaseURL: anon.BaseURL, HTTP: anon.HTTP}
	cookies := map[string]*http.Cookie{}
	for _, c := range resp.Cookies {
		cookies[c.Name] = c
	}

	t.Run("session_cookie_is_httponly_secure_lax", func(t *testing.T) {
		c := cookies["gameplane_session"]
		if c == nil || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Value == "" {
			t.Fatal("session cookie must be HttpOnly, Secure and SameSite=Lax")
		}
		csrf := cookies["gameplane_csrf"]
		if csrf == nil || csrf.HttpOnly || !csrf.Secure || csrf.SameSite != http.SameSiteLaxMode {
			t.Fatal("CSRF cookie must be Secure, SameSite=Lax and readable by scripts")
		}
	})
	if cookies["gameplane_csrf"] == nil {
		t.Fatal("login set no CSRF cookie")
	}
	session.CSRF = cookies["gameplane_csrf"].Value

	_, token := mcpTokenReadsCreate(t, session, featureAccessName("fa-token"))
	checkedWorkloadRequest(t, session, http.MethodPut, "/users/me/language", map[string]any{"language": nil}, http.StatusNoContent)
	if code, _ := mcpTokenReadsCall(t, anon.BaseURL, token, http.MethodGet, "/users/me"); code != http.StatusOK {
		t.Fatalf("token before removal: %d", code)
	}
	checkedWorkloadRequest(t, admin, http.MethodDelete, "/users/"+id, nil, http.StatusNoContent)

	t.Run("removed_session_and_tokens_are_refused", func(t *testing.T) {
		checkedWorkloadRequest(t, session, http.MethodGet, "/users/me", nil, http.StatusUnauthorized)
		if code, _ := mcpTokenReadsCall(t, anon.BaseURL, token, http.MethodGet, "/users/me"); code != http.StatusUnauthorized {
			t.Fatalf("token after removal: %d", code)
		}
	})

	t.Run("audit_history_outlives_the_account", func(t *testing.T) {
		query := url.Values{"format": {"json"}, "actor": {user}}
		raw := checkedWorkloadRequest(t, admin, http.MethodGet, "/admin/audit/export?"+query.Encode(), nil, http.StatusOK)
		var events []featureAccessEvent
		if err := json.Unmarshal(raw, &events); err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(events, func(e featureAccessEvent) bool { return e.Path == "/users/me/language" }) {
			t.Fatalf("removed user's audit events: %s", raw)
		}
	})
}

// A share link lives only as long as its creator may still use the server.
func TestFeatureAccess_ShareFollowsCreator(t *testing.T) {
	t.Parallel()
	const ns = featureAccessGames
	admin := featureAdmin(t)
	anon := featureAnonymous(t)
	ownerName, ownerPassword, ownerID := featureAccessUser(t, admin, "operator", "fa-share-owner")
	_, _, heirID := featureAccessUser(t, admin, "operator", "fa-share-heir")
	owner := envInstance.cleanupAPIClient(t, ownerName, ownerPassword)

	tmpl := featureAccessName("fa-share-tmpl")
	applyBusyboxTemplate(t, tmpl)
	name := featureAccessName("fa-share")
	uid := createGameServerViaAPI(t, owner, ns, name, tmpl)
	waitForAccessTemplate(t, ns, name, tmpl, uid)
	servers := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns)

	share := func(canStart bool) string {
		raw := checkedWorkloadRequest(t, owner, http.MethodPost, "/servers/"+name+":shares?namespace="+ns,
			map[string]any{"canStart": canStart, "neverExpires": true}, http.StatusOK)
		var out struct {
			Token string `json:"token"`
		}
		if err := json.Unmarshal(raw, &out); err != nil || out.Token == "" {
			t.Fatalf("create share: %v", err)
		}
		return out.Token
	}
	viewOnly, waking := share(false), share(true)
	// A link wakes only a server that may fall asleep.
	idle := []byte(`{"spec":{"idle":{"enabled":true,"afterMinutes":1440}}}`)
	if _, err := servers.Patch(t.Context(), name, types.MergePatchType, idle, metav1.PatchOptions{}); err != nil {
		t.Fatalf("turn on idle sleep: %v", err)
	}

	status := func(t *testing.T, token string) int {
		t.Helper()
		code, _ := publicShareGet(t.Context(), t, anon.BaseURL, token)
		return code
	}
	start := func(t *testing.T, token string) (int, string) {
		t.Helper()
		resp, raw := featureAccessSend(t, anon.HTTP, http.MethodPost, anon.BaseURL+"/shares/"+token+"/start", "", nil)
		return resp.StatusCode, string(raw)
	}
	wake := func() string {
		obj, err := servers.Get(t.Context(), name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return obj.GetAnnotations()["gameplane.local/idle-wake-requested"]
	}
	waitStatus := func(t *testing.T, token string, want int) {
		t.Helper()
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			got := status(t, token)
			return got == want, fmt.Sprintf("share status %d, want %d", got, want)
		})
	}
	waitStatus(t, viewOnly, http.StatusOK)

	t.Run("waking_needs_the_link_to_allow_it", func(t *testing.T) {
		if code, raw := start(t, viewOnly); code != http.StatusNotFound || wake() != "" {
			t.Fatalf("start through a view-only link: %d %s, wake=%q", code, raw, wake())
		}
		// The start answers 404 when the server changes under it.
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			code, raw := start(t, waking)
			return code == http.StatusAccepted, fmt.Sprintf("start through a waking link: %d %s", code, raw)
		})
	})

	t.Run("manual_stop_is_not_woken", func(t *testing.T) {
		suspend := func(value bool) {
			ctx := context.WithoutCancel(t.Context())
			patch := fmt.Appendf(nil, `{"spec":{"suspend":%t}}`, value)
			if _, err := servers.Patch(ctx, name, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
				t.Fatalf("set suspend=%t: %v", value, err)
			}
		}
		suspend(true)
		defer suspend(false)
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			code, raw := start(t, waking)
			if code == http.StatusAccepted {
				t.Fatalf("a stopped server was started: %s", raw)
			}
			return code == http.StatusConflict, fmt.Sprintf("start of a stopped server: %d %s", code, raw)
		})
	})

	t.Run("creator_losing_access_closes_the_link", func(t *testing.T) {
		waitStatus(t, viewOnly, http.StatusOK)
		checkedWorkloadRequest(t, admin, http.MethodPost, "/users/"+ownerID+"/disable", nil, http.StatusNoContent)
		waitStatus(t, viewOnly, http.StatusNotFound)
		if code, raw := start(t, waking); code != http.StatusNotFound {
			t.Fatalf("start after the creator was disabled: %d %s", code, raw)
		}
		checkedWorkloadRequest(t, admin, http.MethodPost, "/users/"+ownerID+"/enable", nil, http.StatusNoContent)
		waitStatus(t, viewOnly, http.StatusOK)
	})

	t.Run("ownership_transfer_revokes_the_link", func(t *testing.T) {
		heir, err := strconv.ParseInt(heirID, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		// The operator may write to the server between the API's read and write.
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			resp, raw, err := admin.Post("/servers/"+name+":transfer?namespace="+ns, map[string]any{"userId": heir})
			if err != nil {
				return false, err.Error()
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusConflict {
				t.Fatalf("transfer: %d %s", resp.StatusCode, raw)
			}
			return resp.StatusCode == http.StatusNoContent, fmt.Sprintf("transfer: %d %s", resp.StatusCode, raw)
		})
		obj, err := servers.Get(t.Context(), name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if got, _, _ := unstructured.NestedString(obj.Object, "metadata", "annotations", "gameplane.local/owner-id"); got != heirID {
			t.Fatalf("owner after transfer %q, want %s", got, heirID)
		}
		waitStatus(t, viewOnly, http.StatusNotFound)
	})
}
