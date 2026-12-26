//go:build e2e

package e2e

import (
	"context"
	"errors"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// createMonitoringSecret puts a monitoring certificate of the install in
// gameplane-system into ns, for a probe Pod to mount. extra adds files.
func createMonitoringSecret(t *testing.T, ns, name string, extra map[string]string) {
	t.Helper()
	material, err := envInstance.monitoringCertificate(t.Context(), "gameplane-system")
	if err != nil {
		t.Fatal(err)
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Data:       map[string][]byte{"tls.crt": material.Cert, "tls.key": material.Key, "ca.crt": material.CA},
		StringData: extra,
	}
	secrets := envInstance.K8s.CoreV1().Secrets(ns)
	if _, err := secrets.Create(t.Context(), secret, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := secrets.Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) && !errors.Is(err, context.Canceled) {
			t.Logf("delete Secret %s/%s: %v", ns, name, err)
		}
	})
}

// agentScrape reads the metrics of the agent at an address, the way the
// PodMonitor does: it presents the monitoring certificate and checks the
// agent's by the name all agents share. With NO_CERTIFICATE as the second
// argument it presents none. It prints the page.
const agentScrape = `import http.client, socket, ssl, sys
name = "agent.metrics.gameplane.internal"
context = ssl.create_default_context(cafile="/monitoring/ca.crt")
if sys.argv[2:] != ["NO_CERTIFICATE"]:
    context.load_cert_chain("/monitoring/tls.crt", "/monitoring/tls.key")
connection = http.client.HTTPSConnection(name, 9090, timeout=3, context=context)
connection.sock = context.wrap_socket(socket.create_connection((sys.argv[1], 9090), timeout=3), server_hostname=name)
connection.request("GET", "/metrics")
response = connection.getresponse()
assert response.status == 200, response.status
print(response.read().decode())
`
