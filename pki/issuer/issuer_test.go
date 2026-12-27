package issuer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/pki"
)

const webParts = `[{"role":"api","serves":true,"calls":true,"dnsNames":["gameplane-api"]},{"role":"web","calls":true}]`

// memory is a Store that behaves like the API server: versions change with
// every write, and a write based on an old version is refused.
type memory struct {
	lists     map[string][]byte
	secrets   map[string]Secret
	published map[string]map[string]string
	writes    int
	failGet   map[string]error
	failWrite error
}

func newMemory(parts string) *memory {
	return &memory{
		lists:   map[string][]byte{"gameplane-pki-parts": []byte(parts)},
		secrets: map[string]Secret{}, published: map[string]map[string]string{}, failGet: map[string]error{},
	}
}

func (m *memory) PartLists(context.Context) (map[string][]byte, error) { return m.lists, nil }

func (m *memory) GetSecret(_ context.Context, namespace, name string) (*Secret, error) {
	if err := m.failGet[name]; err != nil {
		return nil, err
	}
	s, ok := m.secrets[namespace+"/"+name]
	if !ok {
		return nil, ErrNotFound
	}
	s.Data, s.Annotations = maps.Clone(s.Data), maps.Clone(s.Annotations)
	return &s, nil
}

func (m *memory) put(s *Secret) {
	m.writes++
	stored := *s
	stored.Version = time.Duration(m.writes).String()
	m.secrets[s.Namespace+"/"+s.Name] = stored
}

func (m *memory) CreateSecret(_ context.Context, s *Secret) error {
	if _, ok := m.secrets[s.Namespace+"/"+s.Name]; ok {
		return ErrConflict
	}
	m.put(s)
	return nil
}

func (m *memory) UpdateSecret(_ context.Context, s *Secret) error {
	if m.failWrite != nil {
		return m.failWrite
	}
	if m.secrets[s.Namespace+"/"+s.Name].Version != s.Version {
		return ErrConflict
	}
	m.put(s)
	return nil
}

func (m *memory) DeleteSecret(_ context.Context, s *Secret) error {
	delete(m.secrets, s.Namespace+"/"+s.Name)
	return nil
}

func (m *memory) Publish(_ context.Context, name string, data map[string]string) error {
	m.published[name] = data
	return nil
}

func (m *memory) Published(_ context.Context, name string) (map[string]string, error) {
	data, ok := m.published[name]
	if !ok {
		return nil, ErrNotFound
	}
	return data, nil
}

func (m *memory) names() []string { return slices.Sorted(maps.Keys(m.secrets)) }

type clock struct{ now time.Time }

func (c *clock) Now() time.Time { return c.now }

func newIssuer(t *testing.T, store Store, change func(*Config)) (*Issuer, *clock) {
	t.Helper()
	c := &clock{now: time.Now().Truncate(time.Second)}
	cfg := Config{Store: store, Namespace: "system", Now: c.Now, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if change != nil {
		change(&cfg)
	}
	i, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return i, c
}

func pass(t *testing.T, i *Issuer) {
	t.Helper()
	if err := i.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestFirstPassIssuesEveryPart(t *testing.T) {
	store := newMemory(webParts)
	i, _ := newIssuer(t, store, nil)
	pass(t, i)
	if got, want := store.names(), []string{"system/gameplane-ca", "system/gameplane-pki-api", "system/gameplane-pki-web"}; !slices.Equal(got, want) {
		t.Fatalf("Secrets %v, want %v", got, want)
	}
	ca := store.secrets["system/gameplane-ca"]
	api := store.secrets["system/gameplane-pki-api"]
	if len(ca.Data[CAKeyFile]) == 0 || len(api.Data[CAKeyFile]) != 0 {
		t.Fatal("the CA key must be in the CA Secret and nowhere else")
	}
	fingerprint := store.published[Status]["installCAFingerprint"]
	if fingerprint == "" || api.Annotations[FingerprintKey] != fingerprint || store.published[Status]["problem"] != "" {
		t.Fatalf("status %v, annotations %v", store.published[Status], api.Annotations)
	}
	if store.published[CABundle][pki.CAFile] != string(ca.Data[pki.CAFile]) || len(store.published[CABundle]) != 1 {
		t.Fatal("the public bundle must hold the CA certificate alone")
	}
	seen := i.Snapshot()
	if seen.CAFingerprint != fingerprint || len(seen.Certificates) != 2 || seen.Certificates["gameplane-pki-web"].Role != pki.RoleWeb {
		t.Fatalf("snapshot %+v", seen)
	}
	writes := store.writes
	pass(t, i)
	if store.writes != writes {
		t.Fatalf("a second pass wrote %d Secrets", store.writes-writes)
	}
}

func TestRenewalKeepsTheCA(t *testing.T) {
	store := newMemory(webParts)
	i, c := newIssuer(t, store, nil)
	pass(t, i)
	ca := store.secrets["system/gameplane-ca"].Version
	before := store.secrets["system/gameplane-pki-api"].Data[pki.CertFile]
	c.now = c.now.Add(59 * 24 * time.Hour)
	pass(t, i)
	if !bytes.Equal(before, store.secrets["system/gameplane-pki-api"].Data[pki.CertFile]) {
		t.Fatal("renewed with 31 days left")
	}
	c.now = c.now.Add(2 * 24 * time.Hour)
	pass(t, i)
	if bytes.Equal(before, store.secrets["system/gameplane-pki-api"].Data[pki.CertFile]) {
		t.Fatal("not renewed with 29 days left")
	}
	if store.secrets["system/gameplane-ca"].Version != ca {
		t.Fatal("renewing a certificate wrote the CA")
	}
}

func TestDeletedAndDamagedSecretsComeBack(t *testing.T) {
	store := newMemory(webParts)
	i, _ := newIssuer(t, store, nil)
	pass(t, i)
	fingerprint := i.Snapshot().CAFingerprint
	delete(store.secrets, "system/gameplane-ca")
	delete(store.secrets, "system/gameplane-pki-web")
	damaged := store.secrets["system/gameplane-pki-api"]
	damaged.Data = map[string][]byte{pki.CertFile: []byte("x")}
	store.secrets["system/gameplane-pki-api"] = damaged
	pass(t, i)
	if len(store.secrets) != 3 || len(store.secrets["system/gameplane-pki-api"].Data) != 3 {
		t.Fatalf("Secrets %v", store.names())
	}
	if i.Snapshot().CAFingerprint != fingerprint {
		t.Fatal("a running issuer replaced a deleted CA by a new one")
	}
}

// Two issuers can overlap while a leader changes. The one that comes second
// must use the CA of the first.
func TestTwoIssuersShareOneCA(t *testing.T) {
	store := newMemory(webParts)
	first, _ := newIssuer(t, store, nil)
	second, _ := newIssuer(t, store, nil)
	pass(t, first)
	writes := store.writes
	pass(t, second)
	if store.writes != writes || first.Snapshot().CAFingerprint != second.Snapshot().CAFingerprint {
		t.Fatal("the second issuer started over")
	}
}

func TestRemovedPartLosesItsCertificate(t *testing.T) {
	store := newMemory(webParts)
	store.lists["gameplane-pki-parts-sftp"] = []byte(`[{"role":"sftp","calls":true}]`)
	i, _ := newIssuer(t, store, nil)
	pass(t, i)
	if !slices.Contains(store.names(), "system/gameplane-pki-sftp") {
		t.Fatal("the add-on's part got no certificate")
	}

	// A list that cannot be read may be the one that names the part.
	store.lists["gameplane-pki-parts-sftp"] = []byte(`{`)
	if err := i.Pass(t.Context()); err == nil || !strings.Contains(store.published[Status]["problem"], "gameplane-pki-parts-sftp") {
		t.Fatalf("broken list: %v, status %v", err, store.published[Status])
	}
	lists := store.lists
	store.lists = nil
	if err := i.Pass(t.Context()); !errors.Is(err, errNoParts) {
		t.Fatalf("no list: %v", err)
	}
	if !slices.Contains(store.names(), "system/gameplane-pki-sftp") {
		t.Fatal("a missing or broken list took a certificate away")
	}

	store.lists = lists
	delete(store.lists, "gameplane-pki-parts-sftp")
	pass(t, i)
	if slices.Contains(store.names(), "system/gameplane-pki-sftp") {
		t.Fatal("the certificate outlived its part")
	}
}

func TestForeignSecretIsLeftAlone(t *testing.T) {
	store := newMemory(webParts)
	foreign := Secret{Namespace: "system", Name: "gameplane-pki-web", Data: map[string][]byte{"mine": []byte("x")}}
	unlisted := Secret{Namespace: "system", Name: "gameplane-pki-sftp", Data: map[string][]byte{"mine": []byte("x")}}
	store.secrets["system/gameplane-pki-web"] = foreign
	store.secrets["system/gameplane-pki-sftp"] = unlisted
	i, _ := newIssuer(t, store, nil)
	if err := i.Pass(t.Context()); err == nil || !strings.Contains(err.Error(), "gameplane-pki-web") {
		t.Fatalf("%v, want the Secret named", err)
	}
	for name, want := range map[string]Secret{"gameplane-pki-web": foreign, "gameplane-pki-sftp": unlisted} {
		if got := store.secrets["system/"+name]; string(got.Data["mine"]) != string(want.Data["mine"]) {
			t.Errorf("%s was changed", name)
		}
	}
	if _, ok := store.secrets["system/gameplane-pki-api"]; !ok {
		t.Error("one foreign Secret kept the other parts from their certificates")
	}
}

func TestSuppliedCAIsOnlyRead(t *testing.T) {
	_, certPEM, keyPEM, err := pki.NewCA("own", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	store := newMemory(webParts)
	i, _ := newIssuer(t, store, func(c *Config) { c.SuppliedCA, c.SuppliedCANamespace = "own", "certificates" })
	if err := i.Pass(t.Context()); !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "certificates/own") {
		t.Fatalf("missing CA: %v", err)
	}
	if len(store.secrets) != 0 || !strings.Contains(store.published[Status]["problem"], "certificates/own") {
		t.Fatalf("Secrets %v, status %v", store.names(), store.published[Status])
	}
	store.secrets["certificates/own"] = Secret{Namespace: "certificates", Name: "own", Data: map[string][]byte{pki.CAFile: certPEM}}
	if err := i.Pass(t.Context()); err == nil || len(store.secrets) != 1 {
		t.Fatalf("CA without a key: %v, Secrets %v", err, store.names())
	}
	store.secrets["certificates/own"] = Secret{
		Namespace: "certificates", Name: "own", Version: "1", Data: map[string][]byte{pki.CAFile: certPEM, CAKeyFile: keyPEM},
	}
	pass(t, i)
	if _, made := store.secrets["system/gameplane-ca"]; made || store.secrets["certificates/own"].Version != "1" {
		t.Fatal("a supplied CA must be neither written nor joined by another")
	}
}

func TestUnusableCAIsNotReplaced(t *testing.T) {
	store := newMemory(webParts)
	store.secrets["system/gameplane-ca"] = Secret{Namespace: "system", Name: CASecret, Version: "1", Data: map[string][]byte{pki.CAFile: []byte("x")}}
	i, _ := newIssuer(t, store, nil)
	if err := i.Pass(t.Context()); err == nil || store.secrets["system/gameplane-ca"].Version != "1" || len(store.secrets) != 1 {
		t.Fatalf("%v, Secrets %v", err, store.names())
	}
}

func TestReadFailureOfOnePartDoesNotStopTheOthers(t *testing.T) {
	store := newMemory(webParts)
	store.failGet["gameplane-pki-api"] = errors.New("timeout")
	i, _ := newIssuer(t, store, nil)
	if err := i.Pass(t.Context()); err == nil || !slices.Contains(store.names(), "system/gameplane-pki-web") {
		t.Fatalf("%v, Secrets %v", err, store.names())
	}
}

func TestTheSamePartInSeveralLists(t *testing.T) {
	const monitoring = `[{"role":"monitoring","calls":true}]`
	parts, err := parseParts(map[string][]byte{"dns": []byte(monitoring), "monitoring": []byte(monitoring)})
	if err != nil || len(parts) != 1 || parts[0].Role != pki.RoleMonitoring {
		t.Errorf("same entry in two lists: %v, %v", parts, err)
	}
	other := `[{"role":"monitoring","calls":true,"serves":true,"dnsNames":["prometheus"]}]`
	if _, err := parseParts(map[string][]byte{"dns": []byte(monitoring), "monitoring": []byte(other)}); err == nil {
		t.Error("two lists that disagree on a part: accepted")
	}
}

// The alert on a certificate's end must fire when its renewal fails.
func TestFailedRenewalStillShowsTheEnd(t *testing.T) {
	store := newMemory(webParts)
	i, c := newIssuer(t, store, nil)
	pass(t, i)
	want := i.Snapshot().Certificates
	c.now = c.now.Add(61 * 24 * time.Hour)

	for name, set := range map[string]func(){
		"write refused": func() { store.failWrite = errors.New("refused") },
		"read refused":  func() { store.failWrite, store.failGet["gameplane-pki-web"] = nil, errors.New("refused") },
	} {
		set()
		if err := i.Pass(t.Context()); err == nil || store.published[Status]["problem"] == "" {
			t.Fatalf("%s: error %v, status %v", name, err, store.published[Status])
		}
		seen, ok, err := ParseStatus(store.published[Status])
		if err != nil || !ok || !seen.Certificates["gameplane-pki-web"].NotAfter.Equal(want["gameplane-pki-web"].NotAfter) {
			t.Fatalf("%s: %+v, %v, %v; want %+v", name, seen, ok, err, want)
		}
	}
}

func TestShorterLifetimeAppliesToOldCertificates(t *testing.T) {
	store := newMemory(webParts)
	i, c := newIssuer(t, store, nil)
	pass(t, i)
	short, c2 := newIssuer(t, store, func(cfg *Config) { cfg.Lifetime, cfg.RenewBefore = time.Hour, 30*time.Minute })
	c2.now = c.now
	pass(t, short)
	for name, certificate := range short.Snapshot().Certificates {
		if certificate.NotAfter.Sub(c.now) > time.Hour {
			t.Errorf("%s still ends %s", name, certificate.NotAfter)
		}
	}
}

func TestPartListRefusals(t *testing.T) {
	for name, list := range map[string]string{
		"unknown role":           `[{"role":"other","calls":true}]`,
		"per-server role":        `[{"role":"agent","calls":true}]`,
		"unknown provider":       `[{"role":"dns-manager","instance":"other","calls":true}]`,
		"provider missing":       `[{"role":"dns-manager","calls":true}]`,
		"instance of one":        `[{"role":"api","instance":"x","calls":true}]`,
		"no use":                 `[{"role":"api"}]`,
		"serves without a name":  `[{"role":"api","serves":true}]`,
		"twice":                  `[{"role":"api","calls":true},{"role":"api","calls":true}]`,
		"a Secret name as field": `[{"role":"api","calls":true,"secret":"other"}]`,
	} {
		if _, err := parseParts(map[string][]byte{"list": []byte(list)}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if part := (Part{Role: pki.RoleDNSManager, Instance: "ovh"}); part.SecretName() != "gameplane-pki-dns-manager-ovh" {
		t.Error(part.SecretName())
	}
	if names := AllSecretNames(); len(names) != 14 || !slices.Contains(names, "gameplane-pki-dns-manager-zone") {
		t.Errorf("names %v", names)
	}
}

func TestConfiguration(t *testing.T) {
	store := newMemory(webParts)
	for name, cfg := range map[string]Config{
		"no store":         {Namespace: "system"},
		"no namespace":     {Store: store},
		"short lifetime":   {Store: store, Namespace: "system", Lifetime: time.Minute, RenewBefore: time.Second},
		"renews too late":  {Store: store, Namespace: "system", Lifetime: time.Hour, RenewBefore: 9 * time.Minute},
		"renews too early": {Store: store, Namespace: "system", Lifetime: 2 * time.Hour, RenewBefore: 61 * time.Minute},
	} {
		if _, err := New(cfg); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestStatusIsWrittenOnChangeAndHourly(t *testing.T) {
	store := newMemory(webParts)
	i, c := newIssuer(t, store, nil)
	pass(t, i)
	first := store.published[Status]["observedAt"]
	c.now = c.now.Add(time.Minute)
	pass(t, i)
	if store.published[Status]["observedAt"] != first {
		t.Fatal("written again without a change")
	}
	c.now = c.now.Add(time.Hour)
	pass(t, i)
	if store.published[Status]["observedAt"] == first {
		t.Fatal("not written for an hour")
	}
}

func TestRunStopsWithItsContext(t *testing.T) {
	store := newMemory(webParts)
	i, _ := newIssuer(t, store, func(c *Config) { c.Interval = time.Millisecond })
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := i.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if len(store.secrets) != 3 {
		t.Fatalf("Secrets %v", store.names())
	}
}
