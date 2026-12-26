//go:build e2e

package e2e

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/pki"
	"github.com/GameplanePanel/gameplane/pki/issuer"
)

// monitoringSecretName is the certificate every metrics port asks for. An
// install has it only with an add-on that brings a scrape setting.
const monitoringSecretName = "gameplane-pki-monitoring"

// monitoringCertificate issues the certificate Prometheus presents, from the
// CA of the install in ns. A test has its own, so that it works in a bucket
// without the monitoring add-on too.
func (e *Env) monitoringCertificate(ctx context.Context, ns string) (pki.Material, error) {
	secret, err := e.K8s.CoreV1().Secrets(ns).Get(ctx, issuer.CASecret, metav1.GetOptions{})
	if err != nil {
		return pki.Material{}, fmt.Errorf("read the install CA: %w", err)
	}
	ca, err := pki.ParseCA(secret.Data[pki.CAFile], secret.Data[issuer.CAKeyFile])
	if err != nil {
		return pki.Material{}, fmt.Errorf("parse the install CA: %w", err)
	}
	material, err := ca.Issue(pki.Request{
		Identity: pki.Identity{Role: pki.RoleMonitoring, Namespace: ns}, Calls: true, Lifetime: 24 * time.Hour,
	}, time.Now())
	if err != nil {
		return pki.Material{}, fmt.Errorf("issue a monitoring certificate: %w", err)
	}
	return material, nil
}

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
