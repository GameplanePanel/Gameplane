package controller

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	"github.com/GameplanePanel/gameplane/pki"
	"github.com/GameplanePanel/gameplane/pki/issuer"
)

type published struct {
	name  string
	data  map[string]string
	count int
	err   error
}

func (p *published) Publish(_ context.Context, name string, data map[string]string) error {
	if p.err != nil {
		return p.err
	}
	p.name, p.data, p.count = name, data, p.count+1
	return nil
}

func legacyReporter(t *testing.T, objects ...client.Object) (*LegacyReporter, *published) {
	t.Helper()
	reader := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(objects...).Build()
	out := &published{}
	return &LegacyReporter{Reader: reader, Status: reader, Publisher: out, Namespace: "system", CANamespace: "system", CAName: "agent-ca"}, out
}

func caObjects(t *testing.T, installCA string) (*corev1.Secret, *corev1.ConfigMap, string) {
	t.Helper()
	ca, certPEM, _, err := pki.NewCA("agent-ca", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if installCA == "" {
		installCA = ca.Fingerprint()
	}
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "system", Name: "agent-ca"}, Data: map[string][]byte{"ca.crt": certPEM}},
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: "system", Name: issuer.Status}, Data: map[string]string{"installCAFingerprint": installCA}},
		ca.Fingerprint()
}

const legacyMetric = `
# HELP gameplane_pki_legacy_dependents Parts that still run on a certificate of the CA from before the install CA.
# TYPE gameplane_pki_legacy_dependents gauge
gameplane_pki_legacy_dependents{role="agent"} %d
`

func TestLegacyReporter_FollowsTheTransition(t *testing.T) {
	// A new install never had an old CA and needs no answer from the issuer.
	r, out := legacyReporter(t)
	if err := r.pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	if out.name != issuer.LegacyStatus || out.data["phase"] != phaseInstallOnly || out.data["legacyDependentsTotal"] != "0" {
		t.Fatalf("new install: %+v", out)
	}
	if err := r.pass(t.Context()); err != nil || out.count != 1 {
		t.Fatalf("written %d times, %v; an unchanged state is written once", out.count, err)
	}
	if err := testutil.CollectAndCompare(r, strings.NewReader(fmt.Sprintf(legacyMetric, 0))); err != nil {
		t.Fatal(err)
	}

	// A server whose agent certificate names no part is on the old CA.
	old, status, authority := caObjects(t, "another")
	gs := &gameplanev1alpha1.GameServer{ObjectMeta: metav1.ObjectMeta{Namespace: "games", Name: "a"}}
	certificate := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "games", Name: agentTLSSecretName(gs)},
		Data:       map[string][]byte{corev1.TLSCertKey: old.Data["ca.crt"]},
	}
	r, out = legacyReporter(t, old, status, gs, certificate)
	if err := r.pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	if out.data["phase"] != phaseTransition || out.data["legacyAuthorities"] != authority || out.data["legacyDependents"] != "games/a/agent" {
		t.Fatalf("upgraded install: %v", out.data)
	}
	if err := testutil.CollectAndCompare(r, strings.NewReader(fmt.Sprintf(legacyMetric, 1))); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyReporter_TheInstallCAIsNoOldAuthority(t *testing.T) {
	old, status, _ := caObjects(t, "")
	r, out := legacyReporter(t, old, status)
	if err := r.pass(t.Context()); err != nil || out.data["phase"] != phaseInstallOnly {
		t.Fatalf("%v, %v", out.data, err)
	}
}

// A state that cannot be read is never reported as finished, or as zero.
func TestLegacyReporter_UnknownIsNotFinished(t *testing.T) {
	old, status, _ := caObjects(t, "another")
	status.Data = map[string]string{"problem": "broken"}
	for name, objects := range map[string][]client.Object{"no status": {old}, "no install CA": {old, status}} {
		r, out := legacyReporter(t, objects...)
		if err := r.pass(t.Context()); err == nil {
			t.Errorf("%s: no error", name)
		}
		if out.data["phase"] != phaseUnknown {
			t.Errorf("%s: %v", name, out.data)
		}
		if n := testutil.CollectAndCount(r); n != 0 {
			t.Errorf("%s: %d samples", name, n)
		}
	}
}

func TestLegacyReporter_WritesAgainAfterAFailure(t *testing.T) {
	r, out := legacyReporter(t)
	out.err = errors.New("API server is away")
	if err := r.pass(t.Context()); !errors.Is(err, out.err) {
		t.Fatalf("err = %v", err)
	}
	out.err = nil
	if err := r.pass(t.Context()); err != nil || out.count != 1 {
		t.Fatalf("written %d times, %v", out.count, err)
	}
}

func TestLegacyReporter_StopsWithItsContext(t *testing.T) {
	r, _ := legacyReporter(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := r.Run(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyState_ListsAtMost200Dependents(t *testing.T) {
	state := &legacyState{}
	for n := range maxLegacyDependents + 5 {
		state.dependents = append(state.dependents, legacyDependent{"games", fmt.Sprintf("s%03d", n), pki.RoleAgent})
	}
	status := state.status()
	if n := len(strings.Split(status["legacyDependents"], "\n")); n != maxLegacyDependents || status["legacyDependentsTotal"] != "205" {
		t.Fatalf("%d listed, total %s", n, status["legacyDependentsTotal"])
	}
}

// issuerStatus answers with an issuer status that names the given CA.
func issuerStatus(t *testing.T, fingerprint string) client.Reader {
	t.Helper()
	_, status, _ := caObjects(t, fingerprint)
	status.Namespace = "ns"
	return fake.NewClientBuilder().WithObjects(status).Build()
}
