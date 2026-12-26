package controller

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/GameplanePanel/gameplane/pki"
	"github.com/GameplanePanel/gameplane/pki/issuer"
)

func TestPartCertificateCollector(t *testing.T) {
	var seen issuer.Snapshot
	collector := &partCertificateCollector{snapshot: func() issuer.Snapshot { return seen }}
	// A replica that never led has nothing to say; a zero would raise an alert.
	if n := testutil.CollectAndCount(collector); n != 0 {
		t.Fatalf("%d samples before the first pass", n)
	}
	seen = issuer.Snapshot{
		CAFingerprint: "x", CANotAfter: time.Unix(2000, 0),
		Certificates: map[string]issuer.Certificate{"gameplane-pki-api": {Role: pki.RoleAPI, NotAfter: time.Unix(1000, 0)}},
	}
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

func TestLegacyDependentsMetric(t *testing.T) {
	seen := issuer.Snapshot{CAFingerprint: "x"}
	collector := &partCertificateCollector{snapshot: func() issuer.Snapshot { return seen }}
	const name = "gameplane_pki_legacy_dependents"
	// Not known is not zero.
	if n := testutil.CollectAndCount(collector, name); n != 0 {
		t.Fatalf("%d samples while the state is not known", n)
	}
	for _, dependents := range [][]issuer.Dependent{nil, {{Namespace: "games", Server: "a", Role: pki.RoleAgent}}} {
		seen.Legacy = &issuer.Legacy{Dependents: dependents}
		want := fmt.Sprintf(`
# HELP gameplane_pki_legacy_dependents Parts that still run on a certificate of the CA from before the install CA.
# TYPE gameplane_pki_legacy_dependents gauge
gameplane_pki_legacy_dependents{role="agent"} %d
`, len(dependents))
		if err := testutil.CollectAndCompare(collector, strings.NewReader(want), name); err != nil {
			t.Fatal(err)
		}
	}
}
