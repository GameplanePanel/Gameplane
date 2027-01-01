package pki

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"testing"
	"time"
)

var testNow = time.Now().Truncate(time.Second)

func newCA(t *testing.T) *CA {
	t.Helper()
	ca, _, _, err := NewCA("gameplane-ca", testNow)
	if err != nil {
		t.Fatal(err)
	}
	return ca
}

func apiRequest() Request {
	return Request{
		Identity: Identity{Role: RoleAPI, Namespace: "system"}, DNSNames: []string{"localhost"},
		Serves: true, Calls: true, Lifetime: DefaultLifetime,
	}
}

func issue(t *testing.T, ca *CA, r Request) Material {
	t.Helper()
	m, err := ca.Issue(r, testNow)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestIssueWritesWhatWasAsked(t *testing.T) {
	ca := newCA(t)
	m := issue(t, ca, apiRequest())
	certs, err := ParseCertificates(m.Cert)
	if err != nil {
		t.Fatal(err)
	}
	leaf := certs[0]
	if id, err := IdentityOf(leaf); err != nil || id != apiRequest().Identity {
		t.Fatalf("identity %+v, %v", id, err)
	}
	if len(leaf.DNSNames) != 1 || leaf.DNSNames[0] != "localhost" || len(leaf.ExtKeyUsage) != 2 || leaf.IsCA {
		t.Fatalf("names %v, usages %v, CA %v", leaf.DNSNames, leaf.ExtKeyUsage, leaf.IsCA)
	}
	if early := testNow.Sub(leaf.NotBefore); early < time.Hour {
		t.Fatalf("valid from only %s before issue, want an hour for clocks that run late", early)
	}
	if !leaf.NotAfter.Equal(testNow.Add(DefaultLifetime)) {
		t.Fatalf("ends %s", leaf.NotAfter)
	}
}

func TestIssueRefusesUnusableRequests(t *testing.T) {
	ca := newCA(t)
	for name, change := range map[string]func(*Request){
		"no identity":              func(r *Request) { r.Identity = Identity{} },
		"neither serves nor calls": func(r *Request) { r.Serves, r.Calls = false, false },
		"serves without a name":    func(r *Request) { r.DNSNames = nil },
		"no lifetime":              func(r *Request) { r.Lifetime = 0 },
	} {
		r := apiRequest()
		change(&r)
		if _, err := ca.Issue(r, testNow); err == nil {
			t.Errorf("%s: issued", name)
		}
	}
}

func TestCurrent(t *testing.T) {
	ca := newCA(t)
	good := issue(t, ca, apiRequest())
	other := issue(t, ca, apiRequest())
	foreign := issue(t, newCA(t), apiRequest())
	renamed := apiRequest()
	renamed.DNSNames = []string{"elsewhere"}
	shorter, longer := apiRequest(), apiRequest()
	shorter.Lifetime, longer.Lifetime = apiRequest().Lifetime/2, 2*apiRequest().Lifetime
	for name, tc := range map[string]struct {
		m    Material
		r    Request
		now  time.Time
		want Reason
	}{
		"fresh":            {good, apiRequest(), testNow, ""},
		"empty":            {Material{}, apiRequest(), testNow, ReasonUnusable},
		"key of another":   {Material{Cert: good.Cert, Key: other.Key, CA: good.CA}, apiRequest(), testNow, ReasonUnusable},
		"another CA":       {foreign, apiRequest(), testNow, ReasonOtherCA},
		"another bundle":   {Material{Cert: good.Cert, Key: good.Key, CA: foreign.CA}, apiRequest(), testNow, ReasonOtherCA},
		"another DNS name": {good, renamed, testNow, ReasonOtherRequest},
		"shorter lifetime": {good, shorter, testNow, ReasonTooLong},
		"longer lifetime":  {good, longer, testNow, ""},
		"clock behind":     {good, apiRequest(), testNow.Add(-lifetimeTolerance), ""},
		"31 days left":     {good, apiRequest(), testNow.Add(59 * 24 * time.Hour), ""},
		"29 days left":     {good, apiRequest(), testNow.Add(61 * 24 * time.Hour), ReasonExpiring},
	} {
		reason, current := ca.Current(tc.m, tc.r, DefaultRenewBefore, tc.now)
		if current != (tc.want == "") || !current && reason != tc.want {
			t.Errorf("%s: %q, current %v, want %q", name, reason, current, tc.want)
		}
	}
}

// A certificate never outlives its CA, and one that ends with it is not
// issued again on every pass.
func TestCertificateEndsWithTheCA(t *testing.T) {
	ca := newCA(t)
	late := ca.NotAfter().Add(-24 * time.Hour)
	m, err := ca.Issue(apiRequest(), late)
	if err != nil {
		t.Fatal(err)
	}
	if end, err := NotAfter(m.Cert); err != nil || !end.Equal(ca.NotAfter()) {
		t.Fatalf("ends %s (%v), CA ends %s", end, err, ca.NotAfter())
	}
	if reason, current := ca.Current(m, apiRequest(), DefaultRenewBefore, late); !current {
		t.Fatalf("not current: %s", reason)
	}
}

func TestParseCAAcceptsARSAKeyAndRefusesTheRest(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	template := func(isCA bool) *x509.Certificate {
		return &x509.Certificate{
			SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "own"}, IsCA: isCA, BasicConstraintsValid: true,
			KeyUsage: x509.KeyUsageCertSign, NotBefore: testNow.Add(-time.Hour), NotAfter: testNow.Add(365 * 24 * time.Hour),
		}
	}
	signed := func(isCA bool) []byte {
		der, err := x509.CreateCertificate(rand.Reader, template(isCA), template(isCA), &key.PublicKey, key)
		if err != nil {
			t.Fatal(err)
		}
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	ca, err := ParseCA(signed(true), keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	if reason, current := ca.Current(issue(t, ca, apiRequest()), apiRequest(), DefaultRenewBefore, testNow); !current {
		t.Fatalf("certificate of an RSA CA is not current: %s", reason)
	}
	_, otherCert, _, err := NewCA("other", testNow)
	if err != nil {
		t.Fatal(err)
	}
	for name, pair := range map[string][2][]byte{
		"not a CA": {signed(false), keyPEM}, "no key": {signed(true), nil}, "no certificate": {nil, keyPEM},
		"key of another CA": {otherCert, keyPEM}, "not PEM": {[]byte("x"), []byte("y")},
	} {
		if _, err := ParseCA(pair[0], pair[1]); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
