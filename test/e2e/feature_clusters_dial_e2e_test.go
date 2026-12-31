//go:build e2e

package e2e

import (
	"net/http"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// featureClustersGatewayBody is a well-formed PUT /clusters/{name}/gateway body.
func featureClustersGatewayBody(url string, ca gatewayTestPKI, leaf gatewayTestLeaf) map[string]string {
	return map[string]string{"url": url, "caCert": string(ca.pem), "clientCert": string(leaf.cert), "clientKey": string(leaf.key)}
}

// TestFeatureClusters_DialGuard covers the combined install. Standalone's
// stricter policy, loopback included, is in TestFeatureClusters_StandalonePanel.
func TestFeatureClusters_DialGuard(t *testing.T) {
	t.Parallel()
	featureClustersEnvB(t)
	admin := featureAdmin(t)
	suffix := featureClustersSuffix()
	cluster, refused := "fc-dial-"+suffix, "fc-dialbad-"+suffix
	featureClustersRegister(t, admin, cluster)

	t.Run("unsafe cluster destinations are refused at registration", func(t *testing.T) {
		for _, server := range []string{
			"https://169.254.169.254", "https://169.254.1.1", "https://[fe80::1]", "https://0.0.0.0",
			"https://224.0.0.1", "https://100.100.100.200", "https://metadata.google.internal",
		} {
			featureClustersExpect(t, admin, http.MethodPost, "/clusters", map[string]string{"name": refused,
				"displayName": "refused", "kubeconfig": standaloneKubeconfig(t, server, standaloneAccount{token: "unused"}, false)},
				http.StatusBadRequest)
			if _, err := envInstance.Dyn.Resource(clusterGVR).Get(t.Context(), refused, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
				t.Fatalf("%s left a registration behind: %v", server, err)
			}
		}
	})
	t.Run("unsafe gateway URLs are refused", func(t *testing.T) {
		ca := newGatewayTestCA(t)
		leaf := ca.issue(t, gatewayTestPeer, "")
		path := "/clusters/" + cluster + "/gateway"
		for _, url := range []string{
			"https://127.0.0.1:8443", "https://[::1]:8443", "https://169.254.169.254:8443",
			"https://0.0.0.0:8443", "https://224.0.0.1:8443", "https://metadata.google.internal:8443",
		} {
			raw := featureClustersExpect(t, admin, http.MethodPut, path, featureClustersGatewayBody(url, ca, leaf), http.StatusBadRequest)
			if !featureClustersContains(raw, "destination is not allowed") {
				t.Fatalf("%s refused for another reason: %s", url, raw)
			}
		}
		// Control: the same request with a private address is stored.
		featureClustersExpect(t, admin, http.MethodPut, path, featureClustersGatewayBody("https://10.255.255.1:8443", ca, leaf), http.StatusNoContent)
		featureClustersExpect(t, admin, http.MethodDelete, path, nil, http.StatusNoContent)
	})
}
