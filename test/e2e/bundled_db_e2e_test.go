//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// The bundled-db bucket (spec 055) owns a kind cluster with three workers,
// CloudNativePG and a release installed with api.db.driver=postgres and no
// connection of its own, so the chart created the panel database. Its tests
// stop database Pods and whole workers: they run one after another, and only
// where GAMEPLANE_E2E_BUNDLED_DB=1 says the cluster is theirs.
const (
	bundledDBNamespace = "gameplane-system"
	bundledDBName      = "gameplane-db"
)

var cnpgClusters = schema.GroupVersionResource{Group: "postgresql.cnpg.io", Version: "v1", Resource: "clusters"}

func requireBundledDB(t *testing.T) {
	t.Helper()
	if os.Getenv("GAMEPLANE_E2E_BUNDLED_DB") != "1" || !strings.HasPrefix(envInstance.Context, "kind-") {
		t.Skip("requires the dedicated bundled-db kind cluster (GAMEPLANE_E2E_BUNDLED_DB=1)")
	}
}

// bundledDBGet reads the CloudNativePG Cluster of the panel database.
func bundledDBGet(ctx context.Context, namespace string) (*unstructured.Unstructured, error) {
	return envInstance.Dyn.Resource(cnpgClusters).Namespace(namespace).Get(ctx, bundledDBName, metav1.GetOptions{})
}

// bundledDBPrimary returns the Pod name of the copy that takes writes.
func bundledDBPrimary(t *testing.T) string {
	t.Helper()
	cluster, err := bundledDBGet(t.Context(), bundledDBNamespace)
	if err != nil {
		t.Fatalf("get database: %v", err)
	}
	primary, _, _ := unstructured.NestedString(cluster.Object, "status", "currentPrimary")
	if primary == "" {
		t.Fatal("database has no current primary")
	}
	return primary
}

// bundledDBWaitHealthy waits until want copies are ready and one of them is
// the primary the Cluster asked for.
func bundledDBWaitHealthy(t *testing.T, namespace string, want int64, timeout time.Duration) {
	t.Helper()
	envInstance.Eventually(t, timeout, func() (bool, string) {
		cluster, err := bundledDBGet(t.Context(), namespace)
		if err != nil {
			return false, err.Error()
		}
		ready, _, _ := unstructured.NestedInt64(cluster.Object, "status", "readyInstances")
		current, _, _ := unstructured.NestedString(cluster.Object, "status", "currentPrimary")
		target, _, _ := unstructured.NestedString(cluster.Object, "status", "targetPrimary")
		phase, _, _ := unstructured.NestedString(cluster.Object, "status", "phase")
		if ready != want || current == "" || current != target {
			return false, fmt.Sprintf("database: %d of %d copies ready, primary %q (target %q), phase %q", ready, want, current, target, phase)
		}
		// The status can be a few seconds old while copies are replaced, so
		// the Pods themselves must be ready too.
		pods, err := envInstance.K8s.CoreV1().Pods(namespace).List(t.Context(), metav1.ListOptions{LabelSelector: "cnpg.io/cluster=" + bundledDBName + ",cnpg.io/podRole=instance"})
		if err != nil {
			return false, err.Error()
		}
		var up int64
		for i := range pods.Items {
			if pods.Items[i].DeletionTimestamp != nil {
				continue
			}
			for _, cond := range pods.Items[i].Status.Conditions {
				if cond.Type == corev1.PodReady && cond.Status == corev1.ConditionTrue {
					up++
				}
			}
		}
		return up == want, fmt.Sprintf("database: %d of %d Pods ready", up, want)
	})
}

// bundledDBPods lists the Pods of the database copies.
func bundledDBPods(t *testing.T, namespace string) []corev1.Pod {
	t.Helper()
	pods, err := envInstance.K8s.CoreV1().Pods(namespace).List(t.Context(), metav1.ListOptions{LabelSelector: "cnpg.io/cluster=" + bundledDBName + ",cnpg.io/podRole=instance"})
	if err != nil {
		t.Fatalf("list database Pods: %v", err)
	}
	return pods.Items
}

// bundledDBQuery runs one SQL statement inside a database Pod, as the local
// superuser over the Unix socket, and returns its unaligned output.
func bundledDBQuery(ctx context.Context, namespace, pod, sql string) (string, error) {
	out, err := envInstance.Kubectl(ctx, "exec", "-n", namespace, pod, "-c", "postgres", "--",
		"psql", "-U", "postgres", "-d", "gameplane", "-AtX", "-v", "ON_ERROR_STOP=1", "-c", sql)
	return strings.TrimSpace(out), err
}

// bundledDBServiceClient reaches the API through a NodePort on the
// control-plane node, which no test stops, with the admin's session. A
// kubectl port-forward would break whenever the API Pod is replaced.
func bundledDBServiceClient(t *testing.T, admin *APIClient) *APIClient {
	t.Helper()
	api := envInstance.K8s.CoreV1()
	const name = "bundled-db-drill"
	_ = api.Services(bundledDBNamespace).Delete(t.Context(), name, metav1.DeleteOptions{})
	svc, err := api.Services(bundledDBNamespace).Create(t.Context(), &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeNodePort, Selector: map[string]string{"app.kubernetes.io/name": "gameplane-api"},
			Ports: []corev1.ServicePort{{Name: "http", Port: 80, TargetPort: intstr.FromString("http")}}},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("create NodePort Service: %v", err)
	}
	t.Cleanup(func() {
		_ = api.Services(bundledDBNamespace).Delete(context.WithoutCancel(t.Context()), name, metav1.DeleteOptions{})
	})
	node, err := api.Nodes().Get(t.Context(), envInstance.ClusterName+"-control-plane", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get control-plane node: %v", err)
	}
	for _, addr := range node.Status.Addresses {
		if addr.Type != corev1.NodeInternalIP {
			continue
		}
		base := &url.URL{Scheme: "http", Host: net.JoinHostPort(addr.Address, strconv.Itoa(int(svc.Spec.Ports[0].NodePort)))}
		source, err := url.Parse(admin.BaseURL)
		if err != nil {
			t.Fatal(err)
		}
		client := &http.Client{Jar: newInsecureCookieJar(), Timeout: 5 * time.Second}
		client.Jar.SetCookies(base, admin.HTTP.Jar.Cookies(source))
		stable := &APIClient{BaseURL: base.String(), CSRF: admin.CSRF, HTTP: client}
		envInstance.Eventually(t, 30*time.Second, func() (bool, string) {
			return haStatus(t.Context(), stable, "/users/me", http.StatusOK)
		})
		return stable
	}
	t.Fatal("control-plane node has no InternalIP")
	return nil
}

// bundledDBWriter creates users one after another and remembers every one the
// API confirmed, and the longest time without a confirmed write.
type bundledDBWriter struct {
	mu        sync.Mutex
	confirmed []string
	lastOK    time.Time
	longest   time.Duration
	failures  int
	stop      context.CancelFunc
	done      chan struct{}
}

func startBundledDBWriter(t *testing.T, client *APIClient, prefix string) *bundledDBWriter {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	w := &bundledDBWriter{lastOK: time.Now(), stop: cancel, done: make(chan struct{})}
	go func() {
		defer close(w.done)
		for n := 0; ctx.Err() == nil; n++ {
			username := fmt.Sprintf("%s-%d-%d", prefix, time.Now().UnixNano(), n)
			status, _, err := tlDo(ctx, client, http.MethodPost, "/users",
				map[string]string{"username": username, "password": "e2e-created-user-testdata-1234", "role": "viewer"})
			w.mu.Lock()
			if err == nil && status == http.StatusOK {
				now := time.Now()
				if gap := now.Sub(w.lastOK); gap > w.longest {
					w.longest = gap
				}
				w.lastOK = now
				w.confirmed = append(w.confirmed, username)
			} else {
				w.failures++
			}
			w.mu.Unlock()
			select {
			case <-ctx.Done():
			case <-time.After(400 * time.Millisecond):
			}
		}
	}()
	t.Cleanup(w.close)
	return w
}

func (w *bundledDBWriter) close() {
	w.stop()
	<-w.done
}

// count is the number of confirmed writes so far.
func (w *bundledDBWriter) count() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.confirmed)
}

// resetLongest returns the longest time without a confirmed write since the
// last call, the time since the last confirmed one included.
func (w *bundledDBWriter) resetLongest() time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	longest := w.longest
	if open := time.Since(w.lastOK); open > longest {
		longest = open
	}
	w.longest = 0
	return longest
}

// waitForWrites waits until n more writes are confirmed.
func (w *bundledDBWriter) waitForWrites(t *testing.T, n int, timeout time.Duration) {
	t.Helper()
	target := w.count() + n
	envInstance.Eventually(t, timeout, func() (bool, string) {
		have := w.count()
		return have >= target, fmt.Sprintf("%d confirmed writes, waiting for %d", have, target)
	})
}

// verifyStored fails unless every confirmed user is in the database.
func (w *bundledDBWriter) verifyStored(t *testing.T, prefix string) {
	t.Helper()
	w.close()
	w.mu.Lock()
	confirmed := append([]string(nil), w.confirmed...)
	failures := w.failures
	w.mu.Unlock()
	var out string
	envInstance.Eventually(t, time.Minute, func() (bool, string) {
		var err error
		out, err = bundledDBQuery(t.Context(), bundledDBNamespace, bundledDBPrimary(t),
			"SELECT username FROM users WHERE username LIKE '"+prefix+"-%'")
		if err != nil {
			return false, fmt.Sprintf("query users: %v: %s", err, out)
		}
		return true, ""
	})
	stored := map[string]bool{}
	for _, name := range strings.Fields(out) {
		stored[name] = true
	}
	for _, name := range confirmed {
		if !stored[name] {
			t.Errorf("confirmed user %s is not in the database", name)
		}
	}
	t.Logf("%d writes confirmed, %d not confirmed, %d rows stored", len(confirmed), failures, len(stored))
}

// bundledDBPauseNode freezes a kind worker, as if the machine had lost power
// and network at once, and returns the function that brings it back.
func bundledDBPauseNode(t *testing.T, node string) func() {
	t.Helper()
	if !strings.HasPrefix(node, envInstance.ClusterName+"-worker") {
		t.Fatalf("refusing to stop %q: not a worker of this test cluster", node)
	}
	if out, err := exec.CommandContext(t.Context(), "docker", "pause", node).CombinedOutput(); err != nil {
		t.Fatalf("pause %s: %v: %s", node, err, out)
	}
	var once sync.Once
	resume := func() {
		once.Do(func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 30*time.Second)
			defer cancel()
			if out, err := exec.CommandContext(ctx, "docker", "unpause", node).CombinedOutput(); err != nil {
				t.Errorf("resume %s: %v: %s", node, err, out)
			}
		})
	}
	t.Cleanup(resume)
	return resume
}

// bundledDBKeepAPIOff makes the nodes unschedulable and moves the API Pod off
// them, so that stopping them stops database copies and not the panel. The
// returned function makes them schedulable again.
func bundledDBKeepAPIOff(t *testing.T, nodes ...string) func() {
	t.Helper()
	ctx := t.Context()
	var once sync.Once
	uncordon := func() {
		once.Do(func() {
			for _, node := range nodes {
				if out, err := envInstance.Kubectl(context.WithoutCancel(ctx), "uncordon", node); err != nil {
					t.Errorf("uncordon %s: %v: %s", node, err, out)
				}
			}
		})
	}
	// Registered first, so a cordon that fails part-way still gives the
	// nodes back to the tests that follow.
	t.Cleanup(uncordon)
	for _, node := range nodes {
		if out, err := envInstance.Kubectl(ctx, "cordon", node); err != nil {
			t.Fatalf("cordon %s: %v: %s", node, err, out)
		}
	}
	selector := metav1.ListOptions{LabelSelector: "app.kubernetes.io/name=gameplane-api"}
	pods, err := envInstance.K8s.CoreV1().Pods(bundledDBNamespace).List(ctx, selector)
	if err != nil {
		t.Fatalf("list API Pods: %v", err)
	}
	for _, pod := range pods.Items {
		for _, node := range nodes {
			if pod.Spec.NodeName == node {
				if err := envInstance.K8s.CoreV1().Pods(bundledDBNamespace).Delete(ctx, pod.Name, metav1.DeleteOptions{}); err != nil {
					t.Fatalf("move API Pod off %s: %v", node, err)
				}
			}
		}
	}
	envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
		pods, err := envInstance.K8s.CoreV1().Pods(bundledDBNamespace).List(ctx, selector)
		if err != nil {
			return false, err.Error()
		}
		if len(pods.Items) != 1 || pods.Items[0].DeletionTimestamp != nil {
			return false, fmt.Sprintf("%d API Pods", len(pods.Items))
		}
		for _, node := range nodes {
			if pods.Items[0].Spec.NodeName == node {
				return false, "API Pod is still on " + node
			}
		}
		for _, cond := range pods.Items[0].Status.Conditions {
			if cond.Type == corev1.PodReady && cond.Status == corev1.ConditionTrue {
				return true, ""
			}
		}
		return false, "API Pod not ready"
	})
	return uncordon
}

// TestBundledDB_NewInstall checks what a new install gets with
// api.db.driver=postgres and nothing else: three ready copies on three
// machines, a write confirmed by a second copy, an encrypted and verified
// connection, and Pods that pass the restricted Pod security profile
// (spec 055 US1, FR-001 to FR-008).
func TestBundledDB_NewInstall(t *testing.T) {
	requireBundledDB(t)
	ctx := t.Context()
	bundledDBWaitHealthy(t, bundledDBNamespace, 3, 5*time.Minute)

	cluster, err := bundledDBGet(ctx, bundledDBNamespace)
	if err != nil {
		t.Fatal(err)
	}
	if keep := cluster.GetAnnotations()["helm.sh/resource-policy"]; keep != "keep" {
		t.Errorf("database resource policy = %q, want keep", keep)
	}

	pods := bundledDBPods(t, bundledDBNamespace)
	nodes := map[string]bool{}
	for _, pod := range pods {
		nodes[pod.Spec.NodeName] = true
		security := pod.Spec.SecurityContext
		if security == nil || security.RunAsNonRoot == nil || !*security.RunAsNonRoot ||
			security.SeccompProfile == nil || security.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
			t.Errorf("Pod %s: not restricted at Pod level: %+v", pod.Name, security)
		}
		for _, container := range append(append([]corev1.Container{}, pod.Spec.InitContainers...), pod.Spec.Containers...) {
			sc := container.SecurityContext
			if sc == nil || sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation ||
				sc.Capabilities == nil || len(sc.Capabilities.Drop) != 1 || sc.Capabilities.Drop[0] != "ALL" {
				t.Errorf("Pod %s container %s: not restricted: %+v", pod.Name, container.Name, sc)
			}
		}
	}
	if len(pods) != 3 || len(nodes) != 3 {
		t.Fatalf("%d database Pods on %d machines, want 3 on 3", len(pods), len(nodes))
	}

	deployment, err := envInstance.K8s.AppsV1().Deployments(bundledDBNamespace).Get(ctx, "gameplane-api", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Join(deployment.Spec.Template.Spec.Containers[0].Args, " ")
	if !strings.Contains(args, "--db-driver=postgres") || strings.Contains(args, "--db-dsn") {
		t.Fatalf("API arguments: %s", args)
	}

	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	admin := envInstance.APIClient(t, adminUsername, adminPassword)
	defer admin.Close()
	assertAPIStatus(t, admin, "/users/me", http.StatusOK)

	primary := bundledDBPrimary(t)
	// Every connection of the panel is encrypted. verify-full on the panel's
	// side is checked from the chart render (charts/tests/check_database.py)
	// and by TestBundledDB_RenewedCA, which fails closed on an unknown CA.
	out, err := bundledDBQuery(ctx, bundledDBNamespace, primary,
		"SELECT count(*) FILTER (WHERE NOT s.ssl), count(*) FROM pg_stat_ssl s JOIN pg_stat_activity a USING (pid) WHERE a.usename = 'gameplane'")
	if err != nil {
		t.Fatalf("query connections: %v: %s", err, out)
	}
	plain, total, _ := strings.Cut(out, "|")
	if plain != "0" || total == "0" || total == "" {
		t.Fatalf("panel connections without TLS, total = %q", out)
	}
	if out, err := bundledDBQuery(ctx, bundledDBNamespace, primary, "SHOW synchronous_standby_names"); err != nil || !strings.HasPrefix(out, "ANY 1") {
		t.Fatalf("synchronous_standby_names = %q (%v), want ANY 1 (...)", out, err)
	}

	// The alert GameplaneDatabaseNoConfirmingCopy reads a metric that the
	// chart asks the main copy for (ConfigMap gameplane-db-monitoring). The
	// main copy serves it with both other copies confirming, and a copy that
	// follows serves no such series: the alert must not read a stale one.
	const confirming = "cnpg_gameplane_replication_confirming"
	metrics := func(pod string) (string, error) {
		return envInstance.Kubectl(ctx, "exec", "-n", bundledDBNamespace, pod, "-c", "postgres", "--", "bash", "-c",
			`exec 3<>/dev/tcp/127.0.0.1/9187; printf 'GET /metrics HTTP/1.0\r\n\r\n' >&3; cat <&3`)
	}
	envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
		out, err := metrics(primary)
		if err != nil {
			return false, err.Error()
		}
		for _, line := range strings.Split(out, "\n") {
			if strings.HasPrefix(line, confirming+" ") {
				return strings.TrimSpace(strings.TrimPrefix(line, confirming)) == "2", line
			}
		}
		return false, "the main copy serves no " + confirming
	})
	following, err := envInstance.K8s.CoreV1().Pods(bundledDBNamespace).List(ctx, metav1.ListOptions{LabelSelector: "cnpg.io/cluster=" + bundledDBName + ",cnpg.io/instanceRole=replica"})
	if err != nil || len(following.Items) != 2 {
		t.Fatalf("copies that follow: %d (%v), want 2", len(following.Items), err)
	}
	out, err = metrics(following.Items[0].Name)
	if err != nil || !strings.Contains(out, "cnpg_collector_up") || strings.Contains(out, "\n"+confirming+" ") {
		t.Fatalf("metrics of the following copy %s (%v) must hold no %s:\n%.2000s", following.Items[0].Name, err, confirming, out)
	}
}
