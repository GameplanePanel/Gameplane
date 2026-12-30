//go:build e2e

package e2e

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// TestAddon_NetworkRules checks the network rules that add-on charts bring
// along (spec 058, FR-011), on the enforcing CNI of this bucket. Each port is
// open to the component that uses it and closed to a Pod with the same labels
// in another namespace, and the main chart has no rule for an add-on that is
// not installed. The telemetry receiver is part of the bucket's install.
func TestAddon_NetworkRules(t *testing.T) {
	const connect = `nc -w 3 "$1" "$2" </dev/null`
	ctx := t.Context()
	policies := func() []string {
		list, err := envInstance.K8s.NetworkingV1().NetworkPolicies(addonsNamespace).List(ctx, metav1.ListOptions{})
		if err != nil {
			t.Fatalf("list the network policies: %v", err)
		}
		var names []string
		for _, policy := range list.Items {
			names = append(names, policy.Name)
		}
		return names
	}
	addonRules := []string{"gameplane-audit-syslog-bridge", "gameplane-dns-hub", "gameplane-dns-rfc2136"}
	for _, name := range policies() {
		if slices.Contains(addonRules, name) {
			t.Fatalf("network policy %s exists without its add-on", name)
		}
	}

	stamp := time.Now().UnixNano()
	outside := "default"
	// Never ready, so no Service sends the component's traffic to a probe.
	unready := &corev1.Probe{ProbeHandler: corev1.ProbeHandler{Exec: &corev1.ExecAction{Command: []string{"false"}}}}
	probe := func(namespace, component string) string {
		return isolationPod(t, namespace, fmt.Sprintf("e2e-addon-net-%s-%d", strings.TrimPrefix(component, "gameplane-"), stamp),
			map[string]string{"app.kubernetes.io/name": component}, unready)
	}
	podIP := func(component string) string {
		var ip string
		envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
			pods, err := envInstance.K8s.CoreV1().Pods(addonsNamespace).List(ctx, metav1.ListOptions{LabelSelector: "app.kubernetes.io/name=" + component})
			if err != nil {
				return false, err.Error()
			}
			for _, pod := range pods.Items {
				ready := slices.ContainsFunc(pod.Status.Conditions, func(c corev1.PodCondition) bool {
					return c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue
				})
				if ready && pod.DeletionTimestamp == nil {
					ip = pod.Status.PodIP
				}
			}
			return ip != "", "no ready Pod of " + component
		})
		return ip
	}

	for _, add := range []struct{ release, values string }{
		{"gameplane-audit-syslog-bridge", "syslog.addr=e2e-addon-net-syslog.invalid:514"},
		{"gameplane-dns", "clusterID=e2e-addon-net,managers.rfc2136.enabled=true"},
	} {
		uninstallAddonAfter(t, add.release, addonsNamespace)
		upgradeAddon(t, add.release, addonsNamespace, add.values)
	}
	for _, name := range addonRules {
		if !slices.Contains(policies(), name) {
			t.Fatalf("network policies = %v, want %s from its add-on", policies(), name)
		}
	}

	stranger := probe(addonsNamespace, "e2e-addon-net-stranger")
	clients := map[string][2]string{}
	for _, component := range []string{"gameplane-api", "gameplane-dns-hub"} {
		clients[component] = [2]string{probe(addonsNamespace, component), probe(outside, component)}
	}
	for _, path := range []struct{ client, server, port string }{
		{"gameplane-api", receiverRelease, "8080"},
		{"gameplane-api", "gameplane-audit-syslog-bridge", "8514"},
		{"gameplane-dns-hub", "gameplane-dns-rfc2136", "8443"},
	} {
		ip := podIP(path.server)
		isolationAttempt(t, addonsNamespace, clients[path.client][0], true, connect, ip, path.port)
		isolationAttempt(t, outside, clients[path.client][1], false, connect, ip, path.port)
		isolationAttempt(t, addonsNamespace, stranger, false, connect, ip, path.port)
	}
}
