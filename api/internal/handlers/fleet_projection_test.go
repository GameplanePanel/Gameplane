package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

// Exercise the mounted route with a controller update between admission and
// response. The original preview must not survive a changed authority.
func TestServerAccessDuringReconciliation(t *testing.T) {
	for _, test := range []struct {
		change string
		want   int
		reads  int
	}{
		{"unchanged", http.StatusOK, 2},
		{"node assigned", http.StatusOK, 3},
		{"restart completed", http.StatusOK, 3},
		{"continuously changing", http.StatusNotFound, 4},
		{"replaced", http.StatusNotFound, 2},
		{"new owner", http.StatusNotFound, 2},
		{"spec changed", http.StatusNotFound, 2},
		{"view revoked", http.StatusNotFound, 2},
		{"session revoked", http.StatusNotFound, 2},
		{"action blocked during retry", http.StatusNotFound, 3},
	} {
		t.Run(test.change, func(t *testing.T) {
			rt, actor, k, original := contentTestPlacement(t)
			r := contentRouter(rt, actor)
			MountFleet(r, rt.Registry, rt.Store)
			block := func(action string) {
				t.Helper()
				if err := blockContentAction(t.Context(), rt, actor.ID, action); err != nil {
					t.Fatal(err)
				}
			}
			reads := 0
			client := k.Dynamic.(*dynamicfake.FakeDynamicClient)
			client.PrependReactor("get", kube.GVRs["servers"].Resource, func(clienttesting.Action) (bool, runtime.Object, error) {
				reads++
				gs := original.DeepCopy()
				if reads == 1 {
					return true, gs, nil
				}
				a := gs.GetAnnotations()
				if a == nil {
					a = map[string]string{}
				}
				a["gameplane.local/node"] = "node-1"
				switch test.change {
				case "unchanged":
					return true, gs, nil
				case "replaced":
					gs.SetUID("replacement")
				case "new owner":
					a[ownerIDAnnotation] = "2000"
				case "spec changed":
					gs.Object["spec"].(map[string]any)["suspend"] = true
				case "restart completed":
					a["gameplane.local/restart-completed"] = "done"
				case "continuously changing":
					a["gameplane.local/node"] = fmt.Sprintf("node-%d", reads)
				case "view revoked":
					block("server.view")
				case "session revoked":
					if _, err := rt.Store.DB.ExecContext(t.Context(), "UPDATE users SET session_epoch=session_epoch+1 WHERE id=?", actor.ID); err != nil {
						t.Fatal(err)
					}
				case "action blocked during retry":
					if reads == 3 {
						block("settings.version.edit")
					}
				}
				gs.SetAnnotations(a)
				return true, gs, nil
			})
			rr := do(t, r, http.MethodGet, versionBase+"/access", nil)
			if rr.Code != test.want || reads != test.reads {
				t.Fatalf("status %d, reads %d: %s", rr.Code, reads, rr.Body)
			}
			if test.want != http.StatusOK {
				if strings.Contains(rr.Body.String(), "availableActions") || strings.Contains(rr.Body.String(), "server-uid") {
					t.Fatalf("stale access: %s", rr.Body)
				}
				return
			}
			var view serverAccessView
			if err := json.Unmarshal(rr.Body.Bytes(), &view); err != nil || view.Target.UID != string(original.GetUID()) || len(view.AvailableActions) == 0 || !view.CanWrite {
				t.Fatalf("missing access: %s", rr.Body)
			}
		})
	}
}

func TestServerAccessSeparatesSetupLogsFromGameHistory(t *testing.T) {
	rt, actor, _, _ := inlineTestPlacement(t, "servers:read")
	r := contentRouter(rt, actor)
	MountFleet(r, rt.Registry, rt.Store)
	check := func(history, setup bool) {
		t.Helper()
		rr := do(t, r, http.MethodGet, versionBase+"/access", nil)
		var reply struct {
			Actions []string `json:"availableActions"`
			Setup   *bool    `json:"canViewSetupLogs"`
		}
		if rr.Code != http.StatusOK || json.Unmarshal(rr.Body.Bytes(), &reply) != nil ||
			reply.Setup == nil || *reply.Setup != setup || !slices.Contains(reply.Actions, "logs.live") ||
			slices.Contains(reply.Actions, "logs.history") != history {
			t.Fatalf("want live output, history=%t setup=%t, got %d %s", history, setup, rr.Code, rr.Body)
		}
	}

	// A read-only baseline includes setup output even without full settings.
	check(true, true)
	if err := blockContentAction(t.Context(), rt, actor.ID, "players.count"); err != nil {
		t.Fatal(err)
	}
	check(true, false)
	if err := blockContentAction(t.Context(), rt, actor.ID, "logs.history"); err != nil {
		t.Fatal(err)
	}
	check(false, false)
}
