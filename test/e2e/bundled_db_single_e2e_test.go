//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	// Memory at rest of the database with CloudNativePG (spec 055, SC-006).
	bundledDBOneCopyMemory    = 150 << 20
	bundledDBThreeCopyMemory  = 350 << 20
	bundledDBOperatorSelector = "app.kubernetes.io/name=cloudnative-pg"
	bundledDBUsersFingerprint = "SELECT md5(string_agg(username || ':' || pw_hash || ':' || role, ',' ORDER BY id)) FROM users"
)

// bundledDBPanel is a panel-only release with the bundled database in a
// namespace of its own, beside the release the cluster was created with.
type bundledDBPanel struct {
	t         *testing.T
	namespace string
	base      []string
}

// newBundledDBPanel prepares the release named like its namespace. The cleanup
// removes it and the namespace, and with that the database that
// `helm uninstall` keeps.
func newBundledDBPanel(t *testing.T, namespace string) *bundledDBPanel {
	t.Helper()
	tag := envInstance.Tag
	if tag == "" {
		tag = "e2e"
	}
	chart, err := findRepoRel("charts/gameplane")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() && os.Getenv("GITHUB_ACTIONS") == "true" {
			return // kept for the workflow's failure dump
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		_ = exec.CommandContext(ctx, "helm", "uninstall", namespace, "--namespace", namespace,
			"--kube-context", envInstance.Context, "--wait", "--timeout", "2m").Run()
		_ = envInstance.K8s.CoreV1().Namespaces().Delete(ctx, namespace, metav1.DeleteOptions{})
	})
	return &bundledDBPanel{t: t, namespace: namespace, base: []string{namespace, chart,
		"--namespace", namespace, "--kube-context", envInstance.Context,
		"--set", "image.registry=gameplane-test,image.tag=" + tag + ",operator.enabled=false,api.standalone=true,web.enabled=false,ingress.enabled=false,crds.autoApply.enabled=false",
		"--set", "api.db.driver=postgres", "--wait", "--timeout", "10m"}}
}

// helm installs or upgrades the release with the given extra arguments. Every
// call names all of its values, so a value left out is back at the default.
func (p *bundledDBPanel) helm(verb string, more ...string) {
	p.t.Helper()
	args := append(append([]string{verb}, p.base...), more...)
	if out, err := exec.CommandContext(p.t.Context(), "helm", args...).CombinedOutput(); err != nil {
		p.t.Fatalf("helm %s %v: %v: %s", verb, more, err, out)
	}
}

// bootstrapAdmin creates the first administrator, so the database holds a row
// to compare later.
func (p *bundledDBPanel) bootstrapAdmin() {
	p.t.Helper()
	out, err := envInstance.KubectlWithStdin(p.t.Context(), recoveryRandom(p.t)+"\n",
		"exec", "-i", "-n", p.namespace, "deploy/gameplane-api", "-c", "api", "--",
		"/api", "bootstrap-admin", "--username=admin", "--password-stdin", "--force")
	if err != nil {
		p.t.Fatalf("bootstrap the administrator: %v: %s", err, out)
	}
}

// usersOnEveryCopy returns the fingerprint of the users table, read on each of
// the want copies, and fails when a copy holds something else.
func (p *bundledDBPanel) usersOnEveryCopy(want int) string {
	t := p.t
	t.Helper()
	var fingerprint string
	envInstance.Eventually(t, 5*time.Minute, func() (bool, string) {
		pods := bundledDBPods(t, p.namespace)
		if len(pods) != want {
			return false, fmt.Sprintf("%d database Pods, want %d", len(pods), want)
		}
		seen := map[string]string{}
		for _, pod := range pods {
			out, err := bundledDBQuery(t.Context(), p.namespace, pod.Name, bundledDBUsersFingerprint)
			if err != nil || out == "" {
				return false, fmt.Sprintf("users on %s: %q (%v)", pod.Name, out, err)
			}
			seen[pod.Name] = out
			fingerprint = out
		}
		for name, got := range seen {
			if got != fingerprint {
				return false, fmt.Sprintf("copy %s holds other users than the rest: %v", name, seen)
			}
		}
		return true, ""
	})
	return fingerprint
}

// bundledDBMemory adds up the working memory of the database copies in
// namespace and of CloudNativePG, as the kubelet of each node reports it.
func bundledDBMemory(t *testing.T, namespace string) (int64, error) {
	t.Helper()
	ctx := t.Context()
	wanted := map[string]bool{}
	for _, pod := range bundledDBPods(t, namespace) {
		wanted[pod.Namespace+"/"+pod.Name] = true
	}
	copies := len(wanted)
	operators, err := envInstance.K8s.CoreV1().Pods(metav1.NamespaceAll).List(ctx, metav1.ListOptions{LabelSelector: bundledDBOperatorSelector})
	if err != nil {
		return 0, fmt.Errorf("list CloudNativePG Pods: %w", err)
	}
	for _, pod := range operators.Items {
		wanted[pod.Namespace+"/"+pod.Name] = true
	}
	if copies == 0 || len(operators.Items) == 0 {
		return 0, fmt.Errorf("%d database Pods and %d CloudNativePG Pods", copies, len(operators.Items))
	}
	nodes, err := envInstance.K8s.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return 0, fmt.Errorf("list nodes: %w", err)
	}
	var total int64
	for _, node := range nodes.Items {
		raw, err := envInstance.K8s.CoreV1().RESTClient().Get().Resource("nodes").Name(node.Name).
			SubResource("proxy").Suffix("stats", "summary").DoRaw(ctx)
		if err != nil {
			return 0, fmt.Errorf("kubelet stats of %s: %w", node.Name, err)
		}
		var summary struct {
			Pods []struct {
				PodRef struct {
					Name      string `json:"name"`
					Namespace string `json:"namespace"`
				} `json:"podRef"`
				Memory struct {
					WorkingSetBytes *int64 `json:"workingSetBytes"`
				} `json:"memory"`
			} `json:"pods"`
		}
		if err := json.Unmarshal(raw, &summary); err != nil {
			return 0, fmt.Errorf("kubelet stats of %s: %w", node.Name, err)
		}
		for _, pod := range summary.Pods {
			key := pod.PodRef.Namespace + "/" + pod.PodRef.Name
			if !wanted[key] {
				continue
			}
			if pod.Memory.WorkingSetBytes == nil {
				return 0, fmt.Errorf("no memory reading yet for %s", key)
			}
			total += *pod.Memory.WorkingSetBytes
			delete(wanted, key)
		}
	}
	if len(wanted) > 0 {
		return 0, fmt.Errorf("no kubelet reading yet for %v", wanted)
	}
	return total, nil
}

// bundledDBMemoryBelow waits until the database is at rest below limit. A copy
// that just started uses more for a moment, so the reading may take a while
// to come down, but it has to.
func bundledDBMemoryBelow(t *testing.T, namespace string, limit int64) {
	t.Helper()
	envInstance.Eventually(t, 5*time.Minute, func() (bool, string) {
		used, err := bundledDBMemory(t, namespace)
		if err != nil {
			return false, err.Error()
		}
		t.Logf("database and CloudNativePG: %d MiB (limit %d MiB)", used>>20, limit>>20)
		return used < limit, fmt.Sprintf("database and CloudNativePG use %d MiB, want below %d MiB", used>>20, limit>>20)
	})
}

// TestBundledDB_SingleMachine is the homelab case (spec 055 US4, FR-009 and
// SC-006) on a cluster with one node. With one copy the database starts,
// stays below 150 MiB together with CloudNativePG, and does not block a drain
// of its machine: the copy is evicted and comes back with its data once the
// machine takes Pods again. With nothing set, all three copies start on that
// one machine, stay below 350 MiB together, and each holds the same data.
func TestBundledDB_SingleMachine(t *testing.T) {
	requireBundledDB(t)
	ctx := t.Context()
	nodes, err := envInstance.K8s.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		t.Fatalf("list nodes: %v", err)
	}
	if len(nodes.Items) != 1 {
		t.Fatalf("this test needs a cluster with one node, found %d", len(nodes.Items))
	}
	node := nodes.Items[0].Name
	const ns = "e2e-db-single"
	p := newBundledDBPanel(t, ns)

	p.helm("install", "--create-namespace", "--set", "api.db.bundled.instances=1")
	bundledDBWaitHealthy(t, ns, 1, 5*time.Minute)
	p.bootstrapAdmin()
	before := p.usersOnEveryCopy(1)
	bundledDBMemoryBelow(t, ns, bundledDBOneCopyMemory)

	// No disruption budget protects a single copy, so the drain evicts it.
	budgets, err := envInstance.K8s.PolicyV1().PodDisruptionBudgets(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		t.Fatalf("list disruption budgets: %v", err)
	}
	for _, budget := range budgets.Items {
		if strings.HasPrefix(budget.Name, bundledDBName) {
			t.Fatalf("disruption budget %s would block draining the only machine", budget.Name)
		}
	}
	old := bundledDBPods(t, ns)
	if len(old) != 1 {
		t.Fatalf("%d database Pods, want 1", len(old))
	}
	t.Cleanup(func() {
		if out, err := envInstance.Kubectl(context.WithoutCancel(ctx), "uncordon", node); err != nil {
			t.Errorf("uncordon %s: %v: %s", node, err, out)
		}
	})
	if out, err := envInstance.Kubectl(ctx, "drain", node, "--pod-selector=cnpg.io/cluster="+bundledDBName,
		"--ignore-daemonsets", "--delete-emptydir-data", "--timeout=3m"); err != nil {
		t.Fatalf("drain %s: %v: %s", node, err, out)
	}
	if out, err := envInstance.Kubectl(ctx, "uncordon", node); err != nil {
		t.Fatalf("uncordon %s: %v: %s", node, err, out)
	}
	envInstance.Eventually(t, 5*time.Minute, func() (bool, string) {
		pods := bundledDBPods(t, ns)
		if len(pods) != 1 || pods[0].UID == old[0].UID {
			return false, "waiting for the evicted copy to be replaced"
		}
		for _, condition := range pods[0].Status.Conditions {
			if condition.Type == corev1.PodReady && condition.Status == corev1.ConditionTrue {
				return true, ""
			}
		}
		return false, "the replaced copy is not ready"
	})
	bundledDBWaitHealthy(t, ns, 1, 5*time.Minute)
	if after := p.usersOnEveryCopy(1); after != before {
		t.Fatalf("users changed across the drain: %s, was %s", after, before)
	}

	// Nothing set: three copies, all on the one machine.
	p.helm("upgrade")
	bundledDBWaitHealthy(t, ns, 3, 10*time.Minute)
	for _, pod := range bundledDBPods(t, ns) {
		if pod.Spec.NodeName != node {
			t.Fatalf("copy %s runs on %q, want %s", pod.Name, pod.Spec.NodeName, node)
		}
	}
	if after := p.usersOnEveryCopy(3); after != before {
		t.Fatalf("users with three copies: %s, was %s", after, before)
	}
	bundledDBMemoryBelow(t, ns, bundledDBThreeCopyMemory)
}

// TestBundledDB_GrowsWithMachines starts a panel with one copy while only one
// worker takes Pods, as on a homelab's first machine. Two more workers then
// take Pods, as machines that joined, and the release is upgraded to three
// copies: each lands on its own machine and holds the data of the first
// (spec 055 US4).
func TestBundledDB_GrowsWithMachines(t *testing.T) {
	requireBundledDB(t)
	ctx := t.Context()
	nodes, err := envInstance.K8s.CoreV1().Nodes().List(ctx, metav1.ListOptions{LabelSelector: "!node-role.kubernetes.io/control-plane"})
	if err != nil {
		t.Fatalf("list workers: %v", err)
	}
	if len(nodes.Items) < 3 {
		t.Fatalf("this test needs three workers, found %d", len(nodes.Items))
	}
	later := []string{nodes.Items[1].Name, nodes.Items[2].Name}
	uncordon := func(ctx context.Context) error {
		var failed []string
		for _, name := range later {
			if out, err := envInstance.Kubectl(ctx, "uncordon", name); err != nil {
				failed = append(failed, fmt.Sprintf("%s: %v: %s", name, err, out))
			}
		}
		if len(failed) > 0 {
			return fmt.Errorf("uncordon: %s", strings.Join(failed, "; "))
		}
		return nil
	}
	t.Cleanup(func() {
		if err := uncordon(context.WithoutCancel(ctx)); err != nil {
			t.Error(err)
		}
	})
	for _, name := range later {
		if out, err := envInstance.Kubectl(ctx, "cordon", name); err != nil {
			t.Fatalf("cordon %s: %v: %s", name, err, out)
		}
	}
	const ns = "e2e-db-grow"
	p := newBundledDBPanel(t, ns)
	p.helm("install", "--create-namespace", "--set", "api.db.bundled.instances=1")
	bundledDBWaitHealthy(t, ns, 1, 5*time.Minute)
	p.bootstrapAdmin()
	before := p.usersOnEveryCopy(1)

	if err := uncordon(ctx); err != nil {
		t.Fatal(err)
	}
	p.helm("upgrade", "--set", "api.db.bundled.instances=3")
	bundledDBWaitHealthy(t, ns, 3, 10*time.Minute)
	machines := map[string]string{}
	for _, pod := range bundledDBPods(t, ns) {
		if other, taken := machines[pod.Spec.NodeName]; taken {
			t.Fatalf("copies %s and %s share machine %s", other, pod.Name, pod.Spec.NodeName)
		}
		machines[pod.Spec.NodeName] = pod.Name
	}
	if after := p.usersOnEveryCopy(3); after != before {
		t.Fatalf("users with three copies: %s, was %s", after, before)
	}
}
