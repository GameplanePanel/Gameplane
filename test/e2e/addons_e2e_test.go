//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Add-on charts (spec 058): optional features are separate Helm releases next
// to the main one. The addons bucket owns its cluster, because its tests
// install and remove releases the other buckets rely on.

const (
	addonsAdminUser = "e2e-addons-admin"
	addonsAdminPass = "e2e-addons-admin-pass-1"
	addonsNamespace = "gameplane-system"
	// addonSeen is how long the panel may take to notice an add-on that
	// appeared or went: the kubelet refreshes the mounted record about once a
	// minute and the API reads it every 30 seconds (FR-008 allows 2 minutes).
	addonSeen = 3 * time.Minute

	receiverRelease = "gameplane-telemetry-receiver"
	receiverVolume  = "gameplane-telemetry-receiver-data"

	monitoringRelease = "gameplane-monitoring"
)

// addonState is one entry of GET /admin/addons.
type addonState struct {
	Name           string `json:"name"`
	Chart          string `json:"chart"`
	Installed      bool   `json:"installed"`
	Version        string `json:"version"`
	State          string `json:"state"`
	InstallCommand string `json:"installCommand"`
}

func addonChartDir(name string) string {
	return filepath.Join("..", "..", "charts", name)
}

// addonHelm runs helm against the e2e cluster and returns its combined output.
func addonHelm(ctx context.Context, args ...string) (string, error) {
	args = append(args, "--kube-context", envInstance.Context)
	out, err := exec.CommandContext(ctx, "helm", args...).CombinedOutput()
	return string(out), err
}

// upgradeAddon installs an add-on chart of the working tree beside the bucket's
// panel, or changes values of the installed one.
func upgradeAddon(t *testing.T, name, namespace, values string) {
	t.Helper()
	chart := addonChartDir(name)
	if out, err := addonHelm(t.Context(), "dependency", "build", chart); err != nil {
		t.Fatalf("helm dependency build %s: %v\n%s", chart, err, out)
	}
	args := []string{"upgrade", "--install", name, chart, "--namespace", namespace, "--reuse-values", "--wait", "--timeout", "6m"}
	if values != "" {
		args = append(args, "--set", values)
	}
	if out, err := addonHelm(t.Context(), args...); err != nil {
		t.Fatalf("helm upgrade --install %s (%s): %v\n%s", name, values, err, out)
	}
}

// uninstallAddonAfter removes an add-on release when t ends, if it is there.
func uninstallAddonAfter(t *testing.T, name, namespace string) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		if out, err := addonHelm(ctx, "uninstall", name, "--namespace", namespace, "--ignore-not-found", "--wait"); err != nil {
			t.Logf("helm uninstall %s: %v\n%s", name, err, out)
		}
	})
}

// renderAddon renders the objects an add-on install would create on this cluster.
func renderAddon(t *testing.T, name, namespace string, args ...string) string {
	t.Helper()
	chart := addonChartDir(name)
	if out, err := addonHelm(t.Context(), "dependency", "build", chart); err != nil {
		t.Fatalf("helm dependency build %s: %v\n%s", chart, err, out)
	}
	out, err := addonHelm(t.Context(), append([]string{"template", name, chart, "--namespace", namespace, "--dry-run=server"}, args...)...)
	if err != nil {
		t.Fatalf("render the objects of %s: %v\n%s", name, err, out)
	}
	_, manifest, ok := strings.Cut(out, "---\n")
	if !ok {
		t.Fatalf("the render of %s holds no object:\n%s", name, out)
	}
	return manifest
}

// legacyAddonTemplate renders the objects of an add-on as the main chart did
// before the split: the add-on's own render on this cluster, to be put into a
// copy of the main chart. The objects have the same names in both.
func legacyAddonTemplate(t *testing.T, name, namespace, values string) string {
	t.Helper()
	manifest := renderAddon(t, name, namespace, "--set", values)
	if strings.Contains(manifest, "{{") {
		t.Fatalf("the render of %s cannot be used as a template:\n%s", name, manifest)
	}
	return manifest
}

// getAddon reads one add-on from GET /admin/addons.
func getAddon(ctx context.Context, t *testing.T, cli *APIClient, name string) addonState {
	t.Helper()
	status, body, err := tlDo(ctx, cli, http.MethodGet, "/admin/addons", nil)
	if err != nil || status != http.StatusOK {
		t.Fatalf("GET /admin/addons: %v status %d body %s", err, status, body)
	}
	var list struct {
		Addons []addonState `json:"addons"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatalf("decode add-ons %s: %v", body, err)
	}
	if len(list.Addons) != 7 {
		t.Fatalf("add-ons = %s, want all seven listed", body)
	}
	for _, a := range list.Addons {
		if a.Name == name {
			return a
		}
	}
	t.Fatalf("add-on %q missing from %s", name, body)
	return addonState{}
}

// kubectlField reads one jsonpath field of an object in the control-plane namespace.
func kubectlField(ctx context.Context, t *testing.T, object, jsonpath string) string {
	t.Helper()
	out, err := envInstance.Kubectl(ctx, "get", object, "--namespace", addonsNamespace, "-o", "jsonpath="+jsonpath)
	if err != nil {
		t.Fatalf("kubectl get %s %s: %v\n%s", object, jsonpath, err, out)
	}
	return strings.TrimSpace(out)
}

// addonsAPIPods names the API pods that exist now.
func addonsAPIPods(ctx context.Context, t *testing.T) string {
	t.Helper()
	out, err := envInstance.Kubectl(ctx, "get", "pods", "--namespace", addonsNamespace,
		"--selector", "app.kubernetes.io/name=gameplane-api", "-o", "jsonpath={.items[*].metadata.name}")
	if err != nil || strings.TrimSpace(out) == "" {
		t.Fatalf("list API pods: %v\n%s", err, out)
	}
	return strings.TrimSpace(out)
}

// mainRelease returns the revision and the user values of the main release.
func mainRelease(ctx context.Context, t *testing.T) (revision, values string) {
	t.Helper()
	status, err := addonHelm(ctx, "status", "gameplane", "--namespace", addonsNamespace, "-o", "json")
	if err != nil {
		t.Fatalf("helm status gameplane: %v\n%s", err, status)
	}
	var st struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal([]byte(status), &st); err != nil {
		t.Fatalf("decode helm status: %v\n%s", err, status)
	}
	values, err = addonHelm(ctx, "get", "values", "gameplane", "--namespace", addonsNamespace, "-o", "json")
	if err != nil {
		t.Fatalf("helm get values gameplane: %v\n%s", err, values)
	}
	return fmt.Sprint(st.Version), values
}

// TestAddon_TelemetryReceiver_InstallRemove walks one add-on through its
// life on a running panel (spec 058 quickstart 1): the panel lists it, it is
// removed and its data volume stays, a wrong release name or namespace is
// refused, and it is installed again over the kept volume. The panel notices
// each change by itself, and the main release is never touched.
//
// Admin logins: one. The API pod is never replaced, so the client keeps its
// port-forward.
func TestAddon_TelemetryReceiver_InstallRemove(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	chart := addonChartDir(receiverRelease)

	envInstance.BootstrapAdmin(t, addonsAdminUser, addonsAdminPass)
	cli := envInstance.APIClient(t, addonsAdminUser, addonsAdminPass)
	apiPod := addonsAPIPods(ctx, t)
	revision, values := mainRelease(ctx, t)

	// The e2e install put the receiver in place (deploy/kind/e2e.sh).
	receiver := getAddon(ctx, t, cli, "telemetry-receiver")
	if !receiver.Installed || receiver.State != "ok" || receiver.Version == "" || receiver.Chart != receiverRelease {
		t.Fatalf("telemetry receiver = %+v, want installed, state ok, with its chart and version", receiver)
	}
	if v := getTelemetryView(ctx, t, cli); v.Destination.Kind != "bundled" {
		t.Fatalf("telemetry destination = %+v, want the receiver add-on (kind bundled)", v.Destination)
	}
	// An add-on that is not installed comes with the command that installs it.
	sftp := getAddon(ctx, t, cli, "sftp")
	if sftp.Installed || !strings.Contains(sftp.InstallCommand, "helm install gameplane-sftp oci://ghcr.io/gameplanepanel/charts/gameplane-sftp") ||
		!strings.Contains(sftp.InstallCommand, "-n "+addonsNamespace) {
		t.Fatalf("sftp = %+v, want not installed with its install command for this namespace", sftp)
	}

	// The reinstall below uses the values the e2e install gave the add-on.
	addonValues, err := addonHelm(ctx, "get", "values", receiverRelease, "--namespace", addonsNamespace, "-o", "json")
	if err != nil {
		t.Fatalf("helm get values %s: %v\n%s", receiverRelease, err, addonValues)
	}
	valuesFile := filepath.Join(t.TempDir(), "receiver-values.json")
	if err := os.WriteFile(valuesFile, []byte(addonValues), 0o600); err != nil {
		t.Fatalf("write add-on values: %v", err)
	}
	volumeUID := kubectlField(ctx, t, "pvc/"+receiverVolume, "{.metadata.uid}")

	t.Run("uninstall_keeps_the_volume", func(t *testing.T) {
		if out, err := addonHelm(ctx, "uninstall", receiverRelease, "--namespace", addonsNamespace, "--wait"); err != nil {
			t.Fatalf("helm uninstall %s: %v\n%s", receiverRelease, err, out)
		}
		if out, err := envInstance.Kubectl(ctx, "get", "deployment/"+receiverRelease, "--namespace", addonsNamespace); err == nil || !strings.Contains(out, "NotFound") {
			t.Fatalf("the receiver Deployment survived the uninstall: %v\n%s", err, out)
		}
		if got := kubectlField(ctx, t, "pvc/"+receiverVolume, "{.metadata.uid}"); got != volumeUID {
			t.Fatalf("volume uid = %q after the uninstall, want the same volume %q", got, volumeUID)
		}
		envInstance.Eventually(t, addonSeen, func() (bool, string) {
			a := getAddon(ctx, t, cli, "telemetry-receiver")
			return !a.Installed && a.InstallCommand != "", fmt.Sprintf("telemetry receiver = %+v, want not installed with an install command", a)
		})
		// Reports go back to the project default; nothing is sent to a receiver that is gone.
		if v := getTelemetryView(ctx, t, cli); v.Destination.Kind != "default" {
			t.Fatalf("telemetry destination = %+v after the uninstall, want the default", v.Destination)
		}
	})

	t.Run("wrong_name_and_namespace_are_refused", func(t *testing.T) {
		out, err := addonHelm(ctx, "install", "e2e-addons-receiver", chart, "--namespace", addonsNamespace, "--values", valuesFile)
		if err == nil || !strings.Contains(out, `must be installed under the release name "`+receiverRelease+`"`) {
			t.Fatalf("install under another release name: err %v, want the release name refusal\n%s", err, out)
		}
		out, err = addonHelm(ctx, "install", receiverRelease, chart, "--namespace", "default", "--values", valuesFile)
		if err == nil || !strings.Contains(out, `no Gameplane install found in namespace "default"`) {
			t.Fatalf("install in another namespace: err %v, want the namespace refusal\n%s", err, out)
		}
		// Neither attempt left a release behind.
		for _, ns := range []string{addonsNamespace, "default"} {
			if out, err := addonHelm(ctx, "list", "--namespace", ns, "--deployed", "--failed", "--pending", "-q"); err != nil || strings.Contains(out, "receiver") {
				t.Fatalf("helm list in %s after the refusals: %v\n%s", ns, err, out)
			}
		}
	})

	t.Run("install_adopts_the_kept_volume", func(t *testing.T) {
		if out, err := addonHelm(ctx, "install", receiverRelease, chart, "--namespace", addonsNamespace,
			"--values", valuesFile, "--wait", "--timeout", "5m"); err != nil {
			t.Fatalf("helm install %s: %v\n%s", receiverRelease, err, out)
		}
		if got := kubectlField(ctx, t, "pvc/"+receiverVolume, "{.metadata.uid}"); got != volumeUID {
			t.Fatalf("volume uid = %q after the install, want the kept volume %q", got, volumeUID)
		}
		envInstance.Eventually(t, addonSeen, func() (bool, string) {
			a := getAddon(ctx, t, cli, "telemetry-receiver")
			return a.Installed && a.State == "ok", fmt.Sprintf("telemetry receiver = %+v, want installed and ok", a)
		})
		if v := getTelemetryView(ctx, t, cli); v.Destination.Kind != "bundled" {
			t.Fatalf("telemetry destination = %+v after the install, want the receiver add-on again", v.Destination)
		}
	})

	// None of it went through the main release or restarted the API.
	if gotRevision, gotValues := mainRelease(ctx, t); gotRevision != revision || gotValues != values {
		t.Fatalf("main release: revision %s values %s, want revision %s and unchanged values %s", gotRevision, gotValues, revision, values)
	}
	if got := addonsAPIPods(ctx, t); got != apiPod {
		t.Fatalf("API pod = %q, want %q: the panel must notice add-ons without a restart", got, apiPod)
	}
}
