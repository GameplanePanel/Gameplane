package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/addon"
)

// TestAddons_FailedMove lists what an upgrade could not move to its add-on,
// also on a panel that cannot install add-ons itself.
func TestAddons_FailedMove(t *testing.T) {
	failure := func(version string) addon.Run {
		return addon.Run{Action: addon.ActionInstall, Version: version, State: addon.RunFailed, RequestedBy: "helm upgrade", StartedAt: addonTestTime, Error: "no room"}
	}
	var source fixedAddons
	for _, n := range addon.Names() {
		source = append(source, addon.Status{Name: n, Installed: n == addon.DNS, State: addon.StateOK})
	}
	list := func(failed map[addon.Name]addon.Run, readErr error) map[string]addonEntry {
		t.Helper()
		router := chi.NewRouter()
		MountAddonsWithInstaller(router, source, addonTestVersion, addonTestNamespace, nil,
			func() (map[addon.Name]addon.Run, error) { return failed, readErr })
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/admin/addons", nil))
		var body addonListBody
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("list = %d, %v: %s", rec.Code, err, rec.Body)
		}
		entries := map[string]addonEntry{}
		for _, entry := range body.Addons {
			entries[entry.Name] = entry
		}
		return entries
	}

	entries := list(map[addon.Name]addon.Run{
		addon.SFTP:      failure(addonTestVersion),
		addon.DNS:       failure(addonTestVersion), // installed by hand since
		addon.MCPServer: failure("0.7.9"),          // from an older upgrade
	}, nil)
	sftp := entries["sftp"]
	if sftp.Run == nil || sftp.Run.State != addon.RunFailed || sftp.Run.Error != "no room" || sftp.Run.RequestedBy != "helm upgrade" || sftp.InstallCommand == "" {
		t.Fatalf("sftp = %+v, run %+v", sftp, sftp.Run)
	}
	for _, name := range []string{"dns", "mcp-server", "monitoring"} {
		if entries[name].Run != nil {
			t.Fatalf("%s has the run %+v", name, entries[name].Run)
		}
	}
	if entries := list(nil, errors.New("not readable")); len(entries) != len(addon.Names()) {
		t.Fatalf("an unreadable volume hides the list: %v", entries)
	}
}
