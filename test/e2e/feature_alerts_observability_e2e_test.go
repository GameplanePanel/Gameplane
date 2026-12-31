//go:build e2e

package e2e

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// featureAlertsScrape returns a function that reads /metrics of a port.
func featureAlertsScrape(t *testing.T, ns, target string, port int) func() string {
	t.Helper()
	local, stop := detachedPortForward(context.WithoutCancel(t.Context()), t, ns, target, port)
	t.Cleanup(stop)
	return func() string {
		t.Helper()
		status, body := featureAlertsGet(t, fmt.Sprintf("http://127.0.0.1:%d/metrics", local), "")
		if status != http.StatusOK {
			t.Fatalf("GET %s /metrics = %d", target, status)
		}
		return body
	}
}

// featureAlertsSeriesWait waits until the scrape holds a sample of every
// series; a series is a metric name followed by label substrings.
func featureAlertsSeriesWait(t *testing.T, scrape func() string, series ...[]string) {
	t.Helper()
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		body := scrape()
		for _, s := range series {
			if _, ok := featureAlertsSeries(body, s[0], s[1:]...); !ok {
				return false, "no sample of " + strings.Join(s, " ")
			}
		}
		return true, ""
	})
}

// TestFeatureAlerts_Metrics scrapes the API, operator and agent.
func TestFeatureAlerts_Metrics(t *testing.T) {
	t.Parallel()
	admin := featureAdmin(t)
	id := featureAlertsID()
	template, server, schedule := "fa-mt-"+id, "fa-ms-"+id, "fa-mb-"+id
	applyBusyboxTemplate(t, template)
	applyBusyboxGameServer(t, ocGamesNS, server, template)
	featureAlertsApply(t, fmt.Sprintf(`apiVersion: gameplane.local/v1alpha1
kind: BackupSchedule
metadata: {name: %s, namespace: %s}
spec:
  serverRef: {name: %s}
  schedule: "0 3 * * *"
  repoRef: {name: e2e-restic-creds, key: repo}
`, schedule, ocGamesNS, server))

	t.Run("API request, latency, stream and database pool series", func(t *testing.T) {
		featureAlertsDo(t, admin, http.MethodGet, "/admin/config/", nil, http.StatusOK)
		featureAlertsSeriesWait(t, featureAlertsScrape(t, "gameplane-system", "deploy/gameplane-api", 9090),
			[]string{"gameplane_api_http_requests_total", `method="GET"`, `code="200"`},
			[]string{"gameplane_api_http_request_duration_seconds_bucket", `le="`},
			[]string{"gameplane_api_http_requests_in_flight"},
			[]string{"gameplane_api_open_streams"},
			[]string{"gameplane_api_build_info"},
			[]string{"go_sql_open_connections", `db_name="gameplane"`})
	})

	t.Run("operator controller-runtime, fleet and backup-schedule series", func(t *testing.T) {
		scrape := featureAlertsScrape(t, "gameplane-system", "deploy/gameplane-operator", 8080)
		own := []string{"gameplane_backup_schedule_next_run_timestamp_seconds", `schedule="` + schedule + `"`, `server="` + server + `"`}
		featureAlertsSeriesWait(t, scrape, own,
			[]string{"controller_runtime_reconcile_total", `controller="gameserver"`},
			[]string{"gameplane_gameserver_phase", `server="` + server + `"`, `template="` + template + `"`},
			[]string{"gameplane_gameservers"},
			[]string{"gameplane_operator_build_info"})
		if next, _ := featureAlertsSeries(scrape(), own[0], own[1:]...); next <= float64(time.Now().Unix()) {
			t.Errorf("next run = %v, want a time in the future", next)
		}
		if _, err := envInstance.Dyn.Resource(backupScheduleGVR).Namespace(ocGamesNS).Patch(t.Context(), schedule, types.MergePatchType,
			[]byte(`{"spec":{"suspend":true}}`), metav1.PatchOptions{}); err != nil {
			t.Fatalf("suspend the schedule: %v", err)
		}
		envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
			body := scrape()
			_, next := featureAlertsSeries(body, own[0], own[1:]...)
			suspended, _ := featureAlertsSeries(body, "gameplane_backup_schedule_suspended", `schedule="`+schedule+`"`)
			return !next && suspended == 1, fmt.Sprintf("next run present=%v suspended=%v", next, suspended)
		})
	})

	t.Run("agent series on the game pod", func(t *testing.T) {
		envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
			ready, err := envInstance.PodIsReady(t.Context(), ocGamesNS, server+"-0")
			return ready, fmt.Sprint(err)
		})
		featureAlertsSeriesWait(t, featureAlertsScrape(t, ocGamesNS, "pod/"+server+"-0", 9090),
			[]string{"gameplane_agent_memory_bytes", `server="` + server + `"`, `namespace="` + ocGamesNS + `"`},
			[]string{"gameplane_agent_disk_used_bytes", `template="` + template + `"`})
	})
}

// featureAlertsLogs calls the system log endpoint.
func featureAlertsLogs(ctx context.Context, t *testing.T, c *APIClient, path string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/admin/system-logs/"+path, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		t.Fatalf("GET system logs %s: %v", path, err)
	}
	return resp
}

// TestFeatureAlerts_SystemLogs reads the API and operator logs through the API.
func TestFeatureAlerts_SystemLogs(t *testing.T) {
	t.Parallel()
	admin := featureAdmin(t)

	t.Run("the raw download is the pod's own log, bounded by tailLines", func(t *testing.T) {
		for _, component := range []string{"api", "operator"} {
			resp := featureAlertsLogs(t.Context(), t, admin, component+"?tailLines=20")
			raw, err := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if err != nil || resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/plain") {
				t.Fatalf("%s logs = %d %q: %v", component, resp.StatusCode, resp.Header.Get("Content-Type"), err)
			}
			pod := resp.Header.Get("X-Gameplane-Pod")
			if !strings.HasPrefix(pod, "gameplane-"+component+"-") {
				t.Fatalf("%s logs came from pod %q", component, pod)
			}
			lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
			if lines[0] == "" || len(lines) > 20 {
				t.Fatalf("%s: %d lines for tailLines=20", component, len(lines))
			}
			own := featureAlertsKubectl(t, "logs", "-n", "gameplane-system", pod, "--timestamps", "--tail=2000")
			for _, line := range lines {
				if !strings.Contains(own, line) {
					t.Errorf("%s: line is not in the pod's log: %q", component, line)
				}
			}
		}
	})

	t.Run("unknown components and pods are refused", func(t *testing.T) {
		featureAlertsDo(t, admin, http.MethodGet, "/admin/system-logs/agent", nil, http.StatusBadRequest)
		featureAlertsDo(t, admin, http.MethodGet, "/admin/system-logs/api?pod=nope", nil, http.StatusNotFound)
	})

	t.Run("a viewer cannot read them", func(t *testing.T) {
		user, password, _ := envInstance.CreateUser(t, admin, "viewer", "fa-logs")
		viewer := envInstance.cleanupAPIClient(t, user, password)
		featureAlertsDo(t, viewer, http.MethodGet, "/admin/system-logs/api", nil, http.StatusForbidden)
	})

	t.Run("follow streams new lines and counts as an open stream", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
		defer cancel()
		resp := featureAlertsLogs(ctx, t, admin, "operator?"+url.Values{"follow": {"true"}, "tailLines": {"1"}}.Encode())
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("follow = %d", resp.StatusCode)
		}
		scrape := featureAlertsScrape(t, "gameplane-system", "deploy/gameplane-api", 9090)
		if streams, _ := featureAlertsSeries(scrape(), "gameplane_api_open_streams"); streams < 1 {
			t.Errorf("open streams = %v while following", streams)
		}
		// Something new for the operator to log: an unreachable source.
		source := "fa-logsource-" + featureAlertsID()
		featureAlertsApply(t, fmt.Sprintf(`apiVersion: gameplane.local/v1alpha1
kind: ModuleSource
metadata: {name: %s}
spec:
  type: oci
  refreshInterval: 10m
  oci:
    url: gameplane-nonexistent-registry.invalid:5000
    insecure: true
    modules: [{name: fa-none}]
`, source))
		lines := bufio.NewScanner(resp.Body)
		lines.Buffer(nil, 1<<20)
		for lines.Scan() {
			if strings.Contains(lines.Text(), source) {
				return
			}
		}
		t.Errorf("the followed stream never showed %s: %v", source, lines.Err())
	})
}

// featureAlertsPrometheus reads one Prometheus API path into out.
func featureAlertsPrometheus(t *testing.T, port int, path string, out any) {
	t.Helper()
	status, body := featureAlertsGet(t, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), "")
	if status != http.StatusOK {
		t.Fatalf("GET %s = %d %s", path, status, body)
	}
	if err := json.Unmarshal([]byte(body), out); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
}

// TestFeatureAlerts_MonitoringObjects needs deploy/kind/monitoring.sh. Not
// parallel: it upgrades the receiver add-on.
func TestFeatureAlerts_MonitoringObjects(t *testing.T) {
	ctx := context.WithoutCancel(t.Context())
	if out, err := envInstance.Kubectl(ctx, "get", "statefulset/prometheus-gameplane", "-n", "monitoring"); err != nil {
		t.Fatalf("this test needs deploy/kind/monitoring.sh to have run: %v\n%s", err, out)
	}
	secret := "fa-receiver-token-" + featureAlertsID()
	featureAlertsKubectl(t, "create", "secret", "generic", secret, "-n", "gameplane-system", "--from-literal=token="+telemetryDashToken)
	t.Cleanup(func() {
		_, _ = envInstance.Kubectl(ctx, "delete", "secret", secret, "-n", "gameplane-system", "--ignore-not-found")
	})
	// The receiver's ServiceMonitor exists only with a dashboard token.
	featureAddon(t, receiverRelease, "dashboard.tokenSecretRef.name="+secret+
		",serviceMonitor.enabled=true,serviceMonitor.labels.monitoring=gameplane"+
		`,serviceMonitor.scrapeNamespaceSelector.matchLabels.kubernetes\.io/metadata\.name=monitoring`)
	port, stop := detachedPortForward(ctx, t, "monitoring", "svc/prometheus-operated", 9090)
	t.Cleanup(stop)

	t.Run("Prometheus scrapes the API, operator and receiver through ServiceMonitors", func(t *testing.T) {
		for _, component := range []string{"api", "operator", "telemetry-receiver"} {
			query := url.Values{"query": {`up{gameplane_component="` + component + `"}`}}.Encode()
			envInstance.Eventually(t, 4*time.Minute, func() (bool, string) {
				var out struct {
					Data struct {
						Result []struct {
							Value []any `json:"value"`
						} `json:"result"`
					} `json:"data"`
				}
				featureAlertsPrometheus(t, port, "/api/v1/query?"+query, &out)
				up := len(out.Data.Result) > 0
				for _, r := range out.Data.Result {
					up = up && len(r.Value) == 2 && r.Value[1] == "1"
				}
				return up, component + " is not up: " + strconv.Itoa(len(out.Data.Result)) + " targets"
			})
		}
	})

	t.Run("the PrometheusRule groups are loaded and evaluate", func(t *testing.T) {
		envInstance.Eventually(t, 4*time.Minute, func() (bool, string) {
			var out struct {
				Data struct {
					Groups []struct {
						Name  string `json:"name"`
						Rules []struct {
							Name   string `json:"name"`
							State  string `json:"state"`
							Health string `json:"health"`
						} `json:"rules"`
					} `json:"groups"`
				} `json:"data"`
			}
			featureAlertsPrometheus(t, port, "/api/v1/rules", &out)
			groups := map[string]bool{}
			states := map[string]string{}
			for _, g := range out.Data.Groups {
				groups[g.Name] = true
				for _, r := range g.Rules {
					if r.Health != "ok" {
						return false, "rule " + r.Name + " health " + r.Health
					}
					states[r.Name] = r.State
				}
			}
			for _, name := range []string{"operator", "fleet", "workloads", "api", "platform"} {
				if !groups["gameplane."+name] {
					return false, "group gameplane." + name + " is not loaded"
				}
			}
			return states["GameplaneAPIDown"] == "inactive" && states["GameplaneOperatorDown"] == "inactive",
				fmt.Sprintf("APIDown %q OperatorDown %q", states["GameplaneAPIDown"], states["GameplaneOperatorDown"])
		})
	})

	t.Run("a Grafana sidecar imports the six dashboards", func(t *testing.T) {
		// A fresh context per subtest: contextcheck flags a captured one.
		ctx := context.WithoutCancel(t.Context())
		featureAlertsApply(t, featureAlertsFixture(t, "grafana.yaml"))
		const ns = "feature-alerts-grafana"
		featureAlertsKubectl(t, "rollout", "status", "-n", ns, "deploy/grafana", "--timeout=5m")
		grafana, stopGrafana := detachedPortForward(ctx, t, ns, "deploy/grafana", 3000)
		defer stopGrafana()
		envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
			status, body := featureAlertsGet(t, fmt.Sprintf("http://127.0.0.1:%d/api/search?type=dash-db", grafana), "")
			for _, uid := range []string{"api", "backups", "operator", "overview", "servers", "workloads"} {
				if !strings.Contains(body, `"uid":"gameplane-`+uid+`"`) {
					return false, fmt.Sprintf("no dashboard gameplane-%s: %d %s", uid, status, body)
				}
			}
			return true, ""
		})
	})
}
