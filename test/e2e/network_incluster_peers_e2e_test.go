//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

var ciliumPolicyGVR = schema.GroupVersionResource{Group: "cilium.io", Version: "v2", Resource: "ciliumnetworkpolicies"}

const inClusterFetch = `wget -q -T 3 -O /dev/null "$1"`

// Cilium never matches a Pod against a CIDR rule, 0.0.0.0/0 included. A
// gateway that forwards players and a backup repository that both run in the
// cluster are therefore refused until the chart names them by label.
func TestNetworkIsolation_InClusterGatewayAndRepository(t *testing.T) {
	const ns, connect = "gameplane-games", `nc -w 3 "$1" "$2" </dev/null`
	ctx := t.Context()
	// The CNI fixture keeps Cilium's default CIDR matching, so this policy is
	// what lets agents and sentinels reach the API server.
	if _, err := envInstance.Dyn.Resource(ciliumPolicyGVR).Namespace(ns).Get(ctx, "allow-games-to-apiserver-cilium", metav1.GetOptions{}); err != nil {
		t.Fatalf("the chart did not detect Cilium: %v", err)
	}

	stamp := time.Now().UnixNano()
	peers := fmt.Sprintf("e2e-net-peers-%d", stamp)
	server := fmt.Sprintf("e2e-net-peer-%d", stamp)
	if _, err := envInstance.K8s.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: peers}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = envInstance.K8s.CoreV1().Namespaces().Delete(context.Background(), peers, metav1.DeleteOptions{})
	})
	repository := inClusterRepository(t, peers, "repository")
	otherStore := inClusterRepository(t, peers, "other-store")
	gateway := isolationClient(t, peers, "gateway", map[string]string{"app.kubernetes.io/name": "player-gateway"})
	stranger := isolationClient(t, peers, "stranger", map[string]string{"app.kubernetes.io/name": "stranger"})
	backupPeer := isolationClient(t, ns, server+"-backup-peer", map[string]string{"app.kubernetes.io/name": "gameplane-backup-restore"})

	isolationTemplate(t, server, true)
	applyBusyboxGameServer(t, ns, server, server)
	gameIP := isolationGameIP(t, ns, server, true)
	gameURL := fmt.Sprintf("http://%s.%s.svc:25566/", server, ns)

	isolationAttempt(t, peers, gateway, false, inClusterFetch, gameURL)

	// The next tests in this bucket expect the fixture's own values.
	t.Cleanup(func() {
		helmUpgradeReuseJSON(context.Background(), t, []string{
			"networkPolicies.gameIngress.peerSelectors=[]",
			"networkPolicies.backupEgress.peerSelectors=[]",
			`networkPolicies.backupEgress.ports=[{"protocol":"TCP","port":443},{"protocol":"TCP","port":22}]`,
		})
	})
	selector := func(app string) string {
		return fmt.Sprintf(`[{"namespaceSelector":{"matchLabels":{"kubernetes.io/metadata.name":%q}},"podSelector":{"matchLabels":{"app.kubernetes.io/name":%q}}}]`, peers, app)
	}
	// Opening the repository's port to 0.0.0.0/0 still does not reach a Pod.
	helmUpgradeReuseJSON(ctx, t, []string{`networkPolicies.backupEgress.ports=[{"protocol":"TCP","port":8000}]`})
	isolationAttempt(t, ns, backupPeer, false, connect, repository, "8000")

	helmUpgradeReuseJSON(ctx, t, []string{
		"networkPolicies.gameIngress.peerSelectors=" + selector("player-gateway"),
		"networkPolicies.backupEgress.peerSelectors=" + selector("repository"),
	})
	isolationAttempt(t, ns, backupPeer, true, connect, repository, "8000")
	isolationAttempt(t, ns, backupPeer, false, connect, otherStore, "8000")

	// A join through the gateway, on the advertised port only.
	isolationAttempt(t, peers, gateway, true, inClusterFetch, gameURL)
	isolationHTTP(t, peers, gateway, gameIP, 25575, false)
	isolationAttempt(t, peers, stranger, false, inClusterFetch, gameURL)

	// A real backup to the repository Pod, which the game itself cannot reach.
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: server + "-repo"}, StringData: map[string]string{
		"repo": "rest:http://" + repository + ":8000/world/", "password": "kind-disposable-repository",
	}}
	if _, err := envInstance.K8s.CoreV1().Secrets(ns).Create(ctx, secret, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = envInstance.K8s.CoreV1().Secrets(ns).Delete(context.Background(), secret.Name, metav1.DeleteOptions{})
	})
	createBackup(t, ns, server+"-copy", server, secret.Name, "repo")
	waitBackupSucceeded(t, ns, server+"-copy", 4*time.Minute)
	isolationAttempt(t, ns, server+"-0", false, connect, repository, "8000")

	wakeThroughGateway(t, ns, server, peers, gateway, stranger, gameURL)
}

// The sentinel stands in for a sleeping server. The gateway must reach it, and
// it must reach the API server to ask for the wake.
func wakeThroughGateway(t *testing.T, ns, server, peers, gateway, stranger, gameURL string) {
	t.Helper()
	ctx := t.Context()
	asleep := time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339)
	patch := fmt.Sprintf(`{"metadata":{"annotations":{"gameplane.local/idle-asleep-since":%q}},"spec":{"idle":{"enabled":true,"afterMinutes":60,"wakeOnConnect":true}}}`, asleep)
	if _, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns).Patch(ctx, server, types.MergePatchType, []byte(patch), metav1.PatchOptions{}); err != nil {
		t.Fatal(err)
	}
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		waker, err := envInstance.K8s.AppsV1().Deployments(ns).Get(ctx, server+"-waker", metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		game, err := envInstance.K8s.AppsV1().StatefulSets(ns).Get(ctx, server, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		return waker.Status.ReadyReplicas == 1 && game.Status.Replicas == 0, "waiting for the server to sleep behind its sentinel"
	})

	isolationAttempt(t, peers, stranger, false, inClusterFetch, gameURL)
	game, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns).Get(ctx, server, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if game.GetAnnotations()["gameplane.local/idle-asleep-since"] == "" {
		t.Fatal("a refused connection woke the server")
	}

	envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
		out, err := envInstance.Kubectl(ctx, "exec", "-n", peers, gateway, "--", "wget", "-q", "-T", "3", "-O", "-", gameURL)
		if err != nil {
			return false, "join through the gateway: " + out
		}
		game, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns).Get(ctx, server, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		return game.GetAnnotations()["gameplane.local/idle-asleep-since"] == "", "still asleep"
	})
	isolationGameIP(t, ns, server, true)
}

// inClusterRepository starts a restic REST server Pod, labelled with its name,
// and returns its address.
func inClusterRepository(t *testing.T, ns, name string) string {
	t.Helper()
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{"app.kubernetes.io/name": name}},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Name: "restic", Image: "restic/rest-server:0.14.0",
			Command: []string{"rest-server"}, Args: []string{"--listen", ":8000", "--no-auth", "--path", "/tmp/repository"},
		}}},
	}
	if _, err := envInstance.K8s.CoreV1().Pods(ns).Create(t.Context(), pod, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	service := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       corev1.ServiceSpec{Selector: pod.Labels, Ports: []corev1.ServicePort{{Port: 8000}}},
	}
	if _, err := envInstance.K8s.CoreV1().Services(ns).Create(t.Context(), service, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	// A denied probe means something only once the server answers.
	probe := isolationClient(t, ns, name+"-probe", nil)
	host := name + "." + ns + ".svc"
	isolationAttempt(t, ns, probe, true, `nc -w 3 "$1" "$2" </dev/null`, host, "8000")
	return host
}
