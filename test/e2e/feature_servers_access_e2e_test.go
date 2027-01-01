//go:build e2e

package e2e

import (
	"fmt"
	"net/http"
	"strconv"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestFeatureServers_OwnershipAndDelegation(t *testing.T) {
	t.Parallel()
	admin := featureAdmin(t)
	name := featureServersName("owner")
	featureServersTemplate(t, name, nil)
	featureServersServer(t, featureServersNS, name, name, nil)
	waitForAccessTemplate(t, featureServersNS, name, name, featureServersCR(t, featureServersNS, name).GetUID())
	delegateName, delegatePassword, delegate := featureServersMember(t, admin, "e2e-fsrv-delegate")
	_, _, subject := featureServersMember(t, admin, "e2e-fsrv-subject")
	transfer := "/servers/" + name + ":transfer?namespace=" + featureServersNS

	t.Run("transfer to an account that cannot sign in is refused", func(t *testing.T) {
		var created struct {
			ID int64 `json:"id"`
		}
		featureServersDecode(t, checkedWorkloadRequest(t, admin, http.MethodPost, "/users", map[string]any{
			"username": featureServersName("pending"), "role": "@assigned-servers-only",
		}, http.StatusOK), &created)
		featureServersDropUser(t, admin, strconv.FormatInt(created.ID, 10))
		_, _, disabled := featureServersMember(t, admin, "e2e-fsrv-disabled")
		status, body := featureServersDo(t, admin, http.MethodPost, fmt.Sprintf("/users/%d/disable", disabled), nil)
		if status/100 != 2 {
			t.Fatalf("disable user: %d %s", status, body)
		}
		for label, id := range map[string]int64{"pending invitation": created.ID, "disabled": disabled, "nonexistent": 9_000_000_000} {
			status, body := featureServersDo(t, admin, http.MethodPost, transfer, map[string]any{"userId": id})
			if status != http.StatusNotFound {
				t.Errorf("transfer to %s account: %d %s, want 404", label, status, body)
			}
		}
		// The same request succeeds for an active account.
		featureServersEventually(t, admin, http.MethodPost, transfer, map[string]any{"userId": subject}, http.StatusNoContent)
	})

	t.Run("a delegate cannot delegate membership management", func(t *testing.T) {
		_, _, id := featureServersMember(t, admin, "e2e-fsrv-third")
		featureServersAssign(t, admin, name, "invite", id, featureServersGrants("server.view")...)
		featureServersAssign(t, admin, name, "invite", delegate, featureServersGrants("server.view", "members.view", "members.edit")...)
		client := featureServersSignIn(t, delegateName, delegatePassword, name)
		preview := "/servers/" + name + "/access/members/preview?namespace=" + featureServersNS
		propose := func(actions ...string) (int, []byte) {
			return featureServersDo(t, client, http.MethodPost, preview, map[string]any{
				"operation": "edit", "userId": id, "grants": featureServersGrants(actions...),
			})
		}
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			status, body := propose("server.view")
			return status == http.StatusOK, fmt.Sprintf("delegate's plain edit: %d %s", status, body)
		})
		for _, action := range []string{"members.view", "members.invite", "members.edit", "members.remove"} {
			if status, body := propose("server.view", action); status != http.StatusForbidden {
				t.Errorf("delegate granting %s: %d %s, want 403", action, status, body)
			}
		}
	})
}

func TestFeatureServers_SettingsConfig(t *testing.T) {
	t.Parallel()
	admin := featureAdmin(t)
	name := featureServersStart(t, "config", map[string]any{"configSchema": []any{
		map[string]any{"name": "DIFFICULTY", "type": "enum", "enum": []any{"easy", "hard"}, "default": "easy"},
		map[string]any{"name": "maxPlayers", "envName": "MAX_PLAYERS", "type": "int", "min": int64(1), "max": int64(32), "default": "8"},
	}}, nil)
	path := "/servers/" + name + "/settings/game"
	selected := *admin
	selected.serverUID = string(featureServersCR(t, featureServersNS, name).GetUID())
	save := func(field, value string) (int, []byte) {
		var section struct {
			UID             string `json:"uid"`
			ResourceVersion string `json:"resourceVersion"`
		}
		// A server that is still settling answers 404 or 409.
		status, body := featureServersDo(t, &selected, http.MethodGet, path, nil)
		if status != http.StatusOK {
			return status, body
		}
		featureServersDecode(t, body, &section)
		return featureServersDo(t, &selected, http.MethodPut, path, map[string]any{
			"uid": section.UID, "resourceVersion": section.ResourceVersion, "fields": map[string]any{field: value},
		})
	}
	mustSave := func(t *testing.T, field, value string) {
		t.Helper()
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			status, body := save(field, value)
			return status == http.StatusOK, fmt.Sprintf("save %s=%s: %d %s", field, value, status, body)
		})
	}
	env := func() map[string]string {
		ss, err := envInstance.K8s.AppsV1().StatefulSets(featureServersNS).Get(t.Context(), name, metav1.GetOptions{})
		if err != nil {
			t.Fatalf("get StatefulSet: %v", err)
		}
		values := map[string]string{}
		for _, container := range ss.Spec.Template.Spec.Containers {
			if container.Name == "game" {
				for _, e := range container.Env {
					values[e.Name] = e.Value
				}
			}
		}
		return values
	}

	t.Run("a saved value reaches the game environment", func(t *testing.T) {
		mustSave(t, "DIFFICULTY", "hard")
		mustSave(t, "maxPlayers", "24")
		envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
			got := env()
			return got["DIFFICULTY"] == "hard" && got["MAX_PLAYERS"] == "24", fmt.Sprintf("game env: %v", got)
		})
	})

	t.Run("a bad value is rejected", func(t *testing.T) {
		for field, value := range map[string]string{"DIFFICULTY": "nightmare", "maxPlayers": "33"} {
			var status int
			var body []byte
			envInstance.Eventually(t, time.Minute, func() (bool, string) {
				status, body = save(field, value)
				return status != http.StatusConflict && status != http.StatusNotFound, fmt.Sprintf("%d %s", status, body)
			})
			if status != http.StatusBadRequest && status != http.StatusForbidden {
				t.Errorf("save %s=%s: %d %s, want a refusal", field, value, status, body)
			}
		}
		config, _ := featureServersCR(t, featureServersNS, name).Object["spec"].(map[string]any)["config"].(map[string]any)
		if config["DIFFICULTY"] != "hard" || config["maxPlayers"] != "24" {
			t.Fatalf("refused values changed the config: %v", config)
		}
	})
}
