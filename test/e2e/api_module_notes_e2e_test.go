//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

const (
	notesModule   = "e2e-notes"
	notesSource   = "e2e-notes-source"
	notesFollows  = "e2e-notes-follows"
	notesPinned   = "e2e-notes-pinned"
	notesServer   = "e2e-notes-server"
	notesServerNS = "gameplane-games"
)

// notesRelease, notesUpdate and notesNotice are the parts of the API answers
// that this test reads.
type notesRelease struct {
	Version   string `json:"version"`
	Important bool   `json:"important"`
	Notes     string `json:"notes"`
}

type notesUpdate struct {
	TargetVersion        string         `json:"targetVersion"`
	Held                 bool           `json:"held"`
	RequiresConfirmation bool           `json:"requiresConfirmation"`
	NotesFingerprint     string         `json:"notesFingerprint"`
	Releases             []notesRelease `json:"releases"`
	Servers              struct {
		Items []struct {
			Name   string `json:"name"`
			Effect string `json:"effect"`
		} `json:"items"`
	} `json:"servers"`
}

type notesNotice struct {
	RunsVersion     string         `json:"runsVersion"`
	Done            []notesRelease `json:"done"`
	Ahead           []notesRelease `json:"ahead"`
	NotesUnreadable bool           `json:"notesUnreadable"`
}

// TestAPI_ModuleReleaseNotes covers spec 059 end to end. One module is installed
// twice from one source: once following the newest version, once pinned. Notes
// that arrive without a version change restart nothing. The following copy takes
// an ordinary update by itself and waits before an important one. The API
// refuses to move the pinned copy across the important note until that note is
// confirmed. A server of the following copy shows the note before the update,
// after it, and no longer once it is dismissed.
//
// Budget: one e2e-admin login. It runs on the primary cluster.
func TestAPI_ModuleReleaseNotes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	// Shares the fixed-name registry with the other tests that push.
	ociPushMu.Lock()
	defer ociPushMu.Unlock()

	envInstance.ApplyYAML(t, "oci-registry.yaml")
	envInstance.Eventually(t, 90*time.Second, func() (bool, string) {
		dep, err := envInstance.K8s.AppsV1().Deployments("gameplane-system").Get(ctx, "gameplane-test-registry", metav1.GetOptions{})
		if err != nil {
			return false, "get registry deploy: " + err.Error()
		}
		return dep.Status.ReadyReplicas >= 1, "registry not ready yet"
	})

	first := "  - version: 1.0.0\n    notes: First version.\n"
	second := "  - version: 1.1.0\n    notes: More players fit.\n" + first
	third := "  - version: 2.0.0\n    important: true\n    notes: Copy the world before you update.\n" + second

	pushNotesBundle(t, "1.0.0", "")
	applyNotesResource(t, "ModuleSource", notesSource, map[string]any{
		"type": "oci",
		"oci": map[string]any{
			"url":      "gameplane-test-registry.gameplane-system.svc:5000",
			"insecure": true,
			"modules":  []any{map[string]any{"name": notesModule}},
		},
		"refreshInterval": "60m",
	})
	waitNotesOffer(t, "1.0.0", "None")
	applyNotesResource(t, "Module", notesFollows, map[string]any{"source": map[string]any{"name": notesSource}, "name": notesModule})
	applyNotesResource(t, "Module", notesPinned, map[string]any{"source": map[string]any{"name": notesSource}, "name": notesModule, "version": "1.0.0"})
	waitNotesModule(t, notesFollows, "1.0.0", "")
	waitNotesModule(t, notesPinned, "1.0.0", "")

	applyBusyboxGameServer(t, notesServerNS, notesServer, notesFollows)
	var pod types.UID
	envInstance.Eventually(t, 4*time.Minute, func() (bool, string) {
		p, err := envInstance.K8s.CoreV1().Pods(notesServerNS).Get(ctx, notesServer+"-0", metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		pod = p.UID
		return p.Status.Phase == corev1.PodRunning, "pod phase " + string(p.Status.Phase)
	})
	envInstance.Eventually(t, time.Minute, func() (bool, string) {
		gs, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(notesServerNS).Get(ctx, notesServer, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		runs := gs.GetAnnotations()["gameplane.local/module-version"]
		return runs == "1.0.0", "recorded module version " + runs
	})

	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	admin := envInstance.APIClient(t, adminUsername, adminPassword)
	defer admin.Close()

	t.Log("the same version gains its notes")
	before := notesModuleStatus(t, notesFollows, "appliedDigest")
	pushNotesBundle(t, "1.0.0", first)
	refreshNotesSource(t, "61m")
	waitNotesOffer(t, "1.0.0", "Available")
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		now := notesModuleStatus(t, notesFollows, "appliedDigest")
		return now != before && notesModuleStatus(t, notesFollows, "phase") == "Ready", "still on bundle " + now
	})
	envInstance.Consistently(t, 20*time.Second, 2*time.Second, func() (bool, string) {
		p, err := envInstance.K8s.CoreV1().Pods(notesServerNS).Get(ctx, notesServer+"-0", metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		return p.UID == pod && p.DeletionTimestamp == nil, "notes alone restarted the server"
	})

	t.Log("an ordinary update is taken, an important one waits")
	pushNotesBundle(t, "1.1.0", second)
	refreshNotesSource(t, "62m")
	waitNotesModule(t, notesFollows, "1.1.0", "")
	pushNotesBundle(t, "2.0.0", third)
	refreshNotesSource(t, "63m")
	waitNotesModule(t, notesFollows, "1.1.0", "2.0.0")

	t.Log("the server shows the note before the update")
	envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
		got := getNotesNotice(t, admin)
		return got.RunsVersion == "1.1.0" && notesVersions(got.Ahead) == "2.0.0" && len(got.Done) == 0 && !got.NotesUnreadable,
			fmt.Sprintf("notice %+v", got)
	})

	t.Log("the pinned copy moves over the note only when it is confirmed")
	var window notesUpdate
	notesCall(t, admin, http.MethodGet, "/modules/"+notesPinned+"/update", nil, http.StatusOK, &window)
	if window.TargetVersion != "2.0.0" || !window.RequiresConfirmation || window.NotesFingerprint == "" || notesVersions(window.Releases) != "2.0.0,1.1.0" {
		t.Fatalf("update window = %+v", window)
	}
	refused := func(body any, code string) {
		t.Helper()
		var answer struct {
			Code   string      `json:"code"`
			Update notesUpdate `json:"update"`
		}
		notesCall(t, admin, http.MethodPost, "/modules/"+notesPinned+"/update", body, http.StatusConflict, &answer)
		if answer.Code != code || notesVersions(answer.Update.Releases) != "2.0.0,1.1.0" {
			t.Fatalf("refusal = %+v, want code %s with the notes", answer, code)
		}
	}
	confirm := func(fingerprint string) map[string]any {
		return map[string]any{"version": "2.0.0", "notesFingerprint": fingerprint}
	}
	refused(map[string]any{"version": "2.0.0"}, "module_update_confirmation_required")
	refused(map[string]any{"version": "2.0.0", "confirm": confirm("sha256:0")}, "module_notes_changed")
	waitNotesModule(t, notesPinned, "1.0.0", "")
	notesCall(t, admin, http.MethodPost, "/modules/"+notesPinned+"/update",
		map[string]any{"version": "2.0.0", "confirm": confirm(window.NotesFingerprint)}, http.StatusOK, nil)
	waitNotesModule(t, notesPinned, "2.0.0", "")

	t.Log("the following copy goes on once the note is confirmed")
	notesCall(t, admin, http.MethodGet, "/modules/"+notesFollows+"/update", nil, http.StatusOK, &window)
	if !window.Held || notesVersions(window.Releases) != "2.0.0" || len(window.Servers.Items) != 1 || window.Servers.Items[0].Name != notesServer {
		t.Fatalf("update window of the following copy = %+v", window)
	}
	notesCall(t, admin, http.MethodPost, "/modules/"+notesFollows+"/update",
		map[string]any{"confirm": confirm(window.NotesFingerprint)}, http.StatusOK, nil)
	waitNotesModule(t, notesFollows, "2.0.0", "")
	mod, err := envInstance.Dyn.Resource(moduleGVR).Get(ctx, notesFollows, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	version, _, _ := unstructured.NestedString(mod.Object, "spec", "version")
	accepted, _, _ := unstructured.NestedString(mod.Object, "spec", "acceptedVersion")
	if version != "" || accepted != "2.0.0" {
		t.Errorf("spec.version=%q acceptedVersion=%q, want a module that still follows", version, accepted)
	}

	t.Log("the server shows the note after the update until it is dismissed")
	envInstance.Eventually(t, 4*time.Minute, func() (bool, string) {
		got := getNotesNotice(t, admin)
		return got.RunsVersion == "2.0.0" && notesVersions(got.Done) == "2.0.0" && len(got.Ahead) == 0, fmt.Sprintf("notice %+v", got)
	})
	dismiss := "/servers/" + notesServer + "/module-notes/dismiss"
	notesCall(t, admin, http.MethodPost, dismiss, map[string]any{"version": "1.1.0"}, http.StatusConflict, nil)
	notesCall(t, admin, http.MethodPost, dismiss, map[string]any{"version": "2.0.0"}, http.StatusNoContent, nil)
	if got := getNotesNotice(t, admin); len(got.Done)+len(got.Ahead) != 0 {
		t.Errorf("notice after the dismissal = %+v", got)
	}

	t.Log("the notes stay readable")
	var history struct {
		Version  string         `json:"version"`
		Releases []notesRelease `json:"releases"`
	}
	notesCall(t, admin, http.MethodGet, "/modules/"+notesFollows+"/changelog", nil, http.StatusOK, &history)
	if history.Version != "2.0.0" || notesVersions(history.Releases) != "2.0.0,1.1.0,1.0.0" {
		t.Errorf("history = %+v", history)
	}
}

func notesVersions(releases []notesRelease) string {
	versions := make([]string, 0, len(releases))
	for _, r := range releases {
		versions = append(versions, r.Version)
	}
	return strings.Join(versions, ",")
}

// notesCall sends one API request, checks its status and decodes the answer.
func notesCall(t *testing.T, c *APIClient, method, path string, body any, want int, out any) {
	t.Helper()
	resp, data, err := c.Do(method, path, body)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != want {
		t.Fatalf("%s %s: status %d, want %d: %s", method, path, resp.StatusCode, want, data)
	}
	if out == nil {
		return
	}
	if err := json.Unmarshal(data, out); err != nil {
		t.Fatalf("%s %s: decode %v: %s", method, path, err, data)
	}
}

func getNotesNotice(t *testing.T, c *APIClient) notesNotice {
	t.Helper()
	var got notesNotice
	notesCall(t, c, http.MethodGet, "/servers/"+notesServer+"/module-notes", nil, http.StatusOK, &got)
	return got
}

func applyNotesResource(t *testing.T, kind, name string, spec map[string]any) {
	t.Helper()
	gvr := moduleGVR
	if kind == "ModuleSource" {
		gvr = moduleSourceGVR
	}
	applyBusyboxResource(t, envInstance.Dyn.Resource(gvr), &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1", "kind": kind, "metadata": map[string]any{"name": name}, "spec": spec,
	}})
}

// refreshNotesSource makes the operator read the source again at once: a changed
// spec is reconciled, the interval itself never passes during the test.
func refreshNotesSource(t *testing.T, interval string) {
	t.Helper()
	patch := []byte(`{"spec":{"refreshInterval":"` + interval + `"}}`)
	if _, err := envInstance.Dyn.Resource(moduleSourceGVR).
		Patch(context.Background(), notesSource, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
		t.Fatalf("refresh source: %v", err)
	}
}

func waitNotesOffer(t *testing.T, version, state string) {
	t.Helper()
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		src, err := envInstance.Dyn.Resource(moduleSourceGVR).Get(context.Background(), notesSource, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		modules, _, _ := unstructured.NestedSlice(src.Object, "status", "modules")
		return slices.ContainsFunc(modules, func(m any) bool {
			entry, ok := m.(map[string]any)
			return ok && entry["latestVersion"] == version && entry["changelogState"] == state
		}), fmt.Sprintf("source offers %v", modules)
	})
}

func notesModuleStatus(t *testing.T, name, field string) string {
	t.Helper()
	mod, err := envInstance.Dyn.Resource(moduleGVR).Get(context.Background(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get module %s: %v", name, err)
	}
	value, _, _ := unstructured.NestedString(mod.Object, "status", field)
	return value
}

// waitNotesModule waits until the Module is Ready on applied and the version
// held waits for a confirmation (none when held is empty).
func waitNotesModule(t *testing.T, name, applied, held string) {
	t.Helper()
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		mod, err := envInstance.Dyn.Resource(moduleGVR).Get(context.Background(), name, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		status, _, _ := unstructured.NestedMap(mod.Object, "status")
		waits, _, _ := unstructured.NestedString(status, "heldUpdate", "version")
		return status["phase"] == "Ready" && status["appliedVersion"] == applied && waits == held, fmt.Sprintf("module %s status %v", name, status)
	})
}

// pushNotesBundle pushes one version of the test module to the in-cluster
// registry, with releases as the entries of its changelog.yaml. Without releases
// the bundle has no such file. Pushing a version again moves its tag.
func pushNotesBundle(t *testing.T, version, releases string) {
	t.Helper()
	ctx := context.Background()
	const ns = "gameplane-system"
	files := map[string]string{
		"module.yaml": fmt.Sprintf(`apiVersion: gameplane.local/module/v1
name: %[1]s
displayName: E2E release notes
version: %[2]s
game: %[1]s
summary: Module with release notes
license: MIT
gameplaneMinVersion: 0.1.0
`, notesModule, version),
		"template.yaml": fmt.Sprintf(`apiVersion: gameplane.local/v1alpha1
kind: GameTemplate
metadata:
  name: %[1]s
  labels:
    gameplane.local/module: %[1]s
spec:
  displayName: E2E release notes
  game: %[1]s
  version: "%[2]s"
  image: busybox:1.36
  command: ["sh", "-c", "sleep 100000"]
  ports:
    - name: noop
      containerPort: 12345
      advertise: true
      protocol: TCP
`, notesModule, version),
	}
	args := []string{
		"push", "--plain-http", "--artifact-type=application/vnd.gameplane.module.v1+json",
		"gameplane-test-registry." + ns + ".svc:5000/" + notesModule + ":" + version,
		"module.yaml:application/vnd.gameplane.module.metadata.v1+yaml",
		"template.yaml:application/vnd.gameplane.module.template.v1+yaml",
	}
	if releases != "" {
		files["changelog.yaml"] = "apiVersion: gameplane.local/module-changelog/v1\nreleases:\n" + releases
		args = append(args, "changelog.yaml:application/vnd.gameplane.module.changelog.v1+yaml")
	}
	labels := map[string]string{"app.kubernetes.io/component": "e2e-fixture"}
	bundle, err := envInstance.K8s.CoreV1().ConfigMaps(ns).Create(ctx, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{GenerateName: "e2e-notes-bundle-", Labels: labels}, Data: files,
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("create bundle files: %v", err)
	}
	t.Cleanup(func() {
		_ = envInstance.K8s.CoreV1().ConfigMaps(ns).Delete(context.Background(), bundle.Name, metav1.DeleteOptions{})
	})
	retries := int32(4)
	job, err := envInstance.K8s.BatchV1().Jobs(ns).Create(ctx, &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{GenerateName: "e2e-notes-push-", Labels: labels},
		Spec: batchv1.JobSpec{BackoffLimit: &retries, Template: corev1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{Labels: labels},
			Spec: corev1.PodSpec{
				RestartPolicy: corev1.RestartPolicyOnFailure,
				Containers: []corev1.Container{{
					Name: "push", Image: "ghcr.io/oras-project/oras:v1.3.3", Command: []string{"oras"}, Args: args, WorkingDir: "/workspace",
					VolumeMounts: []corev1.VolumeMount{{Name: "bundle", MountPath: "/workspace"}, {Name: "tmp", MountPath: "/tmp"}},
				}},
				Volumes: []corev1.Volume{
					{Name: "bundle", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: bundle.Name}}}},
					{Name: "tmp", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
				},
			},
		}},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("create push job: %v", err)
	}
	t.Cleanup(func() {
		background := metav1.DeletePropagationBackground
		_ = envInstance.K8s.BatchV1().Jobs(ns).Delete(context.Background(), job.Name, metav1.DeleteOptions{PropagationPolicy: &background})
	})
	envInstance.Eventually(t, 90*time.Second, func() (bool, string) {
		j, err := envInstance.K8s.BatchV1().Jobs(ns).Get(ctx, job.Name, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		return j.Status.Succeeded > 0, fmt.Sprintf("push of %s: %d failed, %d active", version, j.Status.Failed, j.Status.Active)
	})
}
