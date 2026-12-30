package handlers

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/addon"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

const (
	addonTestNamespace = "gameplane-system"
	addonTestVersion   = "0.8.0"
	addonTestRunID     = "0123456789abcdef0123456789abcdef"
)

var addonTestTime = time.Date(2026, 12, 26, 15, 0, 0, 0, time.UTC)

func addonMainAdmin() *auth.User {
	return &auth.User{ID: 1, Username: "admin", Role: "admin", Perms: map[string]map[string]map[string]struct{}{
		"*": {"*": {"*": {}}},
	}}
}

// addonPanel is an API with the installer's two ConfigMaps.
type addonPanel struct {
	installer *AddonInstaller
	source    fixedAddons
	router    chi.Router
	user      *auth.User
}

func newAddonPanel(t *testing.T, statuses map[addon.Name]addon.Status, observed map[addon.Name]addon.Observed, runs map[addon.Name]addon.Run, seen time.Time) *addonPanel {
	t.Helper()
	encode := func(value any) string {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	status := map[string]string{addon.KeyInstaller: encode(addon.InstallerStatus{Version: addonTestVersion, SeenAt: seen, Addons: observed})}
	for n, run := range runs {
		status[string(n)] = encode(run)
	}
	store := newTestStore(t)
	panel := &addonPanel{user: addonMainAdmin(), router: chi.NewRouter()}
	for _, n := range addon.Names() {
		s := statuses[n]
		s.Name = n
		panel.source = append(panel.source, s)
	}
	panel.installer = &AddonInstaller{
		Kube: fake.NewClientset(
			&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: addon.RequestConfigMap, Namespace: addonTestNamespace}},
			&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: addon.StatusConfigMap, Namespace: addonTestNamespace}, Data: status}),
		Namespace: addonTestNamespace, Auditor: audit.New(store), Store: store,
		Logger: slog.New(slog.DiscardHandler), Now: func() time.Time { return addonTestTime },
	}
	panel.router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), panel.user)))
		})
	})
	MountAddonsWithInstaller(panel.router, panel.source, addonTestVersion, addonTestNamespace, panel.installer, nil)
	return panel
}

func (p *addonPanel) post(t *testing.T, name, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	p.router.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/admin/addons/"+name+"/runs", strings.NewReader(body)))
	return rec
}

type addonListBody struct {
	Addons  []addonEntry       `json:"addons"`
	Install *addonInstallState `json:"install"`
}

func (p *addonPanel) list(t *testing.T) (addonListBody, map[string]addonEntry) {
	t.Helper()
	rec := httptest.NewRecorder()
	p.router.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/admin/addons", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d: %s", rec.Code, rec.Body)
	}
	var body addonListBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	entries := map[string]addonEntry{}
	for _, entry := range body.Addons {
		entries[entry.Name] = entry
	}
	return body, entries
}

func (p *addonPanel) audited(t *testing.T) []audit.Event {
	t.Helper()
	events, err := p.installer.Auditor.Page(httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/admin/audit", nil), 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	return events
}

func TestAddonRuns_Install(t *testing.T) {
	p := newAddonPanel(t, nil, nil, nil, addonTestTime)
	body, entries := p.list(t)
	if body.Install == nil || !body.Install.Available || !body.Install.Allowed || body.Install.Version != addonTestVersion || body.Install.Namespace != addonTestNamespace {
		t.Fatalf("install = %+v", body.Install)
	}
	if got := entries["sftp"]; got.Action != addon.ActionInstall || got.InstallCommand == "" || got.Run != nil {
		t.Fatalf("sftp = %+v", got)
	}

	if rec := p.post(t, "sftp", `{"action":"install","settings":{"serviceType":"NodePort"}}`); rec.Code != http.StatusAccepted {
		t.Fatalf("install = %d: %s", rec.Code, rec.Body)
	}
	cm, err := p.installer.Kube.CoreV1().ConfigMaps(addonTestNamespace).Get(t.Context(), addon.RequestConfigMap, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	req, values, err := addon.DecodeRequest(addon.SFTP, cm.Data["sftp"])
	if err != nil || req.RequestedBy != "admin" || values["serviceType"] != "NodePort" {
		t.Fatalf("request = %+v, values %v, %v", req, values, err)
	}
	events := p.audited(t)
	if len(events) != 1 || events[0].Actor != "admin" || events[0].Target != "sftp" || events[0].Reason != "install gameplane-sftp 0.8.0 asked for, run "+req.ID {
		t.Fatalf("audit = %+v", events)
	}

	// The request counts as running before the installer picks it up.
	_, entries = p.list(t)
	if got := entries["sftp"]; got.Run == nil || got.Run.State != addon.RunRunning || got.Action != "" {
		t.Fatalf("sftp after the request = %+v", got)
	}
	if rec := p.post(t, "sftp", `{"action":"install"}`); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "already running") {
		t.Fatalf("second install = %d: %s", rec.Code, rec.Body)
	}
}

func TestAddonRuns_Refused(t *testing.T) {
	p := newAddonPanel(t, nil, nil, nil, addonTestTime)
	for name, tt := range map[string]struct {
		addon, body string
		want        int
	}{
		"unknown add-on":     {"grafana", `{"action":"install"}`, http.StatusNotFound},
		"another chart":      {"sftp", `{"action":"install","chart":"oci://example.org/x"}`, http.StatusBadRequest},
		"free Helm value":    {"sftp", `{"action":"install","settings":{"image.registry":"example.org"}}`, http.StatusBadRequest},
		"missing setting":    {"dns", `{"action":"install"}`, http.StatusBadRequest},
		"unknown action":     {"sftp", `{"action":"uninstall"}`, http.StatusBadRequest},
		"text after":         {"sftp", `{"action":"install"} {}`, http.StatusBadRequest},
		"upgrade of nothing": {"sftp", `{"action":"upgrade"}`, http.StatusConflict},
	} {
		if rec := p.post(t, tt.addon, tt.body); rec.Code != tt.want {
			t.Errorf("%s = %d, want %d: %s", name, rec.Code, tt.want, rec.Body)
		}
	}

	// An administrator of the local cluster is not the main admin.
	p.user = &auth.User{ID: 2, Username: "bob", Role: "admin", Perms: map[string]map[string]map[string]struct{}{scope.DefaultCluster: {"*": {"*": {}}}}}
	if rec := p.post(t, "sftp", `{"action":"install"}`); rec.Code != http.StatusForbidden {
		t.Errorf("other admin = %d", rec.Code)
	}
	body, entries := p.list(t)
	if body.Install.Allowed || entries["sftp"].Action != "" || entries["sftp"].InstallCommand == "" {
		t.Errorf("list of another admin = %+v, %+v", body.Install, entries["sftp"])
	}
	if events := p.audited(t); len(events) != 0 {
		t.Errorf("refused requests left audit rows of their own: %+v", events)
	}
}

func TestAddonRuns_InstallerAway(t *testing.T) {
	p := newAddonPanel(t, nil, nil, nil, addonTestTime.Add(-time.Hour))
	if body, entries := p.list(t); body.Install.Available || entries["sftp"].Action != "" {
		t.Fatalf("list = %+v", body)
	}
	if rec := p.post(t, "sftp", `{"action":"install"}`); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("install = %d", rec.Code)
	}
	if err := p.installer.Kube.CoreV1().ConfigMaps(addonTestNamespace).Delete(t.Context(), addon.StatusConfigMap, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if body, entries := p.list(t); body.Install.Available || entries["sftp"].InstallCommand == "" {
		t.Fatalf("list without the ConfigMap = %+v", body)
	}
}

func TestAddonRuns_States(t *testing.T) {
	record := func(version string, state addon.VersionState) addon.Status {
		return addon.Status{Installed: true, State: state, Record: addon.Record{Version: version}}
	}
	run := func(action addon.Action, state addon.RunState, ago time.Duration, reason string) addon.Run {
		finished := addonTestTime.Add(-ago)
		return addon.Run{ID: addonTestRunID, Action: action, Version: addonTestVersion, State: state, FinishedAt: &finished, Error: reason, RequestedBy: "admin"}
	}
	helm := addon.Observed{Installed: true, Version: "0.7.0", Manager: addon.ManagerHelm, Deployed: true}
	current := addon.Observed{Installed: true, Version: addonTestVersion, Manager: addon.ManagerHelm, Deployed: true}
	broken := addon.Observed{Installed: true, Version: addonTestVersion, Manager: addon.ManagerHelm}
	deployed := func(ago time.Duration) addon.Observed {
		at := addonTestTime.Add(-ago)
		seen := helm
		seen.DeployedAt = &at
		return seen
	}
	repaired, older := deployed(time.Minute), deployed(2*time.Hour)
	settled, missing := broken, current
	settled.Settled, missing.Settled, missing.RecordMissing = true, true, true
	tests := []struct {
		name    string
		status  addon.Status
		seen    addon.Observed
		run     *addon.Run
		action  addon.Action
		state   addon.RunState
		manager addon.Manager
	}{
		{name: "behind", status: record("0.7.0", addon.StateBehind), seen: helm, action: addon.ActionUpgrade},
		{name: "current", status: record(addonTestVersion, addon.StateOK), seen: current},
		{name: "ahead", status: record("0.9.0", addon.StateAhead), seen: addon.Observed{Installed: true, Version: "0.9.0", Manager: addon.ManagerHelm, Deployed: true}},
		{name: "Argo CD", status: record("0.7.0", addon.StateBehind), seen: addon.Observed{Installed: true, Version: "0.7.0", Manager: addon.ManagerArgoCD}, manager: addon.ManagerArgoCD},
		{name: "removed, record still mounted", status: record(addonTestVersion, addon.StateOK)},
		{name: "done, record not here yet", seen: current, run: new(run(addon.ActionInstall, addon.RunSucceeded, time.Minute, "")), state: addon.RunRunning},
		{name: "done and here", status: record(addonTestVersion, addon.StateOK), seen: current, run: new(run(addon.ActionInstall, addon.RunSucceeded, time.Minute, ""))},
		{name: "done, removed since", run: new(run(addon.ActionInstall, addon.RunSucceeded, time.Hour, "")), action: addon.ActionInstall},
		{name: "failed before anything was made", run: new(run(addon.ActionInstall, addon.RunFailed, time.Hour, "no")), action: addon.ActionInstall, state: addon.RunFailed},
		{name: "failed half done", status: record(addonTestVersion, addon.StateOK), seen: broken, run: new(run(addon.ActionInstall, addon.RunFailed, time.Hour, "not ready")), action: addon.ActionInstall, state: addon.RunFailed},
		{name: "failed, put right by hand", status: record(addonTestVersion, addon.StateOK), seen: current, run: new(run(addon.ActionUpgrade, addon.RunFailed, time.Hour, "not ready"))},
		{name: "failed, put right by hand before a panel upgrade", status: record("0.7.0", addon.StateBehind), seen: repaired, run: new(run(addon.ActionUpgrade, addon.RunFailed, time.Hour, "not ready")), action: addon.ActionUpgrade},
		{name: "failed after the last good one", status: record("0.7.0", addon.StateBehind), seen: older, run: new(run(addon.ActionUpgrade, addon.RunFailed, time.Hour, "not ready")), action: addon.ActionUpgrade, state: addon.RunFailed},
		{name: "failed with settings to keep", status: record(addonTestVersion, addon.StateOK), seen: settled, run: new(run(addon.ActionInstall, addon.RunFailed, time.Hour, "not ready")), action: addon.ActionUpgrade, state: addon.RunFailed},
		{name: "record gone", seen: missing, action: addon.ActionUpgrade},
		{name: "failed by hand", status: record(addonTestVersion, addon.StateOK), seen: broken, action: addon.ActionUpgrade},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runs := map[addon.Name]addon.Run{}
			if tt.run != nil {
				runs[addon.SFTP] = *tt.run
			}
			p := newAddonPanel(t, map[addon.Name]addon.Status{addon.SFTP: tt.status}, map[addon.Name]addon.Observed{addon.SFTP: tt.seen}, runs, addonTestTime)
			_, entries := p.list(t)
			got := entries["sftp"]
			var state addon.RunState
			if got.Run != nil {
				state = got.Run.State
				if tt.run != nil && got.Run.Error != tt.run.Error {
					t.Errorf("error = %q", got.Run.Error)
				}
			}
			if got.Action != tt.action || state != tt.state || got.Manager != tt.manager {
				t.Fatalf("action %q, run %q, manager %q; want %q, %q, %q", got.Action, state, got.Manager, tt.action, tt.state, tt.manager)
			}
		})
	}
}

// An add-on that Helm has without its record is not offered as a new install.
func TestAddonRuns_RecordMissing(t *testing.T) {
	seen := addon.Observed{Installed: true, Version: addonTestVersion, Manager: addon.ManagerHelm, Deployed: true, Settled: true, RecordMissing: true}
	p := newAddonPanel(t, nil, map[addon.Name]addon.Observed{addon.SFTP: seen}, nil, addonTestTime)
	_, entries := p.list(t)
	got := entries["sftp"]
	if !got.Installed || got.State != string(addon.StateUnreadable) || got.Version != addonTestVersion || got.InstallCommand != "" || !strings.HasPrefix(got.UpgradeCommand, "helm upgrade ") {
		t.Fatalf("sftp = %+v", got)
	}
	if rec := p.post(t, "sftp", `{"action":"install"}`); rec.Code != http.StatusConflict {
		t.Fatalf("install = %d: %s", rec.Code, rec.Body)
	}
	if rec := p.post(t, "sftp", `{"action":"upgrade"}`); rec.Code != http.StatusAccepted {
		t.Fatalf("upgrade = %d: %s", rec.Code, rec.Body)
	}
}

// A quick second try replaces the result of the first one in the installer's
// status, so the result is recorded before the second try is asked for.
func TestAddonRuns_RetryRecordsTheResultFirst(t *testing.T) {
	finished := addonTestTime.Add(-time.Second)
	p := newAddonPanel(t, nil, nil, map[addon.Name]addon.Run{
		addon.SFTP: {ID: addonTestRunID, Action: addon.ActionInstall, Version: addonTestVersion, State: addon.RunFailed, RequestedBy: "admin", FinishedAt: &finished, Error: "not ready"},
	}, addonTestTime)
	if rec := p.post(t, "sftp", `{"action":"install"}`); rec.Code != http.StatusAccepted {
		t.Fatalf("second try = %d: %s", rec.Code, rec.Body)
	}
	if err := p.installer.recordResults(t.Context(), map[string]bool{}); err != nil {
		t.Fatal(err)
	}
	failed, asked := 0, 0
	for _, event := range p.audited(t) {
		if strings.Contains(event.Reason, "failed, run "+addonTestRunID) {
			failed++
		}
		if strings.Contains(event.Reason, "asked for, run ") {
			asked++
		}
	}
	if failed != 1 || asked != 1 {
		t.Fatalf("%d result rows and %d request rows, want 1 and 1: %+v", failed, asked, p.audited(t))
	}
}

// The row of a request that was not handed on is followed by one that says so.
func TestAddonRuns_NotHandedOnIsAudited(t *testing.T) {
	configMaps := schema.GroupResource{Resource: "configmaps"}
	for name, tt := range map[string]struct {
		err     error
		code    int
		outcome string
	}{
		"asked at the same time": {apierrors.NewConflict(configMaps, addon.RequestConfigMap, errors.New("changed")), http.StatusConflict, "not started"},
		"Kubernetes away":        {errors.New("connection refused"), http.StatusInternalServerError, "not confirmed"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newAddonPanel(t, nil, nil, nil, addonTestTime)
			p.installer.Kube.(*fake.Clientset).PrependReactor("update", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
				return true, nil, tt.err
			})
			if rec := p.post(t, "sftp", `{"action":"install"}`); rec.Code != tt.code {
				t.Fatalf("install = %d: %s", rec.Code, rec.Body)
			}
			events := p.audited(t)
			if len(events) != 2 {
				t.Fatalf("audit = %+v", events)
			}
			var asked, refused audit.Event
			for _, event := range events {
				if event.Status == http.StatusAccepted {
					asked = event
				} else {
					refused = event
				}
			}
			_, id, _ := strings.Cut(asked.Reason, "asked for, run ")
			if id == "" || refused.Status != tt.code || refused.Reason != "install gameplane-sftp 0.8.0 "+tt.outcome+", run "+id {
				t.Fatalf("audit = %+v", events)
			}
		})
	}
}

// Every address the form takes is one the SFTP pages can show.
func TestAddonRuns_SFTPAddress(t *testing.T) {
	for address, want := range map[string]string{
		"2001:db8::1": "[2001:db8::1]", "[2001:db8::1]": "[2001:db8::1]", "[2001:db8::1]:2222": "[2001:db8::1]:2222",
		"192.0.2.1": "192.0.2.1", "sftp.example.org:2222": "sftp.example.org:2222",
		"999.1.1.1": "", "a..b": "", "-a.example.org": "", "ab--c.example.org": "", "[192.0.2.1]": "",
	} {
		p := newAddonPanel(t, nil, nil, nil, addonTestTime)
		body, err := json.Marshal(map[string]any{"action": "install", "settings": map[string]string{"publicAddress": address}})
		if err != nil {
			t.Fatal(err)
		}
		rec := p.post(t, "sftp", string(body))
		if want == "" {
			if rec.Code != http.StatusBadRequest {
				t.Errorf("%q = %d, want a refusal", address, rec.Code)
			}
			continue
		}
		cm, err := p.installer.Kube.CoreV1().ConfigMaps(addonTestNamespace).Get(t.Context(), addon.RequestConfigMap, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		_, values, err := addon.DecodeRequest(addon.SFTP, cm.Data["sftp"])
		if rec.Code != http.StatusAccepted || err != nil || values["publicAddress"] != want || !validSFTPAddress(want) {
			t.Errorf("%q = %d, %v, %v; want %q", address, rec.Code, values, err, want)
		}
	}
}

func TestAddonRuns_ResultsAuditedOnce(t *testing.T) {
	finished := addonTestTime.Add(-time.Minute)
	p := newAddonPanel(t, nil, nil, map[addon.Name]addon.Run{
		addon.SFTP:      {ID: addonTestRunID, Action: addon.ActionInstall, Version: addonTestVersion, State: addon.RunFailed, RequestedBy: "admin", FinishedAt: &finished, Error: "not ready " + strings.Repeat("x", 2*maxAuditedReason)},
		addon.DNS:       {ID: strings.Repeat("a", 32), Action: addon.ActionUpgrade, Version: addonTestVersion, State: addon.RunSucceeded, RequestedBy: "admin", FinishedAt: &finished},
		addon.MCPServer: {ID: strings.Repeat("b", 32), Action: addon.ActionInstall, State: addon.RunRunning},
	}, addonTestTime)
	// A new map is what a restarted API starts with.
	for range 2 {
		if err := p.installer.recordResults(t.Context(), map[string]bool{}); err != nil {
			t.Fatal(err)
		}
	}
	events := p.audited(t)
	if len(events) != 2 {
		t.Fatalf("%d audit rows, want 2: %+v", len(events), events)
	}
	for _, event := range events {
		switch event.Target {
		case "dns":
			if event.Status != http.StatusOK || event.Reason != "upgrade gameplane-dns 0.8.0 succeeded, run "+strings.Repeat("a", 32) {
				t.Errorf("dns = %+v", event)
			}
		case "sftp":
			if event.Status != http.StatusInternalServerError || !strings.HasPrefix(event.Reason, "install gameplane-sftp 0.8.0 failed, run "+addonTestRunID+": not ready") || len(event.Reason) > maxAuditedReason {
				t.Errorf("sftp = %+v", event)
			}
		default:
			t.Errorf("unexpected row %+v", event)
		}
	}
}
