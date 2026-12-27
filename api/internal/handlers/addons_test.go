package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/addon"
)

type fixedAddons []addon.Status

func (f fixedAddons) Snapshot() []addon.Status { return f }

func getAddons(t *testing.T, source AddonSource, version, namespace string) []addonEntry {
	t.Helper()
	r := chi.NewRouter()
	MountAddons(r, source, version, namespace)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/admin/addons", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /admin/addons = %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q", got)
	}
	var body struct {
		Addons []addonEntry `json:"addons"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %s: %v", rec.Body.String(), err)
	}
	return body.Addons
}

func TestAddons_ListsEveryAddon(t *testing.T) {
	source := fixedAddons{
		{Name: addon.DNS},
		{Name: addon.SFTP, Installed: true, State: addon.StateOK, Record: addon.Record{Name: addon.SFTP, Version: "0.7.0"}},
		{Name: addon.MCPServer, Installed: true, State: addon.StateBehind, Record: addon.Record{Name: addon.MCPServer, Version: "0.6.9"}},
		{Name: addon.AuditSyslogBridge, Installed: true, State: addon.StateAhead, Record: addon.Record{Name: addon.AuditSyslogBridge, Version: "0.8.0"}},
		{Name: addon.TelemetryReceiver, Installed: true, State: addon.StateUnreadable},
		{Name: addon.Monitoring},
		{Name: addon.NodeDiagnostics},
	}
	got := getAddons(t, source, "0.7.0", "gameplane-system")
	want := []addonEntry{
		{Name: "dns", Chart: "gameplane-dns", InstallCommand: "helm install gameplane-dns oci://ghcr.io/gameplanepanel/charts/gameplane-dns --version 0.7.0 -n gameplane-system --set managers.<provider>.enabled=true"},
		{Name: "sftp", Chart: "gameplane-sftp", Installed: true, Version: "0.7.0", State: "ok"},
		{Name: "mcp-server", Chart: "gameplane-mcp-server", Installed: true, Version: "0.6.9", State: "behind",
			UpgradeCommand: "helm upgrade gameplane-mcp-server oci://ghcr.io/gameplanepanel/charts/gameplane-mcp-server --version 0.7.0 -n gameplane-system --reuse-values"},
		{Name: "audit-syslog-bridge", Chart: "gameplane-audit-syslog-bridge", Installed: true, Version: "0.8.0", State: "ahead"},
		{Name: "telemetry-receiver", Chart: "gameplane-telemetry-receiver", Installed: true, State: "unreadable"},
		{Name: "monitoring", Chart: "gameplane-monitoring", InstallCommand: "helm install gameplane-monitoring oci://ghcr.io/gameplanepanel/charts/gameplane-monitoring --version 0.7.0 -n gameplane-system --set-string 'serviceMonitors.scrapeNamespaceSelector.matchLabels.kubernetes\\.io/metadata\\.name'=<prometheus-namespace>"},
		{Name: "node-diagnostics", Chart: "gameplane-node-diagnostics", InstallCommand: "helm install gameplane-node-diagnostics oci://ghcr.io/gameplanepanel/charts/gameplane-node-diagnostics --version 0.7.0 -n gameplane-system"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d entries, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("entry %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestAddons_FollowsTheReader(t *testing.T) {
	reader := addon.NewReader(t.TempDir(), "0.7.0", nil)
	reader.Refresh()
	got := getAddons(t, reader, "0.7.0", "panel")
	if len(got) != len(addon.Names()) {
		t.Fatalf("got %d entries, want %d", len(got), len(addon.Names()))
	}
	for i, entry := range got {
		if entry.Name != string(addon.Names()[i]) || entry.Installed || entry.State != "" || entry.Version != "" || entry.InstallCommand == "" {
			t.Errorf("entry %d = %+v", i, entry)
		}
	}
}

func TestAddonInstallCommand(t *testing.T) {
	cases := []struct {
		version, namespace, want string
	}{
		{"0.7.0", "gameplane-system", "helm install gameplane-sftp oci://ghcr.io/gameplanepanel/charts/gameplane-sftp --version 0.7.0 -n gameplane-system"},
		{"v0.7.0", "panel", "helm install gameplane-sftp oci://ghcr.io/gameplanepanel/charts/gameplane-sftp --version 0.7.0 -n panel"},
		{"0.7.0-beta.2", "panel", "helm install gameplane-sftp oci://ghcr.io/gameplanepanel/charts/gameplane-sftp --version 0.7.0-beta.2 -n panel"},
		// A development build has no chart of its own version.
		{"dev", "panel", "helm install gameplane-sftp oci://ghcr.io/gameplanepanel/charts/gameplane-sftp -n panel"},
		{"edge", "", "helm install gameplane-sftp oci://ghcr.io/gameplanepanel/charts/gameplane-sftp"},
		// Nothing but a version may reach the command an admin copies.
		{"0.7.0; rm -rf /", "panel", "helm install gameplane-sftp oci://ghcr.io/gameplanepanel/charts/gameplane-sftp -n panel"},
	}
	for _, c := range cases {
		if got := addonInstallCommand(addon.SFTP, c.version, c.namespace); got != c.want {
			t.Errorf("addonInstallCommand(%q, %q) = %q, want %q", c.version, c.namespace, got, c.want)
		}
	}
}

func TestAddons_ReportsThePanelVersion(t *testing.T) {
	for version, want := range map[string]string{"0.7.0": "0.7.0", "v0.7.0": "0.7.0", "dev": "dev"} {
		r := chi.NewRouter()
		MountAddons(r, fixedAddons{}, version, "gameplane-system")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/admin/addons", nil))
		var body struct {
			PanelVersion string `json:"panelVersion"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode %s: %v", rec.Body.String(), err)
		}
		if body.PanelVersion != want {
			t.Errorf("panelVersion for %q = %q, want %q", version, body.PanelVersion, want)
		}
	}
}

// A command that needs an answer names the setting.
func TestAddonCommandRequiredSettings(t *testing.T) {
	if got := addonInstallCommand(addon.AuditSyslogBridge, "0.7.0", "panel"); !strings.HasSuffix(got, " -n panel --set syslog.addr=<collector-host:port>") {
		t.Errorf("install command = %q", got)
	}
	for _, n := range []addon.Name{addon.MCPServer, addon.TelemetryReceiver, addon.NodeDiagnostics} {
		if got := addonInstallCommand(n, "0.7.0", "panel"); strings.ContainsAny(got, "<>") {
			t.Errorf("%s needs no answer, got %q", n, got)
		}
	}
	// An upgrade keeps the settings of the install.
	for _, n := range addon.Names() {
		if got := addonUpgradeCommand(n, "0.7.0", "panel"); strings.Contains(got, "--set") {
			t.Errorf("upgrade command of %s sets values: %q", n, got)
		}
	}
}
