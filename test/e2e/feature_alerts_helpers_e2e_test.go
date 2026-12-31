//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Helpers for the TestFeatureAlerts_ tests.

// featureAlertsID is a short suffix that keeps object names unique per run.
func featureAlertsID() string {
	return strconv.FormatInt(time.Now().UnixNano()%1_000_000_000, 36)
}

// featureAlertsDo sends one API request and requires the given status.
func featureAlertsDo(t *testing.T, c *APIClient, method, path string, body any, want int) []byte {
	t.Helper()
	resp, raw, err := c.Do(method, path, body)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != want {
		t.Fatalf("%s %s = %d %s, want %d", method, path, resp.StatusCode, raw, want)
	}
	return raw
}

// featureAlertsGet reads a URL outside the API client and returns the status
// and body. token, when set, is sent as a Bearer token.
func featureAlertsGet(t *testing.T, url, token string) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatalf("new request %s: %v", url, err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s: %v", url, err)
	}
	return resp.StatusCode, string(raw)
}

// featureAlertsSeries sums the samples of one metric whose label set contains
// every one of labels, and reports whether there was any.
func featureAlertsSeries(metrics, name string, labels ...string) (float64, bool) {
	var total float64
	found := false
next:
	for _, line := range strings.Split(metrics, "\n") {
		if !strings.HasPrefix(line, name+"{") && !strings.HasPrefix(line, name+" ") {
			continue
		}
		for _, label := range labels {
			if !strings.Contains(line, label) {
				continue next
			}
		}
		fields := strings.Fields(line)
		if v, err := strconv.ParseFloat(fields[len(fields)-1], 64); err == nil {
			total, found = total+v, true
		}
	}
	return total, found
}

// featureAlertsKubectl runs kubectl and fails the test on an error.
func featureAlertsKubectl(t *testing.T, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 5*time.Minute)
	defer cancel()
	out, err := envInstance.Kubectl(ctx, args...)
	if err != nil {
		t.Fatalf("kubectl %v: %v\n%s", args, err, out)
	}
	return out
}

// featureAlertsApply applies a manifest and deletes it when the test ends.
func featureAlertsApply(t *testing.T, manifest string) {
	t.Helper()
	cleanup := context.WithoutCancel(t.Context())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(cleanup, 3*time.Minute)
		defer cancel()
		_, _ = envInstance.KubectlWithStdin(ctx, manifest, "delete", "-f", "-", "--ignore-not-found")
	})
	if out, err := envInstance.KubectlWithStdin(t.Context(), manifest, "apply", "-f", "-"); err != nil {
		t.Fatalf("apply: %v\n%s", err, out)
	}
}

// featureAlertsFixture reads a file of testdata/features/alerts.
func featureAlertsFixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/features/alerts/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// featureAlertsRecord is one request the sink fixture received.
type featureAlertsRecord struct {
	Proto   string            `json:"proto"`
	Path    string            `json:"path"`
	Headers map[string]string `json:"headers"`
	Body    string            `json:"body"`
	Port    int               `json:"port"`
	TLS     bool              `json:"tls"`
	User    string            `json:"user"`
	Sender  string            `json:"sender"`
	To      []string          `json:"to"`
	Data    string            `json:"data"`
	At      float64           `json:"at"`
}

const featureAlertsSinkHost = "feature-alerts-sink.gameplane-system.svc"

// featureAlertsStartSink deploys the sink fixture.
func featureAlertsStartSink(t *testing.T) {
	t.Helper()
	featureAlertsApply(t, featureAlertsFixture(t, "sink.yaml"))
	featureAlertsKubectl(t, "rollout", "status", "-n", "gameplane-system", "deploy/feature-alerts-sink", "--timeout=3m")
}

// featureAlertsSinkRecords returns what the sink received that match accepts.
func featureAlertsSinkRecords(t *testing.T, match func(featureAlertsRecord) bool) []featureAlertsRecord {
	t.Helper()
	out := featureAlertsKubectl(t, "logs", "-n", "gameplane-system", "deploy/feature-alerts-sink", "--tail=-1")
	var records []featureAlertsRecord
	for _, line := range strings.Split(out, "\n") {
		var r featureAlertsRecord
		if json.Unmarshal([]byte(line), &r) == nil && match(r) {
			records = append(records, r)
		}
	}
	return records
}

// featureAlertsSinkWait waits for at least one matching request.
func featureAlertsSinkWait(t *testing.T, what string, match func(featureAlertsRecord) bool) []featureAlertsRecord {
	t.Helper()
	var records []featureAlertsRecord
	envInstance.Eventually(t, 4*time.Minute, func() (bool, string) {
		records = featureAlertsSinkRecords(t, match)
		return len(records) > 0, "sink has not received " + what
	})
	return records
}

// featureAlertsPost matches an https request on path whose body holds every
// one of parts.
func featureAlertsPost(path string, parts ...string) func(featureAlertsRecord) bool {
	return func(r featureAlertsRecord) bool {
		if r.Proto != "http" || r.Path != path {
			return false
		}
		for _, p := range parts {
			if !strings.Contains(r.Body, p) {
				return false
			}
		}
		return true
	}
}
