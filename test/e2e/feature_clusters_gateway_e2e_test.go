//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const featureClustersMarker = "SITE:remote\n"

// featureClustersGatewayRef returns the URL and credential Secret name stored
// on the registration.
func featureClustersGatewayRef(t *testing.T, cluster string) (url, secret string) {
	t.Helper()
	obj, err := envInstance.Dyn.Resource(clusterGVR).Get(t.Context(), cluster, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	url, _, _ = unstructured.NestedString(obj.Object, "spec", "agentGateway", "url")
	secret, _, _ = unstructured.NestedString(obj.Object, "spec", "agentGateway", "tlsSecretRef", "name")
	return url, secret
}

// featureClustersWaitAgent waits until a remote agent file read succeeds, or
// until it stops succeeding.
func featureClustersWaitAgent(t *testing.T, p *gatewayParity, works bool) {
	t.Helper()
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		resp, raw, err := p.client.Get(p.route("/files/read?path=/site.txt"))
		if err != nil {
			return false, err.Error()
		}
		_ = resp.Body.Close()
		ok := resp.StatusCode == http.StatusOK && string(raw) == featureClustersMarker
		return ok == works, fmt.Sprintf("remote file read status=%d, want working=%v", resp.StatusCode, works)
	})
}

// Not parallel: it changes cluster B's release.
func TestFeatureClusters_Gateway(t *testing.T) {
	if os.Getenv("GAMEPLANE_E2E_REQUIRE_GATEWAY") != "1" {
		t.Fatal("this test needs the dual-cluster setup with GAMEPLANE_E2E_REQUIRE_GATEWAY=1")
	}
	remote := featureClustersEnvB(t)
	suffix := featureClustersSuffix()
	p := &gatewayParity{remote: remote, cluster: "fc-gw-" + suffix, name: "fc-gw-" + suffix,
		template: "fc-gw-tmpl-" + suffix, serverSecret: "fc-gw-server-" + suffix, trustSecret: "fc-gw-trust-" + suffix}
	p.install(t)
	admin := featureAdmin(t)
	p.admin, p.client = admin, admin
	featureClustersRegister(t, admin, p.cluster)
	path := "/clusters/" + p.cluster + "/gateway"
	put := func(t *testing.T, leaf gatewayTestLeaf) string {
		t.Helper()
		featureClustersExpect(t, admin, http.MethodPut, path,
			featureClustersGatewayBody(p.endpoint, p.serverCA, leaf), http.StatusNoContent)
		_, secret := featureClustersGatewayRef(t, p.cluster)
		return secret
	}
	secrets := envInstance.K8s.CoreV1().Secrets(credentialsNS)
	gone := func(t *testing.T, name string) {
		t.Helper()
		if _, err := secrets.Get(t.Context(), name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			t.Fatalf("replaced gateway credential %s still exists: %v", name, err)
		}
	}
	t.Cleanup(func() {
		if r, _, _ := admin.Delete(path); r != nil {
			_ = r.Body.Close()
		}
	})

	// The later subtests build on this enrollment.
	stored := t.Run("PUT stores the URL and a labelled credential", func(t *testing.T) {
		name := put(t, p.clientLeaf)
		url, _ := featureClustersGatewayRef(t, p.cluster)
		if url != p.endpoint || !strings.HasPrefix(name, "cluster-"+p.cluster+"-gateway-") {
			t.Fatalf("stored gateway url=%q secret=%q", url, name)
		}
		secret, err := secrets.Get(t.Context(), name, metav1.GetOptions{})
		if err != nil || secret.Labels["gameplane.local/agent-gateway-credentials"] != "true" ||
			string(secret.Data["tls.crt"]) != string(p.clientLeaf.cert) || string(secret.Data["ca.crt"]) != string(p.serverCA.pem) {
			t.Fatalf("gateway credential Secret is missing its label or data: %v", err)
		}
	})
	if !stored {
		return
	}
	p.fixtures(t)
	featureClustersWaitAgent(t, p, true)

	t.Run("repeated PUT rotates the credential in use", func(t *testing.T) {
		_, first := featureClustersGatewayRef(t, p.cluster)
		second := put(t, p.clientCA.issue(t, gatewayTestPeer, ""))
		if second == first {
			t.Fatal("rotation kept the old credential object")
		}
		gone(t, first)
		featureClustersWaitAgent(t, p, true)
		// A leaf the gateway does not trust breaks access, so the API uses
		// what was just PUT.
		third := put(t, newGatewayTestCA(t).issue(t, gatewayTestPeer, ""))
		gone(t, second)
		featureClustersWaitAgent(t, p, false)
		put(t, p.clientLeaf)
		gone(t, third)
		featureClustersWaitAgent(t, p, true)
	})

	t.Run("a gateway outage leaves games and the remote operator running", func(t *testing.T) {
		pods := remote.K8s.CoreV1().Pods(featureClustersNS)
		before, err := pods.Get(t.Context(), p.name+"-0", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		deployments := remote.K8s.AppsV1().Deployments("gameplane-system")
		scale, err := deployments.GetScale(t.Context(), "gameplane-gateway", metav1.GetOptions{})
		if err != nil || scale.Spec.Replicas == 0 {
			t.Fatalf("gateway is not running: %v", err)
		}
		replicas := scale.Spec.Replicas
		setReplicas := func(ctx context.Context, n int32) error {
			current, err := deployments.GetScale(ctx, "gameplane-gateway", metav1.GetOptions{})
			if err != nil {
				return err
			}
			current.Spec.Replicas = n
			_, err = deployments.UpdateScale(ctx, "gameplane-gateway", current, metav1.UpdateOptions{})
			return err
		}
		t.Cleanup(func() {
			if err := setReplicas(context.Background(), replicas); err != nil {
				t.Errorf("restore gateway replicas: %v", err)
			}
		})
		if err := setReplicas(t.Context(), 0); err != nil {
			t.Fatal(err)
		}
		remote.Eventually(t, 2*time.Minute, func() (bool, string) {
			list, err := remote.K8s.CoreV1().Pods("gameplane-system").List(t.Context(), metav1.ListOptions{LabelSelector: "app.kubernetes.io/name=gameplane-gateway"})
			if err != nil {
				return false, err.Error()
			}
			return len(list.Items) == 0, fmt.Sprintf("%d gateway pods left", len(list.Items))
		})
		featureClustersWaitAgent(t, p, false)

		logLines := func() string {
			out, err := remote.Kubectl(t.Context(), "exec", "-n", featureClustersNS, p.name+"-0", "-c", "game", "--", "wc", "-l", "/data/game.log")
			if err != nil {
				t.Fatalf("read the game log: %v %s", err, out)
			}
			return out
		}
		start := logLines()
		// A new server proves the remote operator still reconciles.
		other := p.name + "-new"
		featureClustersServer(t, remote, other, nil)
		remote.Eventually(t, 3*time.Minute, func() (bool, string) {
			ready, err := remote.PodIsReady(t.Context(), featureClustersNS, other+"-0")
			return err == nil && ready, fmt.Sprint(err)
		})
		remote.Consistently(t, 20*time.Second, 2*time.Second, func() (bool, string) {
			pod, err := pods.Get(t.Context(), p.name+"-0", metav1.GetOptions{})
			if err != nil {
				return false, err.Error()
			}
			return pod.UID == before.UID && featureClustersRestarts(pod) == featureClustersRestarts(before), "game pod was restarted or replaced"
		})
		if logLines() == start {
			t.Fatal("the game stopped writing during the outage")
		}
		if err := setReplicas(t.Context(), replicas); err != nil {
			t.Fatal(err)
		}
		featureClustersWaitAgent(t, p, true)
	})

	t.Run("DELETE revokes access and keeps the registration", func(t *testing.T) {
		_, name := featureClustersGatewayRef(t, p.cluster)
		featureClustersWaitAgent(t, p, true)
		featureClustersExpect(t, admin, http.MethodDelete, path, nil, http.StatusNoContent)
		featureClustersExpect(t, admin, http.MethodGet, p.route("/files/read?path=/site.txt"), nil, http.StatusServiceUnavailable)
		if url, secret := featureClustersGatewayRef(t, p.cluster); url != "" || secret != "" {
			t.Fatalf("registration still names the gateway: %q %q", url, secret)
		}
		gone(t, name)
		if view, detail := featureClustersFind(admin, p.cluster); view.Name != p.cluster {
			t.Fatalf("registration was removed with the gateway: %s", detail)
		}
		featureClustersExpect(t, admin, http.MethodGet, p.route(""), nil, http.StatusOK)
	})
}

func featureClustersRestarts(pod *corev1.Pod) (n int32) {
	for _, status := range pod.Status.ContainerStatuses {
		n += status.RestartCount
	}
	return n
}
