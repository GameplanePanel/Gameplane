//go:build e2e

package e2e

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// fixtureTrustedCAConfigMap holds the throwaway CA that deploy/kind/e2e.sh
// creates for the in-cluster https fixtures (fake OIDC issuer, notification
// sink). The API trusts it through api.trustedCA.configMapName.
const fixtureTrustedCAConfigMap = "gameplane-e2e-trusted-ca"

// fixtureTLSTransport returns a transport that trusts the e2e fixture CA, for
// test-process requests to a port-forwarded fixture (its certificate names
// 127.0.0.1). Plain-http requests (the API port-forward) work unchanged.
func fixtureTLSTransport(t *testing.T) *http.Transport {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cm, err := envInstance.K8s.CoreV1().ConfigMaps("gameplane-system").Get(ctx, fixtureTrustedCAConfigMap, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("read fixture CA ConfigMap: %v", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(cm.Data["ca.crt"])) {
		t.Fatal("fixture CA ConfigMap has no PEM certificate under ca.crt")
	}
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		t.Fatal("http.DefaultTransport is not an *http.Transport")
	}
	tr := base.Clone()
	tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	return tr
}
