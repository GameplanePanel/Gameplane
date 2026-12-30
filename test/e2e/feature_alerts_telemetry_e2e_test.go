//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/GameplanePanel/gameplane/telemetryschema"
)

// featureAlertsToolPod starts a Python pod on a receiver's volume and returns
// a function that runs a script in it.
func featureAlertsToolPod(t *testing.T, ns, claim string) func(script string, args ...string) string {
	t.Helper()
	name := "fa-tool-" + featureAlertsID()
	featureAlertsApply(t, strings.NewReplacer("NAMESPACE", ns, "TOOL", name, "CLAIM", claim).
		Replace(featureAlertsFixture(t, "receiver-tool.yaml")))
	featureAlertsKubectl(t, "wait", "-n", ns, "--for=condition=Ready", "pod/"+name, "--timeout=3m")
	return func(script string, args ...string) string {
		t.Helper()
		return featureAlertsKubectl(t, append([]string{"exec", "-n", ns, name, "--", "python", "-c", script}, args...)...)
	}
}

// featureAlertsSQL runs one SQL statement on the receiver database and prints
// the rows as JSON.
const featureAlertsSQL = `
import json, sqlite3, sys
db = sqlite3.connect('/data/telemetry.db', timeout=30)
rows = db.execute(sys.argv[1]).fetchall()
db.commit()
print(json.dumps(rows, default=lambda b: b.hex()))`

// featureAlertsDump prints every table of the receiver database.
const featureAlertsDump = `
import json, sqlite3
db = sqlite3.connect('/data/telemetry.db', timeout=30)
names = [r[0] for r in db.execute("SELECT name FROM sqlite_master WHERE type='table'")]
print(json.dumps({n: db.execute('SELECT * FROM "%s"' % n).fetchall() for n in names},
                 default=lambda b: b.hex()))`

func featureAlertsStatus(t *testing.T, what string, got int, code string, want int) {
	t.Helper()
	if got != want {
		t.Fatalf("%s = %d %q, want %d", what, got, code, want)
	}
}

// TestFeatureAlerts_BundledReceiver checks the receiver the chart deploys.
func TestFeatureAlerts_BundledReceiver(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	const ns, deploy = "gameplane-system", "deploy/gameplane-telemetry-receiver"
	featureAlertsKubectl(t, "rollout", "status", "-n", ns, deploy, "--timeout=3m")
	port, stop := detachedPortForward(context.WithoutCancel(ctx), t, ns, "svc/gameplane-telemetry-receiver", 8080)
	t.Cleanup(func() { stop() })
	base := func(path string) string { return fmt.Sprintf("http://127.0.0.1:%d%s", port, path) }
	client := newTelemetryTestClient(t, port)
	installID := newTestInstallID(t)

	t.Run("the summary and metrics stay closed on the public port", func(t *testing.T) {
		for _, path := range []string{"/v1/summary", "/metrics"} {
			if status, _ := featureAlertsGet(t, base(path), ""); status != http.StatusNotFound {
				t.Errorf("GET %s = %d, want 404", path, status)
			}
		}
		if status, _ := featureAlertsGet(t, base("/healthz"), ""); status/100 != 2 {
			t.Errorf("GET /healthz = %d", status)
		}
	})

	t.Run("reports with unknown fields are refused", func(t *testing.T) {
		status, code := client.post(ctx, t, []byte(`{"version":"v1.0.0","servers":1,"templates":1,"cluster":"x"}`), "")
		featureAlertsStatus(t, "a report with an extra field", status, code, http.StatusBadRequest)
		status, code = client.post(ctx, t, []byte(`{"version":"v1.0.0","servers":1,"templates":1}`), "")
		featureAlertsStatus(t, "the same report without it", status, code, http.StatusNoContent)
	})

	status, code := client.sendClaim(ctx, t, client.report(t, installID, "v1.0.0", 2, time.Now()))
	featureAlertsStatus(t, "an extended report", status, code, http.StatusNoContent)
	run := featureAlertsToolPod(t, ns, "gameplane-telemetry-receiver-data")

	t.Run("only aggregates and pseudonymous activity are stored", func(t *testing.T) {
		if phase := featureAlertsKubectl(t, "get", "pvc", "-n", ns, "gameplane-telemetry-receiver-data", "-o", "jsonpath={.status.phase}"); phase != "Bound" {
			t.Errorf("PVC phase = %q, want Bound", phase)
		}
		dump := run(featureAlertsDump)
		var tables map[string][][]any
		if err := json.Unmarshal([]byte(dump), &tables); err != nil {
			t.Fatalf("decode dump %q: %v", dump, err)
		}
		for name := range tables {
			if name != "meta" && name != "activity" && !strings.HasPrefix(name, "daily_") {
				t.Errorf("unexpected table %q", name)
			}
		}
		if len(tables["activity"]) == 0 || len(tables["daily_basic"]) == 0 {
			t.Fatalf("no data stored: %s", dump)
		}
		for _, secret := range []string{installID, "127.0.0.1"} {
			if strings.Contains(dump, secret) {
				t.Errorf("the database holds %q", secret)
			}
		}
	})

	t.Run("data survives a restart and old rows expire", func(t *testing.T) {
		run(featureAlertsSQL, "INSERT INTO daily_basic (day, reports) VALUES ('2000-01-01', 7)")
		run(featureAlertsSQL, "INSERT INTO activity VALUES ('stale', 'x', '2000-01-01', '2000-01-01', '2000-01-01T00:00:00Z', 'v0.0.1')")
		total := func() string { return run(featureAlertsSQL, "SELECT value FROM meta WHERE key='reports_total'") }
		before := total()
		featureAlertsKubectl(t, "rollout", "restart", "-n", ns, deploy)
		featureAlertsKubectl(t, "rollout", "status", "-n", ns, deploy, "--timeout=3m")
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			old := run(featureAlertsSQL, "SELECT count(*) FROM daily_basic WHERE day='2000-01-01'") +
				run(featureAlertsSQL, "SELECT count(*) FROM activity WHERE id_hmac='stale'")
			return strings.Join(strings.Fields(old), "") == "[[0]][[0]]", old
		})
		if after := total(); after != before {
			t.Errorf("reports_total = %s after the restart, was %s", after, before)
		}
		if got := run(featureAlertsSQL, "SELECT count(*) FROM activity"); strings.TrimSpace(got) == "[[0]]" {
			t.Error("the current activity record did not survive the restart")
		}
	})

	t.Run("each source is limited to 20 reports a day", func(t *testing.T) {
		// A fresh context per subtest: contextcheck flags a captured one.
		ctx := context.WithoutCancel(t.Context())
		keepClearOfUTCMidnight(t, 2*time.Minute)
		// A restart empties the in-memory limiter.
		featureAlertsKubectl(t, "rollout", "restart", "-n", ns, deploy)
		featureAlertsKubectl(t, "rollout", "status", "-n", ns, deploy, "--timeout=3m")
		fresh, stopFresh := detachedPortForward(ctx, t, ns, "svc/gameplane-telemetry-receiver", 8080)
		defer stopFresh()
		sender := newTelemetryTestClient(t, fresh)
		for i := 1; i <= 21; i++ {
			body := fmt.Sprintf(`{"version":"v1.0.0","servers":%d,"templates":1}`, i)
			status, code := sender.post(ctx, t, []byte(body), "")
			want := http.StatusNoContent
			if i == 21 {
				want = http.StatusTooManyRequests
			}
			featureAlertsStatus(t, fmt.Sprintf("report %d", i), status, code, want)
		}
	})
}

// featureAlertsForwarded sends requests as if a trusted proxy passed them on
// for the client address.
type featureAlertsForwarded string

func (a featureAlertsForwarded) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Set("X-Forwarded-For", string(a))
	resp, err := http.DefaultTransport.RoundTrip(clone)
	if err != nil {
		return nil, fmt.Errorf("forwarded request: %w", err)
	}
	return resp, nil
}

// featureAlertsProviderManifest is the manifest of the provider runbook, with
// this run's namespace and receiver image.
func featureAlertsProviderManifest(t *testing.T, ns, image string) string {
	t.Helper()
	path, err := findRepoRel("docs/telemetry-provider.md")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(doc), "### 3. Receiver, Service, Ingress and NetworkPolicy")
	_, block, opened := strings.Cut(section, "```yaml\n")
	manifest, _, closed := strings.Cut(block, "\n```")
	if !found || !opened || !closed {
		t.Fatal("the runbook has no receiver manifest")
	}
	manifest = strings.ReplaceAll(manifest, "namespace: gameplane-telemetry", "namespace: "+ns)
	manifest = regexp.MustCompile(`image: \S+/telemetry-receiver:\S+.*`).ReplaceAllLiteralString(manifest, "image: "+image)
	return regexp.MustCompile(`imagePullPolicy: Always.*`).ReplaceAllLiteralString(manifest, "imagePullPolicy: IfNotPresent")
}

// TestFeatureAlerts_StandaloneTelemetryProvider applies the runbook manifest
// in its own namespace and uses the receiver as a provider would.
func TestFeatureAlerts_StandaloneTelemetryProvider(t *testing.T) {
	t.Parallel()
	ctx := context.WithoutCancel(t.Context())
	ns := "fa-telemetry-" + featureAlertsID()
	image := bundledReceiverImage(ctx, t)
	featureAlertsKubectl(t, "create", "namespace", ns)
	t.Cleanup(func() { _, _ = envInstance.Kubectl(ctx, "delete", "namespace", ns, "--wait=false") })
	featureAlertsKubectl(t, "create", "secret", "generic", "telemetry-dashboard", "-n", ns, "--from-literal=token="+telemetryDashToken)
	featureAlertsKubectl(t, "create", "secret", "generic", "telemetry-pepper", "-n", ns, "--from-literal=pepper=e2e-pepper-0123456789abcdef0123456789")
	featureAlertsKubectl(t, "create", "configmap", "telemetry-trusted-proxies", "-n", ns, "--from-literal=cidrs=127.0.0.0/8")
	manifest := featureAlertsProviderManifest(t, ns, image)
	if out, err := envInstance.KubectlWithStdin(ctx, manifest, "apply", "-f", "-"); err != nil {
		t.Fatalf("apply the runbook manifest: %v\n%s", err, out)
	}
	const deploy = "deploy/telemetry-receiver"
	ready := func() { featureAlertsKubectl(t, "rollout", "status", "-n", ns, deploy, "--timeout=3m") }
	scale := func(replicas string) {
		t.Helper()
		featureAlertsKubectl(t, "scale", "-n", ns, deploy, "--replicas="+replicas)
		if replicas == "0" {
			envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
				pods := featureAlertsKubectl(t, "get", "pods", "-n", ns, "-l", "app.kubernetes.io/name=telemetry-receiver", "-o", "name")
				return strings.TrimSpace(pods) == "", pods
			})
			return
		}
		ready()
	}
	ready()

	forward := func() (public, private int, stop func()) {
		public, stopPublic := detachedPortForward(ctx, t, ns, "svc/telemetry-receiver", 8080)
		private, stopPrivate := detachedPortForward(ctx, t, ns, "svc/telemetry-receiver", 8081)
		return public, private, func() { stopPublic(); stopPrivate() }
	}
	public, private, stop := forward()
	t.Cleanup(func() { stop() })

	t.Run("a short dashboard token stops the receiver", func(t *testing.T) {
		featureAlertsKubectl(t, "run", "short-token", "-n", ns, "--image="+image, "--restart=Never",
			"--image-pull-policy=IfNotPresent", "--env=LISTEN_ADDR=:8080", "--env=DASHBOARD_TOKEN=too-short")
		envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
			phase := featureAlertsKubectl(t, "get", "pod", "short-token", "-n", ns, "-o", "jsonpath={.status.phase}")
			return phase == "Failed", phase
		})
		if logs := featureAlertsKubectl(t, "logs", "short-token", "-n", ns); !strings.Contains(logs, "DASHBOARD_TOKEN must be at least 32 characters") {
			t.Errorf("logs = %s", logs)
		}
	})

	installs := []struct{ address, id, first, second string }{
		{"203.0.113.1", newTestInstallID(t), "v1.0.0", "v1.1.0"},
		{"203.0.113.2", newTestInstallID(t), "v1.1.0", "v1.0.0"},
		{"203.0.113.3", newTestInstallID(t), "pr617", "v0.3.0"},
	}
	clients := make([]*telemetryTestClient, len(installs))
	for i, in := range installs {
		clients[i] = newTelemetryTestClient(t, public)
		clients[i].http.Transport = featureAlertsForwarded(in.address)
		body, sig := clients[i].sign(t, clients[i].report(t, in.id, in.first, 1, time.Now()))
		status, code := clients[i].postClaim(ctx, t, body, sig, clients[i].solvedPoW(ctx, t, 0))
		featureAlertsStatus(t, "the first report of "+in.first, status, code, http.StatusNoContent)
	}

	type trendDay struct {
		Day        string `json:"day"`
		Upgraded   int    `json:"upgraded"`
		Downgraded int    `json:"downgraded"`
		Unordered  int    `json:"unordered"`
		Stale      int    `json:"stale"`
	}
	views := func() (string, []trendDay, int) {
		t.Helper()
		asOf, raw := dashboardViews(ctx, t, private)
		var v struct {
			Basic struct {
				ReportsPerDay []struct {
					Reports int `json:"reports"`
				} `json:"reportsPerDay"`
			} `json:"basic"`
			Extended struct {
				VersionTrend struct {
					Days []trendDay `json:"days"`
				} `json:"versionTrend"`
			} `json:"extended"`
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatalf("decode views %s: %v", raw, err)
		}
		total := 0
		for _, d := range v.Basic.ReportsPerDay {
			total += d.Reports
		}
		return asOf, v.Extended.VersionTrend.Days, total
	}
	today := func() trendDay {
		t.Helper()
		asOf, days, _ := views()
		i := slices.IndexFunc(days, func(d trendDay) bool { return d.Day == asOf })
		if i < 0 {
			t.Fatalf("the version trend has no row for %s: %+v", asOf, days)
		}
		return days[i]
	}

	t.Run("public summary and private dashboard and metrics", func(t *testing.T) {
		// A fresh context per subtest: contextcheck flags a captured one.
		ctx := context.WithoutCancel(t.Context())
		status, body := featureAlertsGet(t, fmt.Sprintf("http://127.0.0.1:%d/v1/summary", public), "")
		var summary map[string]any
		if status != http.StatusOK || json.Unmarshal([]byte(body), &summary) != nil || len(summary) != 5 {
			t.Errorf("GET /v1/summary = %d %s, want five fields", status, body)
		}
		if status, _ := featureAlertsGet(t, fmt.Sprintf("http://127.0.0.1:%d/metrics", public), telemetryDashToken); status != http.StatusNotFound {
			t.Errorf("public GET /metrics = %d, want 404", status)
		}
		cookie := dashboardLogin(ctx, t, private, telemetryDashToken)
		resp, _ := dashboardRequest(ctx, t, private, http.MethodGet, "/metrics", map[string]string{"Cookie": cookie}, nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("GET /metrics with a session cookie = %d, want 401", resp.StatusCode)
		}
		resp, _ = dashboardRequest(ctx, t, private, http.MethodGet, "/api/v1/views", map[string]string{"Cookie": cookie}, nil)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET /api/v1/views with a session cookie = %d, want 200", resp.StatusCode)
		}
		if status, body := featureAlertsGet(t, fmt.Sprintf("http://127.0.0.1:%d/metrics", private), telemetryDashToken); status != http.StatusOK || !strings.Contains(body, "# TYPE") {
			t.Errorf("GET /metrics with the token = %d", status)
		}
	})

	t.Run("the version-trend view counts upgrades, downgrades and unordered changes", func(t *testing.T) {
		// A fresh context per subtest: contextcheck flags a captured one.
		ctx := context.WithoutCancel(t.Context())
		keepClearOfUTCMidnight(t, 3*time.Minute)
		if d := today(); d.Upgraded+d.Downgraded+d.Unordered != 0 {
			t.Fatalf("trend before any change = %+v", d)
		}
		// The receiver counts a change between days only, so age the records.
		sql := featureAlertsToolPod(t, ns, "telemetry-receiver-data")
		sql(featureAlertsSQL, "UPDATE activity SET last_seen = date(last_seen, '-1 day')")
		// The receiver keeps whole seconds and takes a second report from the
		// same second as a replay.
		time.Sleep(time.Second)
		for i, in := range installs {
			sentAt := time.Now()
			body, sig := clients[i].sign(t, clients[i].report(t, in.id, in.second, 1, sentAt))
			status, code := clients[i].postPoW(ctx, t, body, sig, clients[i].solvedPoW(ctx, t, 0))
			if status != http.StatusNoContent {
				t.Logf("sent at %s, stored: %s", sentAt.UTC(), sql(featureAlertsSQL, "SELECT last_seen, last_sent_at, last_version FROM activity"))
			}
			featureAlertsStatus(t, "the report of "+in.second, status, code, http.StatusNoContent)
		}
		d := today()
		if d.Upgraded != 1 || d.Downgraded != 1 || d.Unordered != 1 {
			t.Fatalf("today's trend = %+v, want one of each", d)
		}
		cookie := dashboardLogin(ctx, t, private, telemetryDashToken)
		resp, page := dashboardRequest(ctx, t, private, http.MethodGet, "/?"+url.Values{"view": {"table"}}.Encode(),
			map[string]string{"Cookie": cookie}, nil)
		row := fmt.Sprintf(`<td>%s</td>\s*<td class="num">1</td>\s*<td class="num">1</td>\s*<td class="num">1</td>\s*<td class="num">%d</td>`,
			d.Day, d.Stale)
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(page), `id="version-trend"`) || !regexp.MustCompile(row).Match(page) {
			t.Errorf("dashboard page = %d, want the version-trend table row for %s", resp.StatusCode, d.Day)
		}
	})

	t.Run("the database is backed up and restored as the runbook says", func(t *testing.T) {
		// A fresh context per subtest: contextcheck flags a captured one.
		ctx := context.WithoutCancel(t.Context())
		keepClearOfUTCMidnight(t, 3*time.Minute)
		_, _, saved := views()
		run := featureAlertsToolPod(t, ns, "telemetry-receiver-data")
		scale("0")
		run(`import glob, os, shutil
os.makedirs('/data/backup', exist_ok=True)
for f in glob.glob('/data/telemetry.db*'):
    shutil.copy(f, '/data/backup/')`)
		scale("1")
		stop()
		public, private, stop = forward()
		extra := newTelemetryTestClient(t, public)
		extra.http.Transport = featureAlertsForwarded("203.0.113.9")
		status, code := extra.postPoW(ctx, t, []byte(`{"version":"v1.0.0","servers":1,"templates":1}`), "", extra.solvedPoW(ctx, t, 0))
		featureAlertsStatus(t, "a report after the backup", status, code, http.StatusNoContent)
		if _, _, got := views(); got != saved+1 {
			t.Fatalf("reports = %d, want %d", got, saved+1)
		}
		scale("0")
		run(`import os, shutil
for f in ('/data/telemetry.db-wal', '/data/telemetry.db-shm'):
    if os.path.exists(f):
        os.remove(f)
shutil.copy('/data/backup/telemetry.db', '/data/telemetry.db')`)
		scale("1")
		stop()
		public, private, stop = forward()
		if _, _, got := views(); got != saved {
			t.Errorf("reports after the restore = %d, want %d", got, saved)
		}
	})

	t.Run("proof-of-work difficulty rises with the request rate", func(t *testing.T) {
		name := deployTelemetryReceiver(ctx, t, "rate", image, false,
			"INGEST_POW=true", "INGEST_POW_TARGET_PER_MIN=1", "TRUSTED_PROXY_CIDRS=127.0.0.0/8")
		port, stopRate := detachedPortForward(ctx, t, "gameplane-system", "svc/"+name, 8080)
		defer stopRate()
		var bits []int
		for i := range 8 {
			c := newTelemetryTestClient(t, port)
			c.http.Transport = featureAlertsForwarded(fmt.Sprintf("198.51.100.%d", i+1))
			_, b := c.challenge(ctx, t)
			bits = append(bits, b)
		}
		if bits[0] != 0 || !slices.IsSorted(bits) || bits[len(bits)-1] < 6 {
			t.Errorf("difficulty over 8 challenges = %v, want 0 rising to at least 6", bits)
		}
	})
}

// featureAlertsPreview decodes the report the API would send now.
func featureAlertsPreview(t *testing.T, admin *APIClient) (telemetryschema.Report, error) {
	t.Helper()
	status, raw, err := tlDo(t.Context(), admin, http.MethodGet, "/admin/telemetry", nil)
	if err != nil || status != http.StatusOK {
		t.Fatalf("GET /admin/telemetry = %d %s: %v", status, raw, err)
	}
	var view struct {
		Preview json.RawMessage `json:"preview"`
	}
	if err := json.Unmarshal(raw, &view); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	report, _, err := telemetryschema.Decode(view.Preview)
	if err != nil {
		return report, fmt.Errorf("preview %s: %w", view.Preview, err)
	}
	return report, nil
}

// featureAlertsWithoutReceiver removes the receiver add-on and returns once
// the panel reports to the project default. When the test ends it installs the
// add-on again and waits for the panel to use it, so that consent given later
// cannot send a report out of the cluster.
func featureAlertsWithoutReceiver(t *testing.T, admin *APIClient) {
	t.Helper()
	const ns = "gameplane-system"
	wait := func(kind string) {
		envInstance.Eventually(t, addonSeen, func() (bool, string) {
			got := getTelemetryView(context.WithoutCancel(t.Context()), t, admin).Destination
			return got.Kind == kind, fmt.Sprintf("destination = %+v, want kind %s", got, kind)
		})
	}
	values, err := addonHelm(t.Context(), "get", "values", receiverRelease, "--namespace", ns, "--output", "json")
	if err != nil {
		t.Fatalf("helm get values %s: %v\n%s", receiverRelease, err, values)
	}
	file := filepath.Join(t.TempDir(), "receiver.json")
	if err := os.WriteFile(file, []byte(values), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 6*time.Minute)
		defer cancel()
		if out, err := addonHelm(ctx, "upgrade", "--install", receiverRelease, addonChartDir(receiverRelease),
			"--namespace", ns, "--values", file, "--wait", "--timeout", "5m"); err != nil {
			t.Fatalf("install %s again: %v\n%s", receiverRelease, err, out)
		}
		wait("bundled")
	})
	if out, err := addonHelm(t.Context(), "uninstall", receiverRelease, "--namespace", ns, "--wait"); err != nil {
		t.Fatalf("helm uninstall %s: %v\n%s", receiverRelease, err, out)
	}
	wait("default")
}

// TestFeatureAlerts_TelemetryReport checks the content of the extended report
// and the default destination. Not parallel: it changes consent and the API.
func TestFeatureAlerts_TelemetryReport(t *testing.T) {
	ctx := context.WithoutCancel(t.Context())
	admin := featureAdmin(t)
	prior := getTelemetryView(ctx, t, admin).Consent
	t.Cleanup(func() {
		putTelemetryConsent(context.WithoutCancel(t.Context()), t, featureAdmin(t), prior.Basic, prior.Extended)
	})
	putTelemetryConsent(ctx, t, admin, true, true)

	t.Run("the report holds banded environment, module counts and feature flags", func(t *testing.T) {
		// A fresh context per subtest: contextcheck flags a captured one.
		ctx := context.WithoutCancel(t.Context())
		id := featureAlertsID()
		source, official, custom := "fa-official-"+id, "fa-tmpl-off-"+id, "fa-tmpl-own-"+id
		featureAlertsKubectl(t, "set", "env", "-n", "gameplane-system", "deploy/gameplane-api", "GAMEPLANE_OFFICIAL_MODULE_SOURCE="+source)
		t.Cleanup(func() {
			featureAlertsKubectl(t, "set", "env", "-n", "gameplane-system", "deploy/gameplane-api", "GAMEPLANE_OFFICIAL_MODULE_SOURCE-")
			featureAlertsKubectl(t, "rollout", "status", "-n", "gameplane-system", "deploy/gameplane-api", "--timeout=3m")
		})
		featureAlertsKubectl(t, "rollout", "status", "-n", "gameplane-system", "deploy/gameplane-api", "--timeout=3m")
		admin := featureAdmin(t)
		featureAlertsApply(t, fmt.Sprintf(`apiVersion: gameplane.local/v1alpha1
kind: ModuleSource
metadata: {name: %s}
spec:
  type: oci
  refreshInterval: 10m
  oci:
    url: gameplane-nonexistent-registry.invalid:5000
    insecure: true
    modules: [{name: minecraft-java}]
`, source))
		tmpl := newBusyboxTemplate(official)
		tmpl.SetLabels(map[string]string{
			"gameplane.local/managed-by":    "Module",
			"gameplane.local/module-source": source,
			"gameplane.local/module-name":   "minecraft-java",
		})
		applyBusyboxResource(t, envInstance.Dyn.Resource(gameTemplateGVR), tmpl)
		applyBusyboxTemplate(t, custom)
		applyBusyboxGameServer(t, ocGamesNS, "fa-off-"+id, official)
		applyBusyboxGameServer(t, ocGamesNS, "fa-own-"+id, custom)
		if _, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(ocGamesNS).Patch(ctx, "fa-own-"+id, types.MergePatchType,
			[]byte(`{"spec":{"idle":{"wakeOnConnect":true}}}`), metav1.PatchOptions{}); err != nil {
			t.Fatalf("enable wake-on-connect: %v", err)
		}
		featureAlertsApply(t, fmt.Sprintf(`apiVersion: gameplane.local/v1alpha1
kind: BackupSchedule
metadata: {name: fa-sched-%s, namespace: %s}
spec:
  serverRef: {name: fa-own-%s}
  schedule: "0 3 * * *"
  suspend: true
  repoRef: {name: e2e-restic-creds, key: repo}
`, id, ocGamesNS, id))

		var report telemetryschema.Report
		envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
			var err error
			report, err = featureAlertsPreview(t, admin)
			if err != nil || report.Ext == nil {
				return false, fmt.Sprint(err)
			}
			return report.Ext.Games.Official["minecraft-java"] == 1, fmt.Sprintf("games = %+v", report.Ext.Games)
		})
		ext := report.Ext
		version := regexp.MustCompile(`^1\.\d+$`)
		nodes := featureAlertsKubectl(t, "get", "nodes", "-o", "name")
		if len(ext.Env.K8s) != 1 || !version.MatchString(ext.Env.K8s[0]) {
			t.Errorf("k8s = %v, want only major.minor", ext.Env.K8s)
		}
		if !slices.Equal(ext.Env.Distro, []string{"kind"}) || len(ext.Env.Arch) != 1 || ext.Env.Deployment != "cluster" ||
			ext.Env.Nodes != telemetryschema.NodeBand(len(strings.Fields(nodes))) {
			t.Errorf("env = %+v", ext.Env)
		}
		total := ext.Games.Custom
		for _, n := range ext.Games.Official {
			total += n
		}
		if ext.Games.Custom < 1 || total != report.Servers || len(ext.Games.Official) != 1 {
			t.Errorf("games = %+v for %d servers", ext.Games, report.Servers)
		}
		f := ext.Features
		if !f.WakeOnConnect || !f.Capture || !f.Backups || !f.SSO || f.AuditForwarding || f.DB != "sqlite" || f.Clusters == "" {
			t.Errorf("features = %+v", f)
		}
		body, err := json.Marshal(report)
		if err != nil {
			t.Fatal(err)
		}
		for _, private := range []string{"fa-own-" + id, custom, source} {
			if strings.Contains(string(body), private) {
				t.Errorf("the report names %q: %s", private, body)
			}
		}
	})

	t.Run("without a configured receiver the destination is the project receiver", func(t *testing.T) {
		// A fresh context per subtest: contextcheck flags a captured one.
		ctx := context.WithoutCancel(t.Context())
		// Consent off first, so nothing leaves the cluster.
		putTelemetryConsent(ctx, t, featureAdmin(t), false, false)
		admin := featureAdmin(t)
		featureAlertsWithoutReceiver(t, admin)
		view := getTelemetryView(ctx, t, admin)
		if view.Destination.Host == nil || *view.Destination.Host != "telemetry.gameplane.net" {
			t.Errorf("destination = %+v, want the project default", view.Destination)
		}
		if view.Consent.Basic || view.Consent.Extended {
			t.Errorf("consent = %+v, want off", view.Consent)
		}
	})
}
