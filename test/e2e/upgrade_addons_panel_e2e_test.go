//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

const installerDeployment = "gameplane-addon-installer"

// panelAddon is one entry of GET /admin/addons with its install state.
type panelAddon struct {
	addonState
	Action string `json:"action"`
	Run    *struct {
		Action      string `json:"action"`
		State       string `json:"state"`
		RequestedBy string `json:"requestedBy"`
		Error       string `json:"error"`
	} `json:"run"`
}

// panelAddons is GET /admin/addons as the dashboard reads it.
type panelAddons struct {
	Addons  []panelAddon `json:"addons"`
	Install *struct {
		Available bool   `json:"available"`
		Allowed   bool   `json:"allowed"`
		Version   string `json:"version"`
	} `json:"install"`
}

func (l panelAddons) get(t *testing.T, name string) panelAddon {
	t.Helper()
	for _, a := range l.Addons {
		if a.Name == name {
			return a
		}
	}
	t.Fatalf("add-on %q missing from the list", name)
	return panelAddon{}
}

func listPanelAddons(ctx context.Context, t *testing.T, cli *APIClient) panelAddons {
	t.Helper()
	status, body, err := tlDo(ctx, cli, http.MethodGet, "/admin/addons", nil)
	if err != nil || status != http.StatusOK {
		t.Fatalf("GET /admin/addons: %v status %d body %s", err, status, body)
	}
	var list panelAddons
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatalf("decode add-ons %s: %v", body, err)
	}
	return list
}

// askAddonRun asks the panel to install or upgrade an add-on.
func askAddonRun(ctx context.Context, t *testing.T, cli *APIClient, name, action string, settings map[string]string) (status int, body string) {
	t.Helper()
	status, data, err := tlDo(ctx, cli, http.MethodPost, "/admin/addons/"+name+"/runs",
		map[string]any{"action": action, "settings": settings})
	if err != nil {
		t.Fatalf("POST the %s of %s: %v", action, name, err)
	}
	return status, string(data)
}

// helmRelease reads the deployed chart version and the user values of a
// release with the helm command, as someone at a terminal would.
func helmRelease(ctx context.Context, t *testing.T, p *splitPanel, name string) (chart, values string) {
	t.Helper()
	out, err := p.helm("list", "--deployed", "--filter", "^"+name+"$", "-o", "json")
	if err != nil {
		t.Fatalf("helm list %s: %v\n%s", name, err, out)
	}
	var releases []struct {
		Chart string `json:"chart"`
	}
	if err := json.Unmarshal([]byte(out), &releases); err != nil || len(releases) != 1 {
		t.Fatalf("helm list %s = %s (%v), want one deployed release", name, out, err)
	}
	values, err = p.helm("get", "values", name, "-o", "json")
	if err != nil {
		t.Fatalf("helm get values %s: %v\n%s", name, err, values)
	}
	return releases[0].Chart, values
}

// TestAddon_PanelInstall installs and upgrades the official add-ons from the
// panel (spec 058 User Story 6):
//
//   - with the setting off, the default, nothing can be asked for and no
//     installer runs;
//   - with it on, six add-ons are installed with their short form, and the
//     telemetry receiver, one patch version behind, is upgraded and keeps its
//     values. Each is a normal Helm release, which the helm command then
//     upgrades and removes (SC-009);
//   - another user, another chart, and a value outside the form are refused
//     and start nothing (SC-010);
//   - the audit log names who asked, and holds one result per run;
//   - with the setting off again, the installer and its rights are gone.
//
// It is not parallel: it upgrades the bucket's main release. It leaves the
// cluster as it found it, with the telemetry receiver alone.
//
// Admin logins: one.
func TestAddon_PanelInstall(t *testing.T) {
	ctx := t.Context()
	ensureMonitoringAddon(t)
	p := newSplitPanel(t, addonsNamespace, "gameplane")

	envInstance.BootstrapAdmin(t, addonsAdminUser, addonsAdminPass)
	cli := envInstance.APIClient(t, addonsAdminUser, addonsAdminPass)

	if list := listPanelAddons(ctx, t, cli); list.Install != nil || list.get(t, "sftp").Action != "" {
		t.Fatalf("add-ons = %+v with the setting off, want nothing to install from the panel", list)
	}
	if status, body := askAddonRun(ctx, t, cli, "sftp", "install", nil); status != http.StatusNotFound && status != http.StatusMethodNotAllowed {
		t.Fatalf("install with the setting off: status %d body %s, want no such route", status, body)
	}
	requireNoInstaller(ctx, t)

	older, current := olderReceiver(t)
	if out, err := p.helm("upgrade", receiverRelease, older, "--reuse-values", "--wait", "--timeout", "5m"); err != nil {
		t.Fatalf("put the receiver one version behind: %v\n%s", err, out)
	}
	_, receiverValues := helmRelease(ctx, t, p, receiverRelease)

	setInstaller := func(ctx context.Context, on bool) {
		out, err := addonHelm(ctx, "upgrade", "gameplane", p.chart, "--namespace", addonsNamespace, "--reuse-values",
			"--set", fmt.Sprintf("addonInstaller.enabled=%t", on), "--wait", "--timeout", "6m")
		if err != nil {
			t.Fatalf("upgrade the main release with addonInstaller.enabled=%t: %v\n%s", on, err, out)
		}
	}
	t.Cleanup(func() {
		if !t.Failed() || os.Getenv("GITHUB_ACTIONS") == "true" {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
		defer cancel()
		setInstaller(ctx, false)
	})
	setInstaller(ctx, true)
	cli = reconnectAPIClient(ctx, t, cli)
	defer func() { cli.Close() }()

	envInstance.Eventually(t, addonSeen, func() (bool, string) {
		list := listPanelAddons(ctx, t, cli)
		return list.Install != nil && list.Install.Available && list.Install.Allowed && list.Install.Version == current &&
				list.get(t, "sftp").Action == "install" && list.get(t, "telemetry-receiver").Action == "upgrade",
			fmt.Sprintf("add-ons = %+v, want SFTP to install and the receiver to upgrade to %s", list, current)
	})

	t.Run("refusals", func(t *testing.T) {
		username, password, _ := envInstance.CreateUser(t, cli, "operator", "e2e-addons-operator")
		other := envInstance.APIClient(t, username, password)
		if status, body := askAddonRun(ctx, t, other, "sftp", "install", nil); status != http.StatusForbidden {
			t.Fatalf("install by another user: status %d body %s, want 403", status, body)
		}
		for name, c := range map[string]struct {
			addon, action string
			settings      map[string]string
			want          int
		}{
			"another chart":           {"podinfo", "install", nil, http.StatusNotFound},
			"the main chart":          {"gameplane", "upgrade", nil, http.StatusNotFound},
			"another action":          {"sftp", "uninstall", nil, http.StatusBadRequest},
			"a Helm value":            {"sftp", "install", map[string]string{"image.repository": "example.invalid/sftp"}, http.StatusBadRequest},
			"a wrong answer":          {"sftp", "install", map[string]string{"serviceType": "ExternalName"}, http.StatusBadRequest},
			"a missing answer":        {"dns", "install", nil, http.StatusBadRequest},
			"an install that is here": {"telemetry-receiver", "install", nil, http.StatusConflict},
			"nothing to upgrade":      {"sftp", "upgrade", nil, http.StatusConflict},
		} {
			if status, body := askAddonRun(ctx, t, cli, c.addon, c.action, c.settings); status != c.want {
				t.Fatalf("%s: status %d body %s, want %d", name, status, body, c.want)
			}
		}
		if got := kubectlField(ctx, t, "configmap/gameplane-addon-requests", "{.data}"); got != "" && got != "{}" {
			t.Fatalf("a refused request reached the installer: %s", got)
		}
	})

	// The answers a person gives in each form, and a value they stand for.
	cases := []struct {
		name, action string
		settings     map[string]string
		value        string
	}{
		{"telemetry-receiver", "upgrade", nil, ""},
		{"sftp", "install", map[string]string{"serviceType": "NodePort"}, `"serviceType":"NodePort"`},
		{"mcp-server", "install", nil, ""},
		{"audit-syslog-bridge", "install", map[string]string{"collectorAddress": "e2e-addons-syslog.invalid:514"}, `"addr":"e2e-addons-syslog.invalid:514"`},
		{"monitoring", "install", map[string]string{"prometheusNamespace": "e2e-addons-prometheus"}, `"kubernetes.io/metadata.name":"e2e-addons-prometheus"`},
		{"dns", "install", map[string]string{"providers": "rfc2136,zone", "zoneServiceType": "NodePort"}, `"serviceType":"NodePort"`},
		{"node-diagnostics", "install", nil, ""},
	}
	started := time.Now()
	for _, c := range cases {
		if status, body := askAddonRun(ctx, t, cli, c.name, c.action, c.settings); status != http.StatusAccepted {
			t.Fatalf("%s %s: status %d body %s, want 202", c.action, c.name, status, body)
		}
	}
	envInstance.Eventually(t, 10*time.Minute, func() (bool, string) {
		list := listPanelAddons(ctx, t, cli)
		var waiting []string
		for _, c := range cases {
			a := list.get(t, c.name)
			if a.Run != nil && a.Run.State == "failed" {
				t.Fatalf("%s %s failed: %s", c.action, c.name, a.Run.Error)
			}
			if !a.Installed || a.Version != current || a.Run != nil {
				waiting = append(waiting, c.name)
			}
		}
		return len(waiting) == 0, "still waiting for " + strings.Join(waiting, ", ")
	})
	t.Logf("installed six add-ons and upgraded one from the panel in %s", time.Since(started).Round(time.Second))

	for _, c := range cases {
		release := "gameplane-" + c.name
		chart, values := helmRelease(ctx, t, p, release)
		if chart != release+"-"+current {
			t.Fatalf("%s runs chart %s, want version %s", release, chart, current)
		}
		if !strings.Contains(values, c.value) {
			t.Fatalf("values of %s = %s, want %s from the form", release, values, c.value)
		}
		if c.name == "telemetry-receiver" && values != receiverValues {
			t.Fatalf("values of %s = %s after the upgrade, want them unchanged: %s", release, values, receiverValues)
		}
	}
	requireRunsAudited(ctx, t, cli, len(cases))

	// The releases belong to nobody but Helm: the command carries on with them.
	for _, c := range cases {
		release := "gameplane-" + c.name
		if out, err := p.helm("dependency", "build", addonChartDir(release)); err != nil {
			t.Fatalf("helm dependency build %s: %v\n%s", release, err, out)
		}
		if out, err := p.helm("upgrade", release, addonChartDir(release), "--reuse-values", "--wait", "--timeout", "5m"); err != nil {
			t.Fatalf("helm upgrade %s after the panel's %s: %v\n%s", release, c.action, err, out)
		}
		if c.name == "telemetry-receiver" {
			continue
		}
		if out, err := p.helm("uninstall", release, "--wait", "--timeout", "3m"); err != nil {
			t.Fatalf("helm uninstall %s after the panel's install: %v\n%s", release, err, out)
		}
	}

	setInstaller(ctx, false)
	requireNoInstaller(ctx, t)
	cli = reconnectAPIClient(ctx, t, cli)
	if list := listPanelAddons(ctx, t, cli); list.Install != nil {
		t.Fatalf("install state = %+v with the setting off again, want none", list.Install)
	}
}

// olderReceiver copies the receiver's chart one patch version back, and
// returns the version of the original too.
func olderReceiver(t *testing.T) (chart, current string) {
	t.Helper()
	source := addonChartDir(receiverRelease)
	if out, err := addonHelm(t.Context(), "dependency", "build", source); err != nil {
		t.Fatalf("helm dependency build %s: %v\n%s", source, err, out)
	}
	chart = filepath.Join(t.TempDir(), receiverRelease)
	if err := os.CopyFS(chart, os.DirFS(source)); err != nil {
		t.Fatalf("copy the receiver's chart: %v", err)
	}
	file := filepath.Join(chart, "Chart.yaml")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("read Chart.yaml: %v", err)
	}
	line := regexp.MustCompile(`(?m)^version: (\d+)\.(\d+)\.(\d+)$`)
	m := line.FindSubmatch(data)
	if m == nil {
		t.Fatal("Chart.yaml has no release version")
	}
	current = fmt.Sprintf("%s.%s.%s", m[1], m[2], m[3])
	// A pre-release of the same version is older than it, also after an x.y.0.
	if err := os.WriteFile(file, line.ReplaceAll(data, []byte("version: "+current+"-0")), 0o600); err != nil {
		t.Fatalf("write Chart.yaml: %v", err)
	}
	return chart, current
}

// requireNoInstaller checks that the installer and its cluster rights are absent.
func requireNoInstaller(ctx context.Context, t *testing.T) {
	t.Helper()
	for _, object := range []string{"deployment/" + installerDeployment, "serviceaccount/" + installerDeployment,
		"clusterrolebinding/" + installerDeployment, "configmap/gameplane-addon-requests"} {
		if out, err := envInstance.Kubectl(ctx, "get", object, "--namespace", addonsNamespace); err == nil || !strings.Contains(out, "NotFound") {
			t.Fatalf("%s with the setting off: %v\n%s", object, err, out)
		}
	}
}

// requireRunsAudited checks that the audit log holds the request and the one
// result of every run, both under the name of the admin who asked.
func requireRunsAudited(ctx context.Context, t *testing.T, cli *APIClient, runs int) {
	t.Helper()
	envInstance.Eventually(t, time.Minute, func() (bool, string) {
		status, body, err := tlDo(ctx, cli, http.MethodGet, "/admin/audit?limit=200", nil)
		if err != nil || status != http.StatusOK {
			return false, fmt.Sprintf("GET /admin/audit: %v status %d", err, status)
		}
		var events []struct {
			Actor  string `json:"actor"`
			Path   string `json:"path"`
			Status int    `json:"status"`
		}
		if err := json.Unmarshal(body, &events); err != nil {
			return false, fmt.Sprintf("decode the audit log: %v", err)
		}
		requests, results := 0, 0
		for _, e := range events {
			switch {
			case e.Actor != addonsAdminUser || !strings.HasPrefix(e.Path, "/admin/addons/"):
			case strings.HasSuffix(e.Path, "/runs") && e.Status == http.StatusAccepted:
				requests++
			case strings.Contains(e.Path, "/runs/") && e.Status == http.StatusOK:
				results++
			}
		}
		return requests == runs && results == runs,
			fmt.Sprintf("audit log has %d requests and %d results by %s, want %d of each", requests, results, addonsAdminUser, runs)
	})
}
