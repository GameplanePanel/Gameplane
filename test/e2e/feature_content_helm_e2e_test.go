//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// TestFeatureContent_HelmOptions turns on every non-default value the area
// needs in one upgrade. Not parallel: it changes the release.
func TestFeatureContent_HelmOptions(t *testing.T) {
	const module = "e2e-content-local"
	ensureResticRepo(t)

	// Before featureHelm, so these are removed after the rollback.
	featureContentConfigMap(t, "e2e-content-local-bundle", featureContentBundle(module))
	featureContentApply(t, "local.yaml")
	envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
		job, err := envInstance.K8s.BatchV1().Jobs("gameplane-system").Get(t.Context(), "e2e-content-local-fill", metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		return job.Status.Succeeded > 0, "local module volume not filled"
	})

	featureHelm(t,
		"--set", "operator.backupJobBackoffLimit=4",
		"--set", "operator.backupJobActiveDeadlineSeconds=1234",
		// So the backup that cannot start fails within the test.
		"--set", "operator.backupPreparationTimeout=3m",
		"--set", "operator.configInitImage=busybox:1.36",
		"--set", "operator.resticImage=restic/restic:0.18.1",
		"--set", "operator.localModules.enabled=true",
		"--set", "operator.localModules.existingClaim=e2e-content-local",
		"--set", "defaultModuleSource.enabled=true",
	)
	featureAddon(t, "gameplane-mcp-server", "")
	// The chart keeps its ModuleSources on rollback.
	t.Cleanup(func() { featureContentDelete(t, envInstance.Dyn.Resource(moduleSourceGVR), "default") })

	t.Run("job limits and restic image reach backup and restore Jobs", func(t *testing.T) {
		t.Parallel()
		backup, restore := featureContentRoundTrip(t, "e2e-content-limits", "e2e-restic-creds")
		for _, owner := range []struct{ kind, name string }{{"Backup", backup}, {"Restore", restore}} {
			job := featureContentOwnedJob(t, owner.kind, owner.name)
			if l := job.Spec.BackoffLimit; l == nil || *l != 4 {
				t.Errorf("%s Job backoffLimit=%v want 4", owner.kind, l)
			}
			if d := job.Spec.ActiveDeadlineSeconds; d == nil || *d != 1234 {
				t.Errorf("%s Job activeDeadlineSeconds=%v want 1234", owner.kind, d)
			}
			for _, c := range job.Spec.Template.Spec.Containers {
				if c.Name == "restic" && c.Image != "restic/restic:0.18.1" {
					t.Errorf("%s Job image=%q, want the override", owner.kind, c.Image)
				}
			}
		}
	})

	t.Run("a backup of a missing data volume fails", func(t *testing.T) {
		t.Parallel()
		featureContentBackupWithoutVolume(t)
	})

	t.Run("config-init uses the overridden image", func(t *testing.T) {
		t.Parallel()
		featureContentConfigInit(t, "busybox:1.36")
	})

	t.Run("a module is indexed from a directory mounted into the operator", func(t *testing.T) {
		t.Parallel()
		const source = "e2e-content-local-source"
		featureContentSource(t, source, map[string]any{"type": "local", "local": map[string]any{}})
		featureContentIndexed(t, source, module)
		featureContentInstall(t, module, source, module, "busybox:1.36")
	})

	t.Run("the default ModuleSource lists every official module", func(t *testing.T) {
		t.Parallel()
		_, want := featureContentModules(t)
		var got []string
		envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
			src, err := envInstance.Dyn.Resource(moduleSourceGVR).Get(t.Context(), "default", metav1.GetOptions{})
			if err != nil {
				return false, err.Error()
			}
			modules, _, _ := unstructured.NestedSlice(src.Object, "spec", "oci", "modules")
			got = nil
			for _, m := range modules {
				if entry, ok := m.(map[string]any); ok {
					got = append(got, asString(entry["name"]))
				}
			}
			return true, ""
		})
		slices.Sort(got)
		slices.Sort(want)
		if len(got) != 35 || !slices.Equal(got, want) {
			t.Errorf("default source lists %d modules %v, want the 35 official ones %v", len(got), got, want)
		}
	})

	t.Run("MCP get_pod_logs list_events and propose_fix read without writing", func(t *testing.T) {
		t.Parallel()
		featureContentMCPReads(t)
	})
}

// featureContentBackupWithoutVolume backs up a server whose claim can never
// get a volume.
func featureContentBackupWithoutVolume(t *testing.T) {
	t.Helper()
	const ns = "gameplane-games"
	suffix := time.Now().UnixNano()
	tmpl, gs := fmt.Sprintf("e2e-content-novol-%d", suffix), fmt.Sprintf("e2e-content-novol-gs-%d", suffix%1_000_000)
	applyBusyboxTemplate(t, tmpl)
	servers := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns)
	featureContentCreate(t, servers, featureContentObject("GameServer", ns, gs, map[string]any{
		"templateRef": map[string]any{"name": tmpl},
		"storage":     map[string]any{"storageClassName": "e2e-content-no-such-class"},
	}))
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		_, err := envInstance.K8s.AppsV1().StatefulSets(ns).Get(t.Context(), gs, metav1.GetOptions{})
		return err == nil, fmt.Sprintf("statefulset: %v", err)
	})
	backups := envInstance.Dyn.Resource(backupGVR).Namespace(ns)
	featureContentCreate(t, backups, featureContentObject("Backup", ns, gs+"-bk", map[string]any{
		"serverRef": map[string]any{"name": gs},
		"repoRef":   map[string]any{"name": "e2e-restic-creds", "key": "repo"},
		"strategy":  "restic-snapshot",
		"quiesce":   false,
	}))
	got := featureContentWaitStatus(t, backups, gs+"-bk", "phase", "Failed", 7*time.Minute)
	if msg, _, _ := unstructured.NestedString(got.Object, "status", "message"); !strings.Contains(msg, gs+"-data") {
		t.Errorf("Failed backup does not name the volume: %q", msg)
	}
	if id, _, _ := unstructured.NestedString(got.Object, "status", "snapshotID"); id != "" {
		t.Errorf("Failed backup records snapshot %s", id)
	}
	claim, err := envInstance.K8s.CoreV1().PersistentVolumeClaims(ns).Get(t.Context(), gs+"-data", metav1.GetOptions{})
	if err == nil && claim.Spec.VolumeName != "" {
		t.Fatalf("claim %s got volume %s, the test needs it to have none", claim.Name, claim.Spec.VolumeName)
	}
}

// featureContentOwnedJob returns the Job a Backup or Restore controls.
func featureContentOwnedJob(t *testing.T, kind, name string) *batchv1.Job {
	t.Helper()
	jobs, err := envInstance.K8s.BatchV1().Jobs("gameplane-games").List(t.Context(), metav1.ListOptions{})
	if err != nil {
		t.Fatalf("list jobs: %v", err)
	}
	for i := range jobs.Items {
		if o := metav1.GetControllerOf(&jobs.Items[i]); o != nil && o.Kind == kind && o.Name == name {
			return &jobs.Items[i]
		}
	}
	t.Fatalf("no Job controlled by %s %s", kind, name)
	return nil
}

// featureContentConfigInit starts a server with a rendered config file.
func featureContentConfigInit(t *testing.T, image string) {
	t.Helper()
	const ns = "gameplane-games"
	suffix := time.Now().UnixNano()
	tmpl, gs := fmt.Sprintf("e2e-content-init-%d", suffix), fmt.Sprintf("e2e-content-init-gs-%d", suffix%1_000_000)
	featureContentCreate(t, envInstance.Dyn.Resource(gameTemplateGVR), featureContentObject("GameTemplate", "", tmpl, map[string]any{
		"displayName": tmpl, "game": "busybox", "version": "1", "image": "busybox:1.36",
		"command": []any{"sh", "-c", "sleep 100000"},
		"ports": []any{
			map[string]any{"name": "noop", "containerPort": int64(12345), "advertise": true, "protocol": "TCP"},
		},
		"configFiles": []any{map[string]any{"path": "e2e.cfg", "template": "rendered-by-config-init\n"}},
	}))
	applyBusyboxGameServer(t, ns, gs, tmpl)
	featureContentGamePodReady(t, gs)
	ss, err := envInstance.K8s.AppsV1().StatefulSets(ns).Get(t.Context(), gs, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range ss.Spec.Template.Spec.InitContainers {
		if c.Name == "config-init" {
			found = true
			if c.Image != image {
				t.Errorf("config-init image=%q want %q", c.Image, image)
			}
		}
	}
	if !found {
		t.Fatalf("no config-init container: %+v", ss.Spec.Template.Spec.InitContainers)
	}
	if out, err := envInstance.KubectlExec(t, ns, "pod/"+gs+"-0", "cat", "/data/e2e.cfg"); err != nil || !strings.Contains(out, "rendered-by-config-init") {
		t.Fatalf("rendered file: %v %s", err, out)
	}
}

func featureContentMCPReads(t *testing.T) {
	t.Helper()
	const ns = "gameplane-games"
	suffix := time.Now().UnixNano()
	tmpl, gs := fmt.Sprintf("e2e-content-mcp-%d", suffix), fmt.Sprintf("e2e-content-mcp-gs-%d", suffix%1_000_000)
	marker := fmt.Sprintf("mcp-log-marker-%d", suffix)
	featureContentCreate(t, envInstance.Dyn.Resource(gameTemplateGVR), featureContentObject("GameTemplate", "", tmpl, map[string]any{
		"displayName": tmpl, "game": "busybox", "version": "1", "image": "busybox:1.36",
		"command": []any{"sh", "-c", "echo " + marker + "; sleep 100000"},
		"ports": []any{
			map[string]any{"name": "noop", "containerPort": int64(12345), "advertise": true, "protocol": "TCP"},
		},
	}))
	applyBusyboxGameServer(t, ns, gs, tmpl)
	featureContentGamePodReady(t, gs)
	featureContentDeploymentReady(t, "gameplane-mcp-server")

	generations := func() string {
		server, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns).Get(t.Context(), gs, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		ss, err := envInstance.K8s.AppsV1().StatefulSets(ns).Get(t.Context(), gs, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		pod, err := envInstance.K8s.CoreV1().Pods(ns).Get(t.Context(), gs+"-0", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%d/%d/%s", server.GetGeneration(), ss.Generation, pod.UID)
	}
	before := generations()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	m := ocStartMCP(ctx, t)
	defer m.close()
	m.call(t, 1, "initialize", map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "gameplane-e2e", "version": "1"},
	})
	m.notify(t, "notifications/initialized")
	for i, tc := range []struct {
		tool string
		args map[string]any
		want []string
	}{
		{"get_pod_logs", map[string]any{"namespace": ns, "pod": gs + "-0", "container": "game"}, []string{marker}},
		{"list_events", map[string]any{"namespace": ns, "fieldSelector": "involvedObject.name=" + gs + "-0"}, []string{"Scheduled", gs}},
		{"propose_fix", map[string]any{"kind": "GameServer", "namespace": ns, "name": gs, "symptom": "server stuck in Pending"}, []string{gs, "read-only"}},
	} {
		res := m.call(t, i+2, "tools/call", map[string]any{"name": tc.tool, "arguments": tc.args})
		text := ocTextOf(res)
		if isErr, _ := res["isError"].(bool); isErr {
			t.Errorf("%s: %s", tc.tool, text)
			continue
		}
		for _, want := range tc.want {
			if !strings.Contains(text, want) {
				t.Errorf("%s: %q not in %s", tc.tool, want, ocTail(text, 2000))
			}
		}
	}
	if after := generations(); after != before {
		t.Errorf("objects changed across the MCP calls: %s then %s", before, after)
	}
}

// TestFeatureContent_HelmDashboard serves the dashboard from the release.
// Not parallel: it changes the release.
func TestFeatureContent_HelmDashboard(t *testing.T) {
	featureHelm(t, "--set", "web.enabled=true")
	port, stop := envInstance.PortForward(t, "gameplane-system", "svc/gameplane-web", 80)
	t.Cleanup(stop)
	get := func(t *testing.T, path, accept string) (int, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Accept", accept)
		resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, string(body)
	}

	t.Run("one release serves the dashboard and proxies the API", func(t *testing.T) {
		if status, body := get(t, "/", "text/html"); status != http.StatusOK || !strings.Contains(body, `<div id="root">`) {
			t.Errorf("GET /: status=%d, want the dashboard shell: %s", status, ocTail(body, 500))
		}
		if status, body := get(t, "/auth/locale", "application/json"); status != http.StatusOK || !strings.HasPrefix(body, "{") {
			t.Errorf("GET /auth/locale through the dashboard: status=%d body=%s", status, ocTail(body, 500))
		}
	})
}
