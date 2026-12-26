package controller

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/GameplanePanel/gameplane/pki/issuer"
)

func TestPartCertificateCollector(t *testing.T) {
	status := func(data map[string]string) client.Object {
		return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: "gameplane-system", Name: issuer.Status}, Data: data}
	}
	// Nothing to say before the first pass; a zero would raise an alert.
	for name, objects := range map[string][]client.Object{"no status": nil, "no pass yet": {status(map[string]string{"problem": "x"})}} {
		collector := NewPartCertificateCollector(fake.NewClientBuilder().WithObjects(objects...).Build(), "gameplane-system")
		if n := testutil.CollectAndCount(collector); n != 0 {
			t.Errorf("%s: %d samples", name, n)
		}
	}

	collector := NewPartCertificateCollector(fake.NewClientBuilder().WithObjects(status(map[string]string{
		"installCAFingerprint": "x",
		"installCANotAfter":    "1970-01-01T00:33:20Z",
		"certificates":         `{"gameplane-pki-api":{"role":"api","notAfter":"1970-01-01T00:16:40Z"}}`,
	})).Build(), "gameplane-system")
	want := `
# HELP gameplane_pki_ca_not_after_seconds End of validity of the CA that signs Gameplane's certificates, as a Unix time.
# TYPE gameplane_pki_ca_not_after_seconds gauge
gameplane_pki_ca_not_after_seconds 2000
# HELP gameplane_pki_certificate_not_after_seconds End of validity of the certificate of a Gameplane part, as a Unix time.
# TYPE gameplane_pki_certificate_not_after_seconds gauge
gameplane_pki_certificate_not_after_seconds{role="api",secret="gameplane-pki-api"} 1000
`
	if err := testutil.CollectAndCompare(collector, strings.NewReader(want)); err != nil {
		t.Fatal(err)
	}
}

func TestPartCertificateCollector_ReportsAFailedRead(t *testing.T) {
	broken := fake.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return errors.New("API server is away")
		},
	}).Build()
	err := testutil.CollectAndCompare(NewPartCertificateCollector(broken, "gameplane-system"), strings.NewReader(""))
	if err == nil || !strings.Contains(err.Error(), "API server is away") {
		t.Fatalf("error = %v", err)
	}
}
