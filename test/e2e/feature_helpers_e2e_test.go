//go:build e2e

package e2e

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// The TestFeature* tests fill what the other suites leave open in FEATURES.md.
// They run in the features-* buckets, only in a full run (docs/contributing.md
// "Testing every feature"). A bucket holds far more tests than the login
// limiter allows admin sign-ins, so they share one admin session.
var featureSession struct {
	sync.Mutex
	csrf string
	jar  http.CookieJar
}

// featureAdmin returns an admin client that reuses the bucket's one admin
// session behind a port-forward of its own, closed after the test's cleanups.
// It signs in again only when the session is gone. Tests must not sign this
// session out or call BootstrapAdmin, which ends it.
func featureAdmin(t *testing.T) *APIClient {
	t.Helper()
	featureSession.Lock()
	defer featureSession.Unlock()
	if featureSession.jar != nil {
		client := featureAnonymous(t)
		client.CSRF, client.HTTP.Jar = featureSession.csrf, featureSession.jar
		if status, _, err := featureStatus(client, http.MethodGet, "/users/me", nil); err == nil && status == http.StatusOK {
			return client
		}
	}
	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	client := envInstance.cleanupAPIClient(t, adminUsername, adminPassword)
	client.retryMutationLimit = true
	featureSession.csrf, featureSession.jar = client.CSRF, client.HTTP.Jar
	return client
}

// featureStatus sends one request and returns the status and body of the answer.
func featureStatus(client *APIClient, method, path string, body any) (int, []byte, error) {
	resp, raw, err := client.Do(method, path, body)
	if err != nil {
		return 0, raw, err
	}
	// Do has read and closed the body already; this satisfies bodyclose.
	_ = resp.Body.Close()
	return resp.StatusCode, raw, nil
}

// featureAnonymous returns a client without a session, behind a port-forward
// that stays open for the test's cleanups.
func featureAnonymous(t *testing.T) *APIClient {
	t.Helper()
	ctx, cancel := context.WithCancel(context.WithoutCancel(t.Context()))
	t.Cleanup(cancel)
	local, stop := envInstance.portForwardContext(ctx, t, "gameplane-system", "svc/gameplane-api", 80)
	client := &APIClient{
		BaseURL:            fmt.Sprintf("http://127.0.0.1:%d", local),
		HTTP:               &http.Client{Jar: newInsecureCookieJar(), Timeout: 90 * time.Second},
		stop:               stop,
		retryMutationLimit: true,
	}
	t.Cleanup(client.Close)
	return client
}

// featureHelm changes the release for one test: it runs helm upgrade with
// --reuse-values and these extra arguments, and rolls the release back when
// the test ends. Port-forwards opened before it may be dead afterwards, so
// call it first. Tests that use it must not be parallel.
func featureHelm(t *testing.T, args ...string) {
	t.Helper()
	chart, err := findRepoRel("charts/gameplane")
	if err != nil {
		t.Fatal(err)
	}
	flags := []string{"--kube-context", envInstance.Context, "--namespace", "gameplane-system", "--wait", "--timeout", "5m"}
	run := func(command ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 6*time.Minute)
		defer cancel()
		out, err := exec.CommandContext(ctx, "helm", append(command, flags...)...).CombinedOutput()
		return string(out), err
	}
	history, err := exec.CommandContext(t.Context(), "helm", "history", "gameplane", "--max", "1", "--output", "json",
		"--kube-context", envInstance.Context, "--namespace", "gameplane-system").CombinedOutput()
	if err != nil {
		t.Fatalf("helm history: %v\n%s", err, history)
	}
	revision := extractIntField(strings.ReplaceAll(string(history), " ", ""), "revision")
	if revision == "" {
		t.Fatalf("no revision in helm history: %s", history)
	}
	t.Cleanup(func() {
		if out, err := run("rollback", "gameplane", revision); err != nil {
			t.Errorf("helm rollback to %s: %v\n%s", revision, err, out)
		}
	})
	if out, err := run(append([]string{"upgrade", "gameplane", chart, "--reuse-values"}, args...)...); err != nil {
		t.Fatalf("helm upgrade %v: %v\n%s", args, err, out)
	}
}

// featureAddon installs an add-on chart for one test, or changes values of the
// installed one, and puts back what was there when the test ends. The panel
// notices the change by itself within addonSeen.
func featureAddon(t *testing.T, release, values string) {
	t.Helper()
	const ns = "gameplane-system"
	history, err := addonHelm(t.Context(), "history", release, "--max", "1", "--output", "json", "--namespace", ns)
	if err != nil {
		if !strings.Contains(history, "release: not found") {
			t.Fatalf("helm history %s: %v\n%s", release, err, history)
		}
		uninstallAddonAfter(t, release, ns)
	} else {
		revision := extractIntField(strings.ReplaceAll(history, " ", ""), "revision")
		if revision == "" {
			t.Fatalf("no revision in helm history: %s", history)
		}
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 6*time.Minute)
			defer cancel()
			if out, err := addonHelm(ctx, "rollback", release, revision, "--namespace", ns, "--wait", "--timeout", "5m"); err != nil {
				t.Errorf("helm rollback %s to %s: %v\n%s", release, revision, err, out)
			}
		})
	}
	upgradeAddon(t, release, ns, values)
}

// featureModuleTemplate installs a GameTemplate the way a user does, from a
// module in a ModuleSource, and returns when it exists. spec is laid over the
// busybox template. A template applied by hand cannot run quick actions.
func featureModuleTemplate(t *testing.T, name string, spec map[string]any) {
	t.Helper()
	const ns = "gameplane-system"
	tmpl := newBusyboxTemplate(name)
	maps.Copy(tmpl.Object["spec"].(map[string]any), spec)
	template, err := json.Marshal(tmpl.Object) // JSON is YAML
	if err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	files := tar.NewWriter(gz)
	for file, data := range map[string]string{
		"module.yaml": "apiVersion: gameplane.local/module/v1\nname: " + name + "\ndisplayName: " + name +
			"\nversion: \"1\"\ngame: busybox\nsummary: e2e module\n",
		"template.yaml": string(template),
		"README.md":     "# " + name + "\n",
	} {
		header := &tar.Header{Name: name + "/" + file, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg}
		if err := files.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if _, err := files.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := files.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}

	core := envInstance.K8s.CoreV1()
	labels := map[string]string{"app.kubernetes.io/name": name}
	meta := metav1.ObjectMeta{Name: name, Labels: labels}
	t.Cleanup(func() {
		ctx := context.WithoutCancel(t.Context())
		_ = core.Services(ns).Delete(ctx, name, metav1.DeleteOptions{})
		_ = core.Pods(ns).Delete(ctx, name, metav1.DeleteOptions{})
		_ = core.ConfigMaps(ns).Delete(ctx, name, metav1.DeleteOptions{})
	})
	if _, err := core.ConfigMaps(ns).Create(t.Context(), &corev1.ConfigMap{ObjectMeta: meta,
		BinaryData: map[string][]byte{"module.tar.gz": archive.Bytes()}}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("module archive: %v", err)
	}
	if _, err := core.Pods(ns).Create(t.Context(), &corev1.Pod{ObjectMeta: meta, Spec: corev1.PodSpec{
		Containers: []corev1.Container{{
			Name: "http", Image: "busybox:1.36", Command: []string{"httpd", "-f", "-p", "8000", "-h", "/srv"},
			VolumeMounts: []corev1.VolumeMount{{Name: "files", MountPath: "/srv"}},
		}},
		Volumes: []corev1.Volume{{Name: "files", VolumeSource: corev1.VolumeSource{
			ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: name}},
		}}},
	}}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("module server: %v", err)
	}
	if _, err := core.Services(ns).Create(t.Context(), &corev1.Service{ObjectMeta: meta, Spec: corev1.ServiceSpec{
		Selector: labels, Ports: []corev1.ServicePort{{Port: 8000}},
	}}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("module service: %v", err)
	}
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		pod, err := core.Pods(ns).Get(t.Context(), name, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		return pod.Status.Phase == corev1.PodRunning, "module server is " + string(pod.Status.Phase)
	})

	object := func(kind string, spec map[string]any) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "gameplane.local/v1alpha1", "kind": kind, "metadata": map[string]any{"name": name}, "spec": spec,
		}}
	}
	applyBusyboxResource(t, envInstance.Dyn.Resource(moduleSourceGVR), object("ModuleSource", map[string]any{
		"type": "http", "refreshInterval": "1m",
		"http": map[string]any{"url": "http://" + name + "." + ns + ".svc:8000/module.tar.gz", "insecure": true},
	}))
	modules := envInstance.Dyn.Resource(moduleGVR)
	applyBusyboxResource(t, modules, object("Module", map[string]any{
		"source": map[string]any{"name": name}, "name": name,
	}))
	envInstance.Eventually(t, 4*time.Minute, func() (bool, string) {
		module, err := modules.Get(t.Context(), name, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		phase, _, _ := unstructured.NestedString(module.Object, "status", "phase")
		return phase == "Ready", fmt.Sprintf("module %s: %v", name, module.Object["status"])
	})
}
