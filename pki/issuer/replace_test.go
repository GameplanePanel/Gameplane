package issuer

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/pki"
)

func annotateCA(t *testing.T, store *memory, value string) {
	t.Helper()
	secret, err := store.GetSecret(t.Context(), "system", CASecret)
	if err != nil {
		t.Fatal(err)
	}
	secret.Annotations[ReplaceKey] = value
	store.put(secret)
}

func trusted(t *testing.T, store *memory, name string) int {
	t.Helper()
	certs, err := pki.ParseCertificates(store.secrets["system/"+name].Data[pki.CAFile])
	if err != nil {
		t.Fatal(err)
	}
	return len(certs)
}

// wantStep checks the step, how many CAs every part trusts and who signed.
func wantStep(t *testing.T, store *memory, phase, step string, authorities int, signer string) {
	t.Helper()
	status := store.published[Status]
	if status["phase"] != phase || status["replacementStep"] != step || status["problem"] != "" {
		t.Fatalf("status %v, want phase %q and step %q", status, phase, step)
	}
	for _, name := range []string{"gameplane-pki-api", "gameplane-pki-web"} {
		if got := trusted(t, store, name); got != authorities {
			t.Fatalf("%s trusts %d CAs in step %q, want %d", name, got, step, authorities)
		}
		if got := store.secrets["system/"+name].Annotations[FingerprintKey]; signer != "" && got != signer {
			t.Fatalf("%s is signed by %s in step %q, want %s", name, got, step, signer)
		}
	}
}

// Every pass runs in a new issuer, so each step also proves that a restart
// loses nothing but the waiting time.
func TestReplaceCA_StepByStep(t *testing.T) {
	store := newMemory(webParts)
	i, c := newIssuer(t, store, nil)
	pass(t, i)
	wantStep(t, store, PhaseCurrent, "", 1, "")
	old := store.published[Status]["installCAFingerprint"]

	annotateCA(t, store, ReplaceStart)
	pass(t, i)
	bundle, err := pki.ParseCertificates([]byte(store.published[CABundle][pki.CAFile]))
	if err != nil || len(bundle) != 2 || store.published[Status]["replacementStep"] != replaceTrustBoth {
		t.Fatalf("%d CAs to copy in step %q (%v), want 2", len(bundle), store.published[Status]["replacementStep"], err)
	}
	pass(t, i)
	wantStep(t, store, PhaseRotating, replaceTrustBoth, 2, old)

	// A restart in the middle waits the whole time again.
	c.now = c.now.Add(defaultSettleTime - time.Second)
	i, c2 := newIssuer(t, store, nil)
	c2.now = c.now
	pass(t, i)
	c2.now = c2.now.Add(defaultSettleTime - time.Second)
	pass(t, i)
	wantStep(t, store, PhaseRotating, replaceTrustBoth, 2, old)

	c2.now = c2.now.Add(time.Second)
	pass(t, i)
	if got := i.Snapshot().CAFingerprint; got == old || got != store.published[Status]["installCAFingerprint"] {
		t.Fatalf("the metrics still describe the CA %s", got)
	}
	pass(t, i)
	next := store.published[Status]["installCAFingerprint"]
	if next == old {
		t.Fatal("the old CA still signs")
	}
	wantStep(t, store, PhaseRotating, replaceReissue, 2, next)
	if ca := store.secrets["system/"+CASecret]; len(ca.Data) != 2 {
		t.Fatalf("the CA Secret keeps %d keys, want the certificate and the key", len(ca.Data))
	}

	c2.now = c2.now.Add(defaultSettleTime)
	pass(t, i)
	pass(t, i)
	wantStep(t, store, PhaseCurrent, "", 1, next)
	if _, left := store.secrets["system/"+CASecret].Annotations[ReplaceKey]; left {
		t.Fatal("the annotation is still there")
	}
	writes := store.writes
	pass(t, i)
	if store.writes != writes {
		t.Fatal("a finished replacement still writes")
	}
}

func TestReplaceCA_WaitsForGameServers(t *testing.T) {
	store := newMemory(webParts)
	store.published[ServerStatus] = map[string]string{ServerGenerationKey: ""}
	i, c := newIssuer(t, store, nil)
	pass(t, i)
	annotateCA(t, store, ReplaceStart)
	pass(t, i)
	pass(t, i)
	c.now = c.now.Add(2 * defaultSettleTime)
	pass(t, i)
	wantStep(t, store, PhaseRotating, replaceTrustBoth, 2, "")

	// The time counts from when the last server followed.
	ca := store.secrets["system/"+CASecret]
	parsed, err := pki.ParseCA(ca.Data[pki.CAFile], ca.Data[CAKeyFile])
	if err != nil {
		t.Fatal(err)
	}
	store.published[ServerStatus] = map[string]string{ServerGenerationKey: parsed.Generation()}
	pass(t, i)
	wantStep(t, store, PhaseRotating, replaceTrustBoth, 2, "")
	c.now = c.now.Add(defaultSettleTime)
	pass(t, i)
	pass(t, i)
	wantStep(t, store, PhaseRotating, replaceReissue, 2, "")
}

func TestReplaceCA_StartedTwice(t *testing.T) {
	store := newMemory(webParts)
	i, _ := newIssuer(t, store, nil)
	pass(t, i)
	annotateCA(t, store, ReplaceStart)
	pass(t, i)
	key := store.secrets["system/"+CASecret].Data[nextKeyFile]
	annotateCA(t, store, ReplaceStart)
	pass(t, i)
	pass(t, i)
	wantStep(t, store, PhaseRotating, replaceTrustBoth, 2, "")
	if !slices.Equal(key, store.secrets["system/"+CASecret].Data[nextKeyFile]) {
		t.Fatal("a second start made a third CA")
	}
}

func TestReplaceCA_DeletedInBetween(t *testing.T) {
	store := newMemory(webParts)
	i, _ := newIssuer(t, store, nil)
	pass(t, i)
	annotateCA(t, store, ReplaceStart)
	pass(t, i)
	key := store.secrets["system/"+CASecret].Data[nextKeyFile]
	bundle := store.published[CABundle][pki.CAFile]
	delete(store.secrets, "system/"+CASecret)
	pass(t, i)
	pass(t, i)
	wantStep(t, store, PhaseRotating, replaceTrustBoth, 2, "")
	if !slices.Equal(key, store.secrets["system/"+CASecret].Data[nextKeyFile]) || store.published[CABundle][pki.CAFile] != bundle {
		t.Fatal("another CA comes next than the one that was published")
	}
}

// bundleStore cannot write the bundle.
type bundleStore struct {
	*memory
	refused error
}

func (b *bundleStore) Publish(ctx context.Context, name string, data map[string]string) error {
	if name == CABundle && b.refused != nil {
		return b.refused
	}
	return b.memory.Publish(ctx, name, data)
}

// The status says when the bundle can be copied, so it names no step whose
// bundle is not there yet.
func TestReplaceCA_NoStepWithoutItsBundle(t *testing.T) {
	store := &bundleStore{memory: newMemory(webParts)}
	i, _ := newIssuer(t, store, nil)
	pass(t, i)
	annotateCA(t, store.memory, ReplaceStart)
	store.refused = errors.New("refused")
	if err := i.Pass(t.Context()); !errors.Is(err, store.refused) {
		t.Fatalf("got %v", err)
	}

	unreadable := errors.New("unreadable")
	store.failGet[CASecret] = unreadable
	restarted, _ := newIssuer(t, store, nil)
	for name, issuer := range map[string]*Issuer{"running": i, "restarted": restarted} {
		if err := issuer.Pass(t.Context()); !errors.Is(err, unreadable) {
			t.Fatalf("%s: %v", name, err)
		}
		if got := store.published[Status]["replacementStep"]; got != "" {
			t.Fatalf("%s: step %q is named without its bundle", name, got)
		}
	}

	store.refused = nil
	delete(store.failGet, CASecret)
	pass(t, i)
	pass(t, i)
	wantStep(t, store.memory, PhaseRotating, replaceTrustBoth, 2, "")
}

func TestReplaceCA_Refused(t *testing.T) {
	for name, damage := range map[string]func(*Secret){
		"unknown value":  func(s *Secret) { s.Annotations[ReplaceKey] = "now" },
		"next CA absent": func(s *Secret) { s.Annotations[ReplaceKey] = replaceTrustBoth },
		"next key broken": func(s *Secret) {
			s.Annotations[ReplaceKey] = replaceTrustBoth
			s.Data[nextCertFile], s.Data[nextKeyFile] = []byte("x"), []byte("x")
		},
	} {
		t.Run(name, func(t *testing.T) {
			store := newMemory(webParts)
			i, c := newIssuer(t, store, nil)
			pass(t, i)
			secret, err := store.GetSecret(t.Context(), "system", CASecret)
			if err != nil {
				t.Fatal(err)
			}
			damage(secret)
			store.put(secret)
			c.now = c.now.Add(defaultSettleTime)
			if err := i.Pass(t.Context()); err == nil || store.published[Status]["problem"] == "" {
				t.Fatalf("error %v, status %v", err, store.published[Status])
			}
			if got := trusted(t, store, "gameplane-pki-api"); got != 1 {
				t.Fatalf("the parts trust %d CAs after a refused step", got)
			}
		})
	}
}

// The owner of a supplied CA takes the steps; the issuer only says when each
// one has reached every part.
func TestReplaceCA_Supplied(t *testing.T) {
	store := newMemory(webParts)
	_, oldCert, oldKey, err := pki.NewCA("mine", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	next, nextCert, nextKey, err := pki.NewCA("mine", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	supply := func(cert, key []byte) {
		store.put(&Secret{Namespace: "system", Name: "my-ca", Data: map[string][]byte{pki.CAFile: cert, CAKeyFile: key}})
	}
	supply(oldCert, oldKey)
	i, c := newIssuer(t, store, func(cfg *Config) { cfg.SuppliedCA = "my-ca" })
	both := slices.Concat(oldCert, nextCert)
	for _, step := range [][2][]byte{{oldCert, oldKey}, {both, oldKey}, {both, nextKey}, {nextCert, nextKey}} {
		supply(step[0], step[1])
		pass(t, i)
		if store.published[Status]["settled"] != "false" {
			t.Fatal("settled at once")
		}
		c.now = c.now.Add(defaultSettleTime)
		pass(t, i)
		if store.published[Status]["settled"] != "true" {
			t.Fatalf("not settled: %v", store.published[Status])
		}
	}
	wantStep(t, store, PhaseCurrent, "", 1, next.Fingerprint())
}

// failingStore cannot read what the operator published.
type failingStore struct {
	*memory
	err error
}

func (f *failingStore) Published(context.Context, string) (map[string]string, error) {
	return nil, f.err
}

func TestReplaceCA_UnreadableServerStatus(t *testing.T) {
	store := &failingStore{memory: newMemory(webParts), err: errors.New("refused")}
	i, _ := newIssuer(t, store, nil)
	if err := i.Pass(t.Context()); !errors.Is(err, store.err) {
		t.Fatalf("got %v", err)
	}
	if len(store.secrets) != 3 {
		t.Fatal("the certificates must be issued anyway")
	}
}

// Game servers follow the last change too before the replacement is over.
func TestReplaceCA_EndsWhenTheOldCAIsGoneEverywhere(t *testing.T) {
	store := newMemory(webParts)
	i, c := newIssuer(t, store, nil)
	pass(t, i)
	follow := func() {
		t.Helper()
		secret := store.secrets["system/"+CASecret]
		ca, err := pki.ParseCA(secret.Data[pki.CAFile], secret.Data[CAKeyFile])
		if err != nil {
			t.Fatal(err)
		}
		store.published[ServerStatus] = map[string]string{ServerGenerationKey: ca.Generation()}
	}
	annotateCA(t, store, ReplaceStart)
	pass(t, i)
	for _, step := range []string{replaceTrustBoth, replaceReissue} {
		pass(t, i)
		wantStep(t, store, PhaseRotating, step, 2, "")
		follow()
		pass(t, i)
		c.now = c.now.Add(defaultSettleTime)
		pass(t, i)
	}
	pass(t, i)
	wantStep(t, store, PhaseRotating, replaceFinish, 1, "")

	follow()
	pass(t, i)
	wantStep(t, store, PhaseCurrent, "", 1, "")
	if got := store.published[CABundle][pki.CAFile]; got != string(store.secrets["system/"+CASecret].Data[pki.CAFile]) {
		t.Fatal("the end is reported with the old bundle")
	}
}

// With an operator, a missing report is not a report of no servers.
func TestReplaceCA_WaitsForTheOperator(t *testing.T) {
	store := newMemory(webParts)
	store.lists["operator"] = []byte(`[{"role":"operator","serves":true,"calls":true,"dnsNames":["operator"]}]`)
	i, c := newIssuer(t, store, nil)
	pass(t, i)
	annotateCA(t, store, ReplaceStart)
	pass(t, i)
	pass(t, i)
	c.now = c.now.Add(2 * defaultSettleTime)
	pass(t, i)
	wantStep(t, store, PhaseRotating, replaceTrustBoth, 2, "")
}

func TestReplaceCA_UnreadableCAKeepsTheStep(t *testing.T) {
	refused := errors.New("refused")
	fresh := newMemory(webParts)
	fresh.failGet[CASecret] = refused
	i, _ := newIssuer(t, fresh, nil)
	if err := i.Pass(t.Context()); !errors.Is(err, refused) || fresh.published[Status]["phase"] != PhaseUnknown {
		t.Fatalf("error %v, status %v", err, fresh.published[Status])
	}

	store := newMemory(webParts)
	i, _ = newIssuer(t, store, nil)
	pass(t, i)
	annotateCA(t, store, ReplaceStart)
	pass(t, i)
	pass(t, i)
	certificates := store.published[Status][certificatesKey]
	store.failGet[CASecret] = refused
	restarted, _ := newIssuer(t, store, nil)
	for name, issuer := range map[string]*Issuer{"running": i, "restarted": restarted} {
		if err := issuer.Pass(t.Context()); !errors.Is(err, refused) {
			t.Fatalf("%s: %v", name, err)
		}
		got := store.published[Status]
		if got["phase"] != PhaseRotating || got["replacementStep"] != replaceTrustBoth || got[certificatesKey] != certificates {
			t.Fatalf("%s: status %v", name, got)
		}
	}
}

// A CA that has ended cannot take the first step, so the new one signs at once.
func TestReplaceCA_AfterItsEnd(t *testing.T) {
	for _, step := range []string{"", replaceTrustBoth} {
		t.Run("ended in step "+step, func(t *testing.T) {
			store := newMemory(webParts)
			i, c := newIssuer(t, store, nil)
			pass(t, i)
			end := i.Snapshot().CANotAfter
			if step != "" {
				c.now = end.Add(-time.Hour)
				annotateCA(t, store, ReplaceStart)
				pass(t, i)
			}
			c.now = end.Add(time.Hour)
			if step == "" {
				if err := i.Pass(t.Context()); err == nil || !strings.Contains(store.published[Status]["problem"], ReplaceKey) {
					t.Fatalf("the status does not say what to do: %v, %v", err, store.published[Status])
				}
				annotateCA(t, store, ReplaceStart)
			}
			for range 3 {
				_ = i.Pass(t.Context()) // Fails until the new CA signs.
			}
			wantStep(t, store, PhaseRotating, replaceReissue, 2, store.published[Status]["installCAFingerprint"])
			c.now = c.now.Add(defaultSettleTime)
			pass(t, i)
			pass(t, i)
			wantStep(t, store, PhaseCurrent, "", 1, "")
		})
	}
}

// startingStore cannot read the status once and cannot publish at first.
type startingStore struct {
	*memory
	unread  bool
	refused error
}

func (s *startingStore) Published(ctx context.Context, name string) (map[string]string, error) {
	if name == Status && !s.unread {
		s.unread = true
		return nil, errors.New("not yet")
	}
	return s.memory.Published(ctx, name)
}

func (s *startingStore) Publish(ctx context.Context, name string, data map[string]string) error {
	if s.refused != nil {
		return s.refused
	}
	return s.memory.Publish(ctx, name, data)
}

// An older status must not replace what the issuer has seen since.
func TestReplaceCA_AnOldStatusComesTooLate(t *testing.T) {
	store := newMemory(webParts)
	i, _ := newIssuer(t, store, nil)
	pass(t, i)
	annotateCA(t, store, ReplaceStart)

	starting := &startingStore{memory: store, refused: errors.New("refused")}
	i, _ = newIssuer(t, starting, nil)
	if err := i.Pass(t.Context()); !errors.Is(err, starting.refused) {
		t.Fatalf("got %v", err)
	}
	starting.refused = nil
	store.failGet[CASecret] = errors.New("unreadable")
	if err := i.Pass(t.Context()); err == nil {
		t.Fatal("an unreadable CA must be an error")
	}
	if got := store.published[Status]; got["phase"] != PhaseRotating || got["replacementStep"] != replaceTrustBoth {
		t.Fatalf("the replacement is hidden: %v", got)
	}
}

// With neither the CA nor the last status there is nothing to say, so what is
// published stays.
func TestReplaceCA_NothingReadableKeepsTheStatus(t *testing.T) {
	store := newMemory(webParts)
	i, _ := newIssuer(t, store, nil)
	pass(t, i)
	annotateCA(t, store, ReplaceStart)
	pass(t, i)
	before := maps.Clone(store.published[Status])

	refused := errors.New("refused")
	store.failGet[CASecret] = refused
	i, _ = newIssuer(t, &startingStore{memory: store}, nil)
	if err := i.Pass(t.Context()); !errors.Is(err, refused) {
		t.Fatalf("got %v", err)
	}
	if got := store.published[Status]; !maps.Equal(got, before) {
		t.Fatalf("status %v, want %v", got, before)
	}
}
