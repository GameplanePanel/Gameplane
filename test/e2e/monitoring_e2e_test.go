//go:build e2e

package e2e

import (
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

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

// upgradeMonitoringAddon renders the monitoring add-on again after a change of
// the managed namespaces: it reads them from the main chart when it renders.
func upgradeMonitoringAddon(ctx context.Context, t *testing.T) {
	t.Helper()
	if out, err := addonHelm(ctx, "upgrade", monitoringRelease, addonChartDir(monitoringRelease),
		"--namespace", addonsNamespace, "--reuse-values", "--wait", "--timeout", "5m"); err != nil {
		t.Fatalf("upgrade the monitoring add-on: %v\n%s", err, out)
	}
}

// Dedicated serial bucket: real Prometheus Operator discovery and Cilium policy
// enforcement, with deterministic game readouts instead of an external module.
func TestMonitoring_DiscoveryPerformanceAndPolicy(t *testing.T) {
	ctx := t.Context()
	if _, err := envInstance.K8s.AppsV1().DaemonSets("kube-system").Get(ctx, "cilium", metav1.GetOptions{}); err != nil {
		t.Fatalf("monitoring requires enforcing Cilium: %v", err)
	}
	stamp := time.Now().UnixNano()
	otherTenant := fmt.Sprintf("gameplane-monitoring-%d", stamp)
	namespaces := envInstance.K8s.CoreV1().Namespaces()
	if _, err := namespaces.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: otherTenant}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = namespaces.Delete(context.Background(), otherTenant, metav1.DeleteOptions{}) })
	// The network-isolation suite shares the Prometheus bootstrap but first
	// exercises legacy policies. Install strict per-tenant policy only here.
	helmUpgradeReuseJSON(ctx, t, []string{"networkPolicies.probePorts=[]"},
		"operator.gameNamespaces[0]="+otherTenant, "networkPolicies.tenantIsolation=true",
		"networkPolicies.gameEgress.enabled=false", "networkPolicies.backupEgress.enabled=false")
	upgradeMonitoringAddon(ctx, t)
	port, stop := envInstance.PortForward(t, "monitoring", "svc/prometheus-operated", 9090)
	defer stop()
	client := &http.Client{Timeout: 10 * time.Second}
	query := func(expression string) (string, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/api/v1/query?query=%s", port, url.QueryEscape(expression)), nil)
		if err != nil {
			return "", err
		}
		response, err := client.Do(req)
		if err != nil {
			return "", err
		}
		defer response.Body.Close()
		var result struct {
			Status string `json:"status"`
			Data   struct {
				Result []struct {
					Value []json.RawMessage `json:"value"`
				} `json:"result"`
			} `json:"data"`
		}
		if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&result); err != nil {
			return "", err
		}
		if response.StatusCode != 200 || result.Status != "success" || len(result.Data.Result) != 1 || len(result.Data.Result[0].Value) != 2 {
			return "", fmt.Errorf("query %q returned status %s and %d results", expression, result.Status, len(result.Data.Result))
		}
		var value string
		err = json.Unmarshal(result.Data.Result[0].Value[1], &value)
		return value, err
	}
	waitQuery := func(expression, want string) {
		envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
			got, err := query(expression)
			return err == nil && got == want, fmt.Sprintf("%s: got %s want %s (%v)", expression, got, want, err)
		})
	}
	name := fmt.Sprintf("monitoring-%d", stamp)
	const gameCode = `from http.server import BaseHTTPRequestHandler,ThreadingHTTPServer
import json,pathlib,threading
value=pathlib.Path('/tmp/performance')
count=pathlib.Path('/tmp/performance-queries')
value.write_text('20')
heap=[]
count.write_text('0')
class Handler(BaseHTTPRequestHandler):
    def log_message(self,*args): pass
    def do_GET(self):
        if self.path=='/allocate': heap.append(bytearray(16*1024*1024))
        self.send_response(200); self.end_headers(); self.wfile.write(b'reachable\n')
    def do_POST(self):
        command=json.loads(self.rfile.read(int(self.headers.get('Content-Length','0')))).get('command','')
        if command=='stats':
            count.write_text(str(int(count.read_text())+1))
            output='TPS: '+value.read_text()+' Tick: 50'
        else: output='unavailable' if pathlib.Path('/tmp/players-unknown').exists() else '0 players online'
        self.send_response(200); self.end_headers(); self.wfile.write(json.dumps({'output':output}).encode())
threading.Thread(target=ThreadingHTTPServer(('127.0.0.1',25575),Handler).serve_forever,daemon=True).start()
ThreadingHTTPServer(('0.0.0.0',25566),Handler).serve_forever()
`
	tmpl := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "gameplane.local/v1alpha1", "kind": "GameTemplate", "metadata": map[string]any{"name": name}, "spec": map[string]any{
		"displayName": "Monitoring fixture", "game": "noop", "version": "1", "image": "python:3.14-alpine", "consoleMode": "rcon", "command": []any{"python", "-u", "-c"}, "args": []any{gameCode}, "sentinelIsolation": true,
		"ports": []any{map[string]any{"name": "game", "containerPort": int64(25566), "protocol": "TCP", "advertise": true}}, "rcon": map[string]any{"protocol": "rest", "port": int64(25575)},
		"capabilities": map[string]any{"status": map[string]any{"metrics": []any{
			map[string]any{"id": "tps", "displayName": "TPS", "command": "stats", "regex": `TPS: (?P<value>\S+)`, "performance": map[string]any{"signal": "tick_rate", "unit": "per_second", "degradedThreshold": "18"}},
			map[string]any{"id": "tick", "displayName": "Tick", "command": "stats", "regex": `Tick: (?P<value>\S+)`, "performance": map[string]any{"signal": "tick_duration", "unit": "milliseconds"}},
			map[string]any{"id": "display", "displayName": "Display only", "command": "stats", "regex": `TPS: (?P<value>\S+)`},
		}}},
	}}}
	if _, err := envInstance.Dyn.Resource(gameTemplateGVR).Create(ctx, tmpl, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = envInstance.Dyn.Resource(gameTemplateGVR).Delete(context.Background(), name, metav1.DeleteOptions{})
	})
	gs := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1", "kind": "GameServer",
		"metadata": map[string]any{"name": name, "namespace": ocGamesNS},
		"spec":     map[string]any{"templateRef": map[string]any{"name": name}, "networking": map[string]any{"expose": "ClusterIP"}},
	}}
	other := gs.DeepCopy()
	other.SetNamespace(otherTenant)
	if _, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(otherTenant).Create(ctx, other, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = envInstance.Dyn.Resource(gameServerGVR).Namespace(otherTenant).Delete(context.Background(), name, metav1.DeleteOptions{})
	})
	if _, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(ocGamesNS).Create(ctx, gs, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = envInstance.Dyn.Resource(gameServerGVR).Namespace(ocGamesNS).Delete(context.Background(), name, metav1.DeleteOptions{})
	})
	enableIsolatedFRP(t, ocGamesNS, name)
	selector := fmt.Sprintf(`namespace="gameplane-games",server="%s"`, name)
	waitQuery(`max(up{gameplane_component="agent",`+selector+`})`, "1")
	otherSelector := fmt.Sprintf(`namespace="%s",server="%s"`, otherTenant, name)
	waitQuery(`max(up{gameplane_component="agent",`+otherSelector+`})`, "1")
	// Invalidate the player response on one of two identically named games.
	waitQuery(`max(gameplane_agent_players_online{`+otherSelector+`})`, "0")
	if out, err := envInstance.Kubectl(ctx, "exec", "-n", otherTenant, name+"-0", "-c", "game", "--", "touch", "/tmp/players-unknown"); err != nil {
		t.Fatalf("invalidate player count: %v %s", err, out)
	}
	waitQuery(`absent(gameplane_agent_players_online{`+otherSelector+`})`, "1")
	waitQuery(`max(up{gameplane_component="agent",`+otherSelector+`})`, "1")
	waitQuery(`max(gameplane_agent_players_online{`+selector+`})`, "0")
	waitQuery(`max(gameplane_agent_performance_value{metric="tps",`+otherSelector+`})`, "20")
	waitQuery(`max(up{gameplane_component="tunnel",`+selector+`})`, "1")
	waitQuery(`max(gameplane_tunnel_ready{`+selector+`})`, "1")
	waitQuery(`max(gameplane_agent_performance_value{metric="tps",`+selector+`})`, "20")
	waitQuery(`max(gameplane_agent_performance_value{metric="tick",`+selector+`})`, "0.05")
	rssQuery := `max(gameplane_agent_memory_bytes{` + selector + `})`
	waitQuery(rssQuery+` > bool 0`, "1")
	baseline, err := query(rssQuery)
	if err != nil {
		t.Fatal(err)
	}
	rss, err := strconv.ParseFloat(baseline, 64)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := envInstance.Kubectl(ctx, "exec", "-n", ocGamesNS, name+"-0", "-c", "game", "--", "python", "-c", `import urllib.request; urllib.request.urlopen('http://127.0.0.1:25566/allocate').read()`); err != nil {
		t.Fatalf("allocate memory in game process: %v %s", err, out)
	}
	waitQuery(fmt.Sprintf(`%s > bool %.0f`, rssQuery, rss+8*1024*1024), "1")
	waitQuery(`count(gameplane_agent_performance_value{metric="display",`+selector+`}) or vector(0)`, "0")
	readCount := func() int {
		out, err := envInstance.Kubectl(ctx, "exec", "-n", ocGamesNS, name+"-0", "-c", "game", "--", "python", "-c", `from pathlib import Path; print(Path('/tmp/performance-queries').read_text())`)
		if err != nil {
			t.Fatal(err)
		}
		n, err := strconv.Atoi(strings.TrimSpace(out))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	pod, err := envInstance.K8s.CoreV1().Pods(ocGamesNS).Get(ctx, name+"-0", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	otherProbe := name + "-other"
	monitoringProbe(t, otherTenant, otherProbe)
	// Remove one tenant from PodMonitor discovery while its pod remains ready.
	monitors := envInstance.Dyn.Resource(schema.GroupVersionResource{Group: "monitoring.coreos.com", Version: "v1", Resource: "podmonitors"}).Namespace(addonsNamespace)
	monitor, err := monitors.Get(ctx, "gameplane-agent", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	names, _, err := unstructured.NestedStringSlice(monitor.Object, "spec", "namespaceSelector", "matchNames")
	if err != nil {
		t.Fatal(err)
	}
	patchNamespaces := func(ctx context.Context, namespaces []string) error {
		body, err := json.Marshal(map[string]any{"spec": map[string]any{"namespaceSelector": map[string]any{"matchNames": namespaces}}})
		if err != nil {
			return err
		}
		_, err = monitors.Patch(ctx, "gameplane-agent", types.MergePatchType, body, metav1.PatchOptions{})
		return err
	}
	t.Cleanup(func() { _ = patchNamespaces(context.Background(), names) })
	if err := patchNamespaces(ctx, []string{ocGamesNS}); err != nil {
		t.Fatal(err)
	}
	waitQuery(`absent(up{gameplane_component="agent",`+otherSelector+`})`, "1")
	if ready, err := envInstance.PodIsReady(ctx, otherTenant, name+"-0"); err != nil || !ready {
		t.Fatalf("missing target pod ready=%t err=%v", ready, err)
	}
	waitQuery(`max(up{gameplane_component="agent",`+selector+`})`, "1")
	if err := patchNamespaces(ctx, names); err != nil {
		t.Fatal(err)
	}
	waitQuery(`max(up{gameplane_component="agent",`+otherSelector+`})`, "1")
	approvedProbe := name + "-approved"
	monitoringProbe(t, "monitoring", approvedProbe)
	before := readCount()
	scrapeStart := time.Now()
	const scrapeMany = `import subprocess,sys
for _ in range(20):
    page=subprocess.run([sys.executable,'/monitoring/scrape.py',sys.argv[1]],check=True,capture_output=True,text=True).stdout
    assert 'gameplane_agent_performance_value' in page
`
	if out, err := envInstance.Kubectl(ctx, "exec", "-n", "monitoring", approvedProbe, "--", "python", "-c", scrapeMany, pod.Status.PodIP); err != nil {
		t.Fatalf("repeated direct scrape failed: %v %s", err, out)
	}
	// The network lets this Pod in; without the certificate the agent does not.
	if out, err := envInstance.Kubectl(ctx, "exec", "-n", "monitoring", approvedProbe, "--", "python", "/monitoring/scrape.py", pod.Status.PodIP, "NO_CERTIFICATE"); err == nil || !strings.Contains(out, "ALERT_BAD_CERTIFICATE") {
		t.Fatalf("scrape without a certificate: %v %s, want it refused for that reason", err, out)
	}
	if after := readCount(); after-before > int(time.Since(scrapeStart)/(30*time.Second))+1 {
		t.Fatalf("scrapes triggered RCON: %d -> %d", before, after)
	}
	for _, value := range []string{"0", "NaN", "20"} {
		if out, err := envInstance.Kubectl(ctx, "exec", "-n", ocGamesNS, name+"-0", "-c", "game", "--", "python", "-c", `from pathlib import Path; import sys; Path('/tmp/performance').write_text(sys.argv[1])`, value); err != nil {
			t.Fatalf("set measurement: %v %s", err, out)
		}
		if value == "NaN" {
			waitQuery(`max(gameplane_agent_performance_available{metric="tps",`+selector+`})`, "0")
			waitQuery(`count(gameplane_agent_performance_value{metric="tps",`+selector+`}) or vector(0)`, "0")
		} else {
			waitQuery(`max(gameplane_agent_performance_value{metric="tps",`+selector+`})`, value)
		}
	}
	// A successful Prometheus query is not proof of policy enforcement. Revoke
	// exactly the chart's scrape exception, observe scrape loss, then restore.
	policy, err := envInstance.K8s.NetworkingV1().NetworkPolicies(ocGamesNS).Get(ctx, "allow-prometheus-to-agent", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := envInstance.K8s.NetworkingV1().NetworkPolicies(ocGamesNS).Delete(ctx, policy.Name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	policy.ResourceVersion = ""
	policy.UID = ""
	t.Cleanup(func() {
		_, _ = envInstance.K8s.NetworkingV1().NetworkPolicies(ocGamesNS).Create(context.Background(), policy, metav1.CreateOptions{})
	})
	waitQuery(`max(up{gameplane_component="agent",`+selector+`})`, "0")
	if _, err := envInstance.K8s.NetworkingV1().NetworkPolicies(ocGamesNS).Create(ctx, policy, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	waitQuery(`max(up{gameplane_component="agent",`+selector+`})`, "1")
	// The system namespace is deliberately outside the monitoring selector.
	probeName := name + "-probe"
	monitoringProbe(t, ocNS, probeName)
	// A connection is enough: the certificate is asked for only after it.
	const denied = `import socket,sys
try:
    socket.create_connection((sys.argv[1],9090),timeout=2).close()
    print('ALLOWED')
except OSError:
    print('DENIED')
`
	for namespace, probe := range map[string]string{ocNS: probeName, otherTenant: otherProbe} {
		out, err := envInstance.Kubectl(ctx, "exec", "-n", namespace, probe, "--", "python", "-c", denied, pod.Status.PodIP)
		if err != nil || strings.TrimSpace(out) != "DENIED" {
			t.Fatalf("unapproved namespace %s reached metrics, or probe failed: %v %s", namespace, err, out)
		}
	}
}

// monitoringProbe runs a Pod with a monitoring certificate and scrape.py.
func monitoringProbe(t *testing.T, namespace, name string) {
	t.Helper()
	createMonitoringSecret(t, namespace, name, map[string]string{"scrape.py": agentScrape})
	probe := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}, Spec: corev1.PodSpec{RestartPolicy: corev1.RestartPolicyNever, Containers: []corev1.Container{{Name: "probe", Image: "python:3.14-alpine", Command: []string{"python", "-c", "import time; time.sleep(900)"}}}}}
	nonRoot, no, uid := true, false, int64(65532)
	probe.Spec.AutomountServiceAccountToken = &no
	probe.Spec.SecurityContext = &corev1.PodSecurityContext{RunAsNonRoot: &nonRoot, RunAsUser: &uid, SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}}
	probe.Spec.Containers[0].SecurityContext = &corev1.SecurityContext{AllowPrivilegeEscalation: &no, Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}}
	probe.Spec.Containers[0].VolumeMounts = []corev1.VolumeMount{{Name: "monitoring", MountPath: "/monitoring", ReadOnly: true}}
	probe.Spec.Volumes = []corev1.Volume{{Name: "monitoring", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: name}}}}
	if _, err := envInstance.K8s.CoreV1().Pods(namespace).Create(t.Context(), probe, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = envInstance.K8s.CoreV1().Pods(namespace).Delete(context.Background(), name, metav1.DeleteOptions{})
	})
	envInstance.Eventually(t, time.Minute, func() (bool, string) {
		ready, err := envInstance.PodIsReady(t.Context(), namespace, name)
		return ready, fmt.Sprint(err)
	})
}
