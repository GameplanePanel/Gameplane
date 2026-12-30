package handlers

import (
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/addon"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
)

// AddonSource is the state of the add-ons as the API knows it. *addon.Reader
// implements it.
type AddonSource interface {
	Snapshot() []addon.Status
}

// addonEntry is one row of GET /admin/addons
// (specs/058-split-helm-chart/contracts/addon-presence.md).
type addonEntry struct {
	Name      string `json:"name"`
	Chart     string `json:"chart"`
	Installed bool   `json:"installed"`
	// Version is the add-on's chart version, empty when it is not installed
	// or its record is unreadable.
	Version string `json:"version"`
	// State is ok, behind, ahead or unreadable; empty when not installed.
	State string `json:"state"`
	// InstallCommand is given for an add-on that is not installed.
	InstallCommand string `json:"installCommand,omitempty"`
	// UpgradeCommand is given for an add-on that is behind the panel.
	UpgradeCommand string `json:"upgradeCommand,omitempty"`
	// Manager is set when something other than Helm manages the add-on, Action
	// is what this user can start now, and Run is a run that is going on or
	// failed. All three need the installer (addon_runs.go), except a Run that
	// failed while an upgrade moved the feature to its add-on.
	Manager addon.Manager `json:"manager,omitempty"`
	Action  addon.Action  `json:"action,omitempty"`
	Run     *addonRunView `json:"run,omitempty"`
}

// releaseVersion matches a version a chart is published under. A development
// build ("dev", "edge") has no chart of its own, so its command names none.
var releaseVersion = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`)

// addonInstallCommand is the one command that installs an add-on next to
// this panel: the release name is the chart name, in the panel's namespace.
func addonInstallCommand(n addon.Name, version, namespace string) string {
	return addonHelmCommand("install", n, version, namespace) + addonRequiredSettings(n)
}

// addonUpgradeCommand brings an installed add-on to the panel's version and
// keeps the settings it was installed with.
func addonUpgradeCommand(n addon.Name, version, namespace string) string {
	return addonHelmCommand("upgrade", n, version, namespace) + " --reuse-values"
}

func addonHelmCommand(verb string, n addon.Name, version, namespace string) string {
	chart := addon.ChartName(n)
	command := fmt.Sprintf("helm %s %s oci://ghcr.io/gameplanepanel/charts/%s", verb, chart, chart)
	if releaseVersion.MatchString(version) {
		if version[0] == 'v' {
			version = version[1:]
		}
		command += " --version " + version
	}
	if namespace != "" {
		command += " -n " + namespace
	}
	return command
}

// addonRequiredSettings are the settings a chart does not install without. The
// values to fill in stand in angle brackets without quotes: a shell refuses a
// command that still has them, so none is installed with a placeholder.
func addonRequiredSettings(n addon.Name) string {
	switch n {
	case addon.DNS:
		return " --set managers.<provider>.enabled=true"
	case addon.AuditSyslogBridge:
		return " --set syslog.addr=<collector-host:port>"
	case addon.Monitoring:
		return ` --set-string 'serviceMonitors.scrapeNamespaceSelector.matchLabels.kubernetes\.io/metadata\.name'=<prometheus-namespace>`
	case addon.SFTP, addon.MCPServer, addon.TelemetryReceiver, addon.NodeDiagnostics:
	}
	return ""
}

// MountAddons exposes which add-ons are installed at GET /admin/addons.
// The route sits under /admin, which the permission table gives to
// administrators only, and it is mounted in the signed-in group: nothing
// about add-ons is shown before sign-in.
func MountAddons(r chi.Router, source AddonSource, version, namespace string) {
	MountAddonsWithInstaller(r, source, version, namespace, nil, nil)
}

// MountAddonsWithInstaller is MountAddons for a panel that can install add-ons
// itself. A nil installer means the setting is off, which is the default.
// failedMoves returns the features an upgrade could not move to their add-on;
// nil means there are none.
func MountAddonsWithInstaller(r chi.Router, source AddonSource, version, namespace string, installer *AddonInstaller, failedMoves func() (map[addon.Name]addon.Run, error)) {
	r.Get("/admin/addons", func(w http.ResponseWriter, req *http.Request) {
		statuses := source.Snapshot()
		var runs *addonRuns
		var install *addonInstallState
		if installer != nil {
			install = &addonInstallState{Allowed: auth.UserFromContext(req.Context()).IsPrimaryAdmin(), Namespace: namespace}
			var err error
			if runs, err = installer.read(req.Context()); err != nil {
				// The list and its commands do not depend on the installer.
				installer.Logger.Warn("add-on installer not read", "err", err)
				runs = nil
			} else {
				install.Available, install.Version = runs.fresh, runs.installer.Version
			}
		}
		var failed map[addon.Name]addon.Run
		if failedMoves != nil {
			var err error
			if failed, err = failedMoves(); err != nil {
				slog.WarnContext(req.Context(), "failed add-on moves not read", "err", err)
			}
		}
		entries := make([]addonEntry, 0, len(statuses))
		for _, status := range statuses {
			entry := addonEntry{
				Name:      string(status.Name),
				Chart:     addon.ChartName(status.Name),
				Installed: status.Installed,
				Version:   status.Record.Version,
				State:     string(status.State),
			}
			if !status.Installed {
				entry.InstallCommand = addonInstallCommand(status.Name, version, namespace)
			}
			if status.State == addon.StateBehind {
				entry.UpgradeCommand = addonUpgradeCommand(status.Name, version, namespace)
			}
			if runs != nil {
				runs.fill(&entry, status, install.Allowed, addonUpgradeCommand(status.Name, version, namespace))
			}
			// A run from the panel is newer than the upgrade before it, and a
			// later upgrade that did not try again leaves the failure behind.
			if run, ok := failed[status.Name]; ok && !entry.Installed && entry.Run == nil && addon.State(run.Version, version) == addon.StateOK {
				entry.Run = &addonRunView{Action: run.Action, State: run.State, RequestedBy: run.RequestedBy, StartedAt: run.StartedAt, Error: run.Error}
			}
			entries = append(entries, entry)
		}
		writeJSON(w, struct {
			PanelVersion string       `json:"panelVersion"`
			Addons       []addonEntry `json:"addons"`
			// Install is absent while installing from the panel is off.
			Install *addonInstallState `json:"install,omitempty"`
		}{PanelVersion: strings.TrimPrefix(version, "v"), Addons: entries, Install: install})
	})
	if installer != nil {
		mountAddonRuns(r, source, installer)
	}
}
