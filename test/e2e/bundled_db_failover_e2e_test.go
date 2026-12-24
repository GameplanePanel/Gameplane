//go:build e2e

package e2e

import (
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// bundledDBNodeOf returns the machine a database Pod runs on.
func bundledDBNodeOf(t *testing.T, podName string) string {
	t.Helper()
	for _, pod := range bundledDBPods(t, bundledDBNamespace) {
		if pod.Name == podName {
			return pod.Spec.NodeName
		}
	}
	t.Fatalf("database Pod %s not found", podName)
	return ""
}

// TestBundledDB_SurvivesLosingCopies creates users without pause while the
// main copy's process is killed, while its machine is stopped, and while two
// of three copies are gone (spec 055 US1, FR-028). No confirmed user may be
// lost. Writes return within 30 seconds of a killed process (SC-002) and
// within 3 minutes of a lost machine (SC-003). With two copies gone no write
// is confirmed, and writes return once one copy is back.
func TestBundledDB_SurvivesLosingCopies(t *testing.T) {
	requireBundledDB(t)
	ctx := t.Context()
	bundledDBWaitHealthy(t, bundledDBNamespace, 3, 5*time.Minute)
	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	admin := envInstance.APIClient(t, adminUsername, adminPassword)
	defer admin.Close()
	stable := bundledDBServiceClient(t, admin)

	const prefix = "bdb-failover"
	writer := startBundledDBWriter(t, stable, prefix)
	writer.waitForWrites(t, 5, time.Minute)
	writer.resetLongest()

	// 1. The main copy's Pod is killed.
	killed := bundledDBPrimary(t)
	if out, err := envInstance.Kubectl(ctx, "delete", "pod", "-n", bundledDBNamespace, killed, "--grace-period=0", "--force"); err != nil {
		t.Fatalf("kill main copy: %v: %s", err, out)
	}
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		current := bundledDBPrimary(t)
		return current != killed, "main copy is still " + current
	})
	writer.waitForWrites(t, 5, 2*time.Minute)
	if gap := writer.resetLongest(); gap > 30*time.Second {
		t.Errorf("after a killed main copy, writes stopped for %s, want at most 30s", gap.Round(time.Second))
	} else {
		t.Logf("killed main copy: writes stopped for %s", gap.Round(time.Second))
	}
	bundledDBWaitHealthy(t, bundledDBNamespace, 3, 5*time.Minute)

	// 2. The machine of the main copy stops.
	lost := bundledDBNodeOf(t, bundledDBPrimary(t))
	uncordon := bundledDBKeepAPIOff(t, lost)
	writer.waitForWrites(t, 5, time.Minute)
	writer.resetLongest()
	resume := bundledDBPauseNode(t, lost)
	writer.waitForWrites(t, 5, 5*time.Minute)
	if gap := writer.resetLongest(); gap > 3*time.Minute {
		t.Errorf("after a lost machine, writes stopped for %s, want at most 3m", gap.Round(time.Second))
	} else {
		t.Logf("lost machine: writes stopped for %s", gap.Round(time.Second))
	}
	resume()
	uncordon()
	bundledDBWaitHealthy(t, bundledDBNamespace, 3, 8*time.Minute)

	// 3. Both other copies are gone: the one that is left must not confirm
	// a write that exists nowhere else.
	primary := bundledDBPrimary(t)
	var others []string
	for _, pod := range bundledDBPods(t, bundledDBNamespace) {
		if pod.Name != primary {
			others = append(others, pod.Spec.NodeName)
		}
	}
	if len(others) != 2 || others[0] == others[1] || others[0] == bundledDBNodeOf(t, primary) || others[1] == bundledDBNodeOf(t, primary) {
		t.Fatalf("copies are not on three machines: main copy on %s, others on %v", bundledDBNodeOf(t, primary), others)
	}
	uncordon = bundledDBKeepAPIOff(t, others...)
	writer.waitForWrites(t, 5, time.Minute)
	resumeFirst := bundledDBPauseNode(t, others[0])
	resumeSecond := bundledDBPauseNode(t, others[1])
	// Requests that were on their way when the copies stopped can still end.
	time.Sleep(10 * time.Second)
	before := writer.count()
	time.Sleep(30 * time.Second)
	if after := writer.count(); after != before {
		t.Errorf("%d writes were confirmed with two of three copies gone", after-before)
	}
	resumeFirst()
	writer.waitForWrites(t, 5, 5*time.Minute)
	resumeSecond()
	uncordon()
	bundledDBWaitHealthy(t, bundledDBNamespace, 3, 8*time.Minute)

	// Nodes that were away must be Ready again before the next test.
	envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
		nodes, err := envInstance.K8s.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
		if err != nil {
			return false, err.Error()
		}
		for _, node := range nodes.Items {
			for _, cond := range node.Status.Conditions {
				if cond.Type == corev1.NodeReady && cond.Status != corev1.ConditionTrue {
					return false, node.Name + " is not Ready"
				}
			}
		}
		return true, ""
	})
	writer.verifyStored(t, prefix)
}
