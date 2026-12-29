//go:build e2e

package e2e

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// featureContentLoader is one loader entry of a template's custom version rule.
func featureContentLoader(name string) map[string]any {
	return map[string]any{
		"loader": name, "displayName": name,
		"env": []any{map[string]any{"name": "LOADER", "value": strings.ToUpper(name)}},
	}
}

func TestFeatureContent_VersionLoaderSwitch(t *testing.T) {
	t.Parallel()
	const ns = "gameplane-games"
	suffix := time.Now().UnixNano()
	tmpl, gs := fmt.Sprintf("e2e-content-loader-%d", suffix), fmt.Sprintf("e2e-content-loader-gs-%d", suffix%1_000_000)
	featureContentCreate(t, envInstance.Dyn.Resource(gameTemplateGVR), featureContentObject("GameTemplate", "", tmpl, map[string]any{
		"displayName": tmpl, "game": "busybox", "version": "1", "image": "busybox:1.36",
		"command": []any{"sh", "-c", "sleep 100000"},
		"ports": []any{
			map[string]any{"name": "noop", "containerPort": int64(12345), "advertise": true, "protocol": "TCP"},
		},
		"versions": []any{map[string]any{"id": "alpha", "displayName": "Alpha", "image": "busybox:1.36", "default": true, "loader": "forge"}},
		"customVersion": map[string]any{
			"displayName": "Custom version", "placeholder": "1.7.10",
			"pattern": `^[0-9]+\.[0-9]+(\.[0-9]+)?$`, "versionEnv": "GAME_VERSION",
			"loaders": []any{featureContentLoader("forge"), featureContentLoader("fabric")},
			"images":  []any{map[string]any{"image": "busybox:1.36"}},
		},
		"capabilities": map[string]any{"mods": map[string]any{"loaders": map[string]any{
			"forge":  map[string]any{"path": "mods"},
			"fabric": map[string]any{"path": "fabric-mods"},
		}}},
	}))
	servers := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns)
	featureContentCreate(t, servers, featureContentObject("GameServer", ns, gs, map[string]any{
		"templateRef":   map[string]any{"name": tmpl},
		"customVersion": map[string]any{"version": "1.7.10", "loader": "forge"},
	}))

	// running waits for the loader's pod and returns its mod claim.
	running := func(t *testing.T, loader, mount string) string {
		t.Helper()
		claim := ""
		envInstance.Eventually(t, 4*time.Minute, func() (bool, string) {
			ss, err := envInstance.K8s.AppsV1().StatefulSets(ns).Get(t.Context(), gs, metav1.GetOptions{})
			if err != nil {
				return false, err.Error()
			}
			_, env, c := gameContainerOf(ss)
			claim = c
			st := ss.Status
			if env["LOADER"] != strings.ToUpper(loader) || st.ObservedGeneration < ss.Generation ||
				st.CurrentRevision != st.UpdateRevision || st.ReadyReplicas != 1 {
				return false, fmt.Sprintf("loader=%s claim=%s ready=%d", env["LOADER"], c, st.ReadyReplicas)
			}
			for _, container := range ss.Spec.Template.Spec.Containers {
				for _, m := range container.VolumeMounts {
					if container.Name == "game" && strings.HasSuffix(m.MountPath, "/"+mount) {
						return c != "", "no mod claim"
					}
				}
			}
			return false, "game container has no mount for " + mount
		})
		return claim
	}
	switchTo := func(t *testing.T, loader string) {
		t.Helper()
		patch := fmt.Sprintf(`{"spec":{"customVersion":{"version":"1.7.10","loader":%q}}}`, loader)
		if _, err := servers.Patch(t.Context(), gs, types.MergePatchType, []byte(patch), metav1.PatchOptions{}); err != nil {
			t.Fatalf("switch to %s: %v", loader, err)
		}
	}
	read := func(t *testing.T, path string) string {
		t.Helper()
		featureContentGamePodReady(t, gs)
		out, err := envInstance.KubectlExec(t, ns, "pod/"+gs+"-0", "sh", "-c", "ls "+path)
		if err != nil {
			t.Fatalf("ls %s: %v %s", path, err, out)
		}
		return out
	}

	t.Run("switching the loader keeps a separate mods volume per loader", func(t *testing.T) {
		forge := running(t, "forge", "mods")
		if out, err := envInstance.KubectlExec(t, ns, "pod/"+gs+"-0", "touch", "/data/mods/forge-only.jar"); err != nil {
			t.Fatalf("add forge mod: %v %s", err, out)
		}
		switchTo(t, "fabric")
		fabric := running(t, "fabric", "fabric-mods")
		if fabric == forge {
			t.Fatalf("fabric shares the forge mod claim %s", forge)
		}
		if out := read(t, "/data/fabric-mods"); strings.Contains(out, "forge-only.jar") {
			t.Fatalf("the forge mod shows up under fabric: %s", out)
		}
		switchTo(t, "forge")
		if again := running(t, "forge", "mods"); again != forge {
			t.Fatalf("back on forge the claim is %s, want %s", again, forge)
		}
		if out := read(t, "/data/mods"); !strings.Contains(out, "forge-only.jar") {
			t.Fatalf("the forge mod is gone after switching back: %s", out)
		}
	})
}

func TestFeatureContent_ActionInputValidation(t *testing.T) {
	t.Parallel()
	const ns = "gameplane-games"
	suffix := time.Now().UnixNano()
	tmpl, gs := fmt.Sprintf("e2e-content-action-%d", suffix), fmt.Sprintf("e2e-content-action-gs-%d", suffix%1_000_000)
	// Quick actions run only on a template a Module installed.
	featureModuleTemplate(t, tmpl, map[string]any{
		"command": []any{"sh"}, "consoleMode": "pty",
		"capabilities": map[string]any{"actions": []any{map[string]any{
			"id": "mark", "displayName": "Mark", "transport": "stdin",
			"command": "echo ran-{{.Params.word}}-{{.Params.count}}-{{.Params.mode}} >> /data/actions.log",
			"params": []any{
				map[string]any{"name": "word", "type": "string", "required": true},
				map[string]any{"name": "count", "type": "int", "default": "1"},
				map[string]any{"name": "mode", "type": "enum", "enum": []any{"day", "night"}, "default": "day"},
			},
		}}},
	})
	applyBusyboxGameServer(t, ns, gs, tmpl)
	featureContentGamePodReady(t, gs)
	admin := featureAdmin(t)
	run := func(t *testing.T, body map[string]any) (int, string) {
		t.Helper()
		resp, data, err := admin.Post("/servers/"+gs+"/actions/run", body)
		if err != nil {
			t.Fatalf("run action: %v", err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode, string(data)
	}

	t.Run("the API rejects invalid and missing action inputs", func(t *testing.T) {
		// Refused until the operator has recorded the action of this server.
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			status, body := run(t, map[string]any{"id": "mark", "params": map[string]string{"word": "first"}})
			return status == http.StatusOK, fmt.Sprintf("first run: %d %s", status, body)
		})
		for name, params := range map[string]map[string]string{
			"missing required":   {},
			"empty required":     {"word": ""},
			"not an integer":     {"word": "rejected", "count": "many"},
			"not an enum option": {"word": "rejected", "mode": "dusk"},
			"control character":  {"word": "rejected\nreboot"},
		} {
			if status, body := run(t, map[string]any{"id": "mark", "params": params}); status != http.StatusBadRequest {
				t.Errorf("%s: status=%d want 400: %s", name, status, body)
			}
		}
		if status, body := run(t, map[string]any{"id": "no-such-action"}); status != http.StatusNotFound {
			t.Errorf("undeclared action: status=%d want 404: %s", status, body)
		}
		if status, body := run(t, map[string]any{"id": "mark", "params": map[string]string{"word": "ok", "mode": "night"}}); status != http.StatusOK {
			t.Fatalf("valid inputs: status=%d want 200: %s", status, body)
		}
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			out, err := envInstance.KubectlExec(t, ns, "pod/"+gs+"-0", "cat", "/data/actions.log")
			if strings.Contains(out, "rejected") {
				t.Fatalf("a rejected action reached the game: %s", out)
			}
			return err == nil && strings.Contains(out, "ran-ok-1-night"), fmt.Sprintf("actions.log: %v %s", err, out)
		})
	})
}
