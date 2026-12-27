//go:build e2e

package e2e

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// TestModuleSourceUpload is the kubectl-apply-parity check for the
// upload source type: a labeled ConfigMap holding bundle files —
// whether written by the API's upload endpoint or applied by hand —
// must index into an upload-type ModuleSource and install exactly like
// a registry module. No extra infrastructure (registry, oras job) is
// needed.
func TestModuleSourceUpload(t *testing.T) {
	t.Parallel()
	installUploadedPTYModule(t)
}

// Each test owns an independent upload. The fixed reader treats input as data
// and emits a marker absent from the command, so a TTY echo cannot pass.
func installUploadedPTYModule(t *testing.T) (string, string) {
	t.Helper()
	ctx := t.Context()
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	sourceName := "e2e-upload-source-" + suffix
	moduleName := "e2e-upload-game-" + suffix
	cmName := "e2e-upload-bundle-" + suffix
	marker := "players-reply-" + suffix

	// 1. The upload-type source (the chart also ships one named
	// "uploads"; this test brings its own to stay self-contained).
	src := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "ModuleSource",
		"metadata":   map[string]any{"name": sourceName},
		"spec": map[string]any{
			"type":            "upload",
			"refreshInterval": "10m",
		},
	}}
	sources := envInstance.Dyn.Resource(moduleSourceGVR)
	createdSource, err := sources.Create(ctx, src, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("create modulesource: %v", err)
	}
	cleanupCreatedCR(ctx, t, sources, sourceName, createdSource.GetUID())

	// 2. Hand-apply the bundle ConfigMap, exactly as the API's upload
	// endpoint would write it.
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      cmName,
			Namespace: credentialsNS,
			Labels:    map[string]string{"gameplane.local/module-upload": "true"},
		},
		BinaryData: map[string][]byte{
			"module.yaml": []byte("apiVersion: gameplane.local/module/v1\n" +
				"name: " + moduleName + "\n" +
				"displayName: E2E Upload Game\n" +
				"version: 0.1.0\n" +
				"game: busybox\n" +
				"summary: upload e2e fixture\n"),
			"template.yaml": []byte("apiVersion: gameplane.local/v1alpha1\n" +
				"kind: GameTemplate\n" +
				"spec:\n" +
				"  displayName: E2E Upload Game\n" +
				"  game: busybox\n" +
				"  version: 0.1.0\n" +
				"  image: busybox:1.36\n" +
				"  command:\n" +
				"    - sh\n" +
				"    - -c\n" +
				"    - |\n" +
				"      while IFS= read -r line; do\n" +
				"        case \"$line\" in\n" +
				"          Players) echo " + marker + " ;;\n" +
				"          Save) echo saved-" + marker + " ;;\n" +
				"          Day) echo day-" + marker + " ;;\n" +
				"        esac\n" +
				"      done\n" +
				"  consoleMode: pty\n" +
				"  capabilities:\n" +
				"    actions:\n" +
				"      - { id: list-players, displayName: List players, transport: stdin, command: Players }\n" +
				"      - { id: save-world, displayName: Save world, transport: stdin, command: Save }\n" +
				"      - { id: set-day, displayName: Set day, transport: stdin, command: Day }\n" +
				"  ports:\n" +
				"    - { name: game, containerPort: 7777, protocol: TCP, advertise: true }\n"),
		},
	}
	createdCM, err := envInstance.K8s.CoreV1().ConfigMaps(credentialsNS).Create(ctx, cm, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("create bundle configmap: %v", err)
	}
	configMaps := envInstance.Dyn.Resource(corev1.SchemeGroupVersion.WithResource("configmaps")).Namespace(credentialsNS)
	cleanupCreatedCR(ctx, t, configMaps, cmName, createdCM.UID)

	// 3. The watch-driven index should pick the bundle up well before
	// the refresh interval.
	envInstance.Eventually(t, 90*time.Second, func() (bool, string) {
		got, err := envInstance.Dyn.Resource(moduleSourceGVR).
			Get(ctx, sourceName, metav1.GetOptions{})
		if err != nil {
			return false, "get modulesource: " + err.Error()
		}
		modules, _, _ := unstructured.NestedSlice(got.Object, "status", "modules")
		for _, raw := range modules {
			m, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if m["name"] == moduleName {
				if m["latestVersion"] != "0.1.0" {
					return false, "latestVersion=" + asString(m["latestVersion"])
				}
				if d, _ := m["digest"].(string); d == "" {
					return false, "digest empty"
				}
				return true, ""
			}
		}
		return false, "module not in catalog yet"
	})

	// 4. Install it and confirm the GameTemplate materializes with the
	// bundle's spec.
	mod := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "Module",
		"metadata":   map[string]any{"name": moduleName},
		"spec": map[string]any{
			"source": map[string]any{"name": sourceName},
			"name":   moduleName,
		},
	}}
	modules := envInstance.Dyn.Resource(moduleGVR)
	createdModule, err := modules.Create(ctx, mod, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("create module: %v", err)
	}
	cleanupCreatedCR(ctx, t, modules, moduleName, createdModule.GetUID())

	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		got, err := envInstance.Dyn.Resource(moduleGVR).
			Get(ctx, moduleName, metav1.GetOptions{})
		if err != nil {
			return false, "get module: " + err.Error()
		}
		phase, _, _ := unstructured.NestedString(got.Object, "status", "phase")
		if phase != "Ready" {
			lastErr, _, _ := unstructured.NestedString(got.Object, "status", "lastError")
			return false, "module phase=" + phase + " lastError=" + lastErr
		}
		return true, ""
	})

	tmpl, err := envInstance.Dyn.Resource(gameTemplateGVR).
		Get(ctx, moduleName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get materialized template: %v", err)
	}
	image, _, _ := unstructured.NestedString(tmpl.Object, "spec", "image")
	if image != "busybox:1.36" {
		t.Errorf("template.spec.image=%q want busybox:1.36", image)
	}
	// Module installation decodes the YAML into a typed GamePort before
	// the API server sees it. Check the port needed by the game Service
	// here so a missing advertisement fails before we wait for a pod.
	ports, _, err := unstructured.NestedSlice(tmpl.Object, "spec", "ports")
	if err != nil || len(ports) != 1 {
		t.Fatalf("expected one uploaded game port, got %v: %v", ports, err)
	}
	port, ok := ports[0].(map[string]any)
	if !ok || port["name"] != "game" || port["containerPort"] != int64(7777) || port["protocol"] != "TCP" || port["advertise"] != true {
		t.Fatalf("expected an advertised game port on TCP 7777, got %v", ports[0])
	}
	labels := tmpl.GetLabels()
	if labels["gameplane.local/managed-by"] != "Module" {
		t.Errorf("template missing managed-by=Module label, got %q", labels["gameplane.local/managed-by"])
	}
	digest := tmpl.GetAnnotations()["gameplane.local/module-digest"]
	if digest == "" {
		t.Error("template missing module-digest annotation")
	}
	if owner := metav1.GetControllerOf(tmpl); owner == nil || owner.Kind != "Module" || owner.UID != createdModule.GetUID() {
		t.Fatal("uploaded template is not controlled by the installed Module")
	}
	return moduleName, marker
}

func startUploadedPTYServer(t *testing.T, ns string) (tmpl, server, uid, marker string) {
	t.Helper()
	tmpl, marker = installUploadedPTYModule(t)
	server = tmpl + "-pty"
	applyBusyboxGameServer(t, ns, server, tmpl)
	gs, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns).Get(t.Context(), server, metav1.GetOptions{})
	if err != nil || gs.GetUID() == "" {
		t.Fatalf("get uploaded PTY server UID: %v", err)
	}
	waitForAccessTemplate(t, ns, server, tmpl, gs.GetUID())
	waitGameContainerReady(t, ns, server+"-0", 3*time.Minute)
	return tmpl, server, string(gs.GetUID()), marker
}

func checkUploadedPTYShortcut(t *testing.T, admin *APIClient, ns string) {
	t.Helper()
	_, server, uid, marker := startUploadedPTYServer(t, ns)
	selected := *admin
	selected.serverUID = uid
	path := "/servers/" + server + "/actions/run?cluster=local&namespace=" + ns
	raw := checkedWorkloadRequest(t, &selected, http.MethodPost, path, map[string]string{"id": "list-players"}, http.StatusOK)
	var reply struct {
		OK  bool   `json:"ok"`
		Raw string `json:"raw"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil || !reply.OK || !slices.Contains(strings.Fields(reply.Raw), marker) {
		t.Fatalf("expected the uploaded game's reply to Players, got ok=%t and %d output bytes (%v)", reply.OK, len(reply.Raw), err)
	}
}

// Other tests can advance the shared policy revision during a review. Only
// the explicit stale receipt allows another preview of the same pinned choice.
func changeUploadedPTYPublication(t *testing.T, admin *APIClient, path, query string, change map[string]any) {
	t.Helper()
	var stale string
	envInstance.Eventually(t, time.Minute, func() (bool, string) {
		token := workloadPreviewToken(t, admin, path+"/preview"+query, change)
		if token == stale {
			t.Fatal("template preview repeated a rejected receipt")
		}
		body := maps.Clone(change)
		body["preview"] = token
		resp, data, err := admin.Do(http.MethodPut, path+query, body)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusConflict && strings.TrimSpace(string(data)) == "access changed or is still referenced" {
			stale = token
			return false, "template access changed during review"
		}
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("template %s returned %d: %s", change["operation"], resp.StatusCode, data)
		}
		return true, ""
	})
}

func checkUploadedPTYDelegation(t *testing.T, admin, member *APIClient, subject int64, ns string) {
	t.Helper()
	tmpl, server, uid, marker := startUploadedPTYServer(t, ns)
	selectedAdmin, selectedMember := *admin, *member
	selectedAdmin.serverUID, selectedMember.serverUID = uid, uid
	scope := url.Values{"cluster": {"local"}, "namespace": {ns}}
	runPath := "/servers/" + server + "/actions/run?" + scope.Encode()
	run := func(id string, want int) []byte {
		t.Helper()
		return checkedWorkloadRequest(t, &selectedMember, http.MethodPost, runPath, map[string]string{"id": id}, want)
	}

	path := "/access/templates/" + tmpl
	scope.Set("server", server)
	scope.Set("expectedServerUid", uid)
	data := checkedWorkloadRequest(t, &selectedAdmin, http.MethodGet, path+"?"+scope.Encode(), nil, http.StatusOK)
	var review struct {
		ServerUID, TemplateUID string
		Candidate              struct {
			Identity     string
			QuickActions []struct {
				ID, Action, Definition string
				Selector               struct{ ActionID string }
			}
		}
	}
	if err := json.Unmarshal(data, &review); err != nil || review.ServerUID != uid || review.TemplateUID == "" || review.Candidate.Identity == "" {
		t.Fatalf("missing or mismatched installed template for server %s: %v", uid, err)
	}
	const permission = "quick:save-world"
	definitions := map[string]string{}
	for _, action := range review.Candidate.QuickActions {
		if action.Action != "actions.run" || action.ID != "quick:"+action.Selector.ActionID || action.Definition == "" {
			t.Fatalf("invalid uploaded action approval candidate %q", action.ID)
		}
		definitions[action.ID] = action.Definition
	}
	if len(review.Candidate.QuickActions) != 2 || definitions[permission] == "" || definitions["quick:set-day"] == "" {
		t.Fatal("only Save and Day should be individually delegable")
	}
	scope.Set("expectedTemplateUid", review.TemplateUID)
	query := "?" + scope.Encode()
	view := map[string]any{"action": "server.view"}
	changeDirectMember(t, &selectedAdmin, server, ns, subject, "invite", nil, view)
	run("save-world", http.StatusForbidden)
	changeUploadedPTYPublication(t, &selectedAdmin, path, query, map[string]any{"operation": "publish-permission", "id": permission})
	defer func() {
		changeUploadedPTYPublication(t, &selectedAdmin, path, query, map[string]any{"operation": "withdraw"})
		run("save-world", http.StatusForbidden)
	}()
	run("save-world", http.StatusForbidden)

	save := map[string]any{"action": "actions.run", "templatePermission": map[string]string{
		"id": permission, "template": review.Candidate.Identity, "definition": definitions[permission],
	}}
	changeDirectMember(t, &selectedAdmin, server, ns, subject, "edit", nil, view, save)
	run("set-day", http.StatusForbidden)
	run("list-players", http.StatusForbidden)
	var reply map[string]any
	if err := json.Unmarshal(run("save-world", http.StatusOK), &reply); err != nil || len(reply) != 1 || reply["ok"] != true {
		t.Fatalf("delegated command should return only an acknowledgement: %v", err)
	}

	// Inspect game output independently of the member's API response. A
	// terminal echo contains none of these tokens, and only Save may arrive.
	envInstance.Eventually(t, 30*time.Second, func() (bool, string) {
		logs, err := envInstance.K8s.CoreV1().Pods(ns).GetLogs(server+"-0", &corev1.PodLogOptions{Container: "game"}).DoRaw(t.Context())
		if err != nil {
			return false, "read uploaded game logs: " + err.Error()
		}
		saves := 0
		for _, word := range strings.Fields(string(logs)) {
			switch word {
			case "saved-" + marker:
				saves++
			case marker, "day-" + marker:
				t.Fatal("a forbidden command reached the uploaded game")
			}
		}
		if saves > 1 {
			t.Fatal("the uploaded game received Save more than once")
		}
		return saves == 1, "waiting for the uploaded game to acknowledge Save"
	})
}
