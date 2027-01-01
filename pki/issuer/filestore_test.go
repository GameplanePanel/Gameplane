package issuer

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/pki"
)

func fileIssuer(t *testing.T, dir string) *Issuer {
	t.Helper()
	store, err := NewFileStore(dir, []Part{
		{Role: pki.RoleAPI, Serves: true, Calls: true, DNSNames: []string{"api"}}, {Role: pki.RoleWeb, Calls: true},
	}, map[string]int{"gameplane-pki-web": os.Getuid()})
	if err != nil {
		t.Fatal(err)
	}
	i, _ := newIssuer(t, store, nil)
	return i
}

func TestFileStoreKeepsAPanelAcrossRestarts(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pki")
	pass(t, fileIssuer(t, dir))
	api := pki.DirSource(filepath.Join(dir, "gameplane-pki-api"))
	if err := pki.Check(api); err != nil {
		t.Fatal(err)
	}
	before, err := api.Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(dir, "gameplane-pki-web")); err != nil {
		t.Fatal(err)
	}
	pass(t, fileIssuer(t, dir))
	after, err := api.Load()
	if err != nil || string(after.Cert) != string(before.Cert) || string(after.CA) != string(before.CA) {
		t.Fatalf("a restart changed the certificate or the CA (%v)", err)
	}
	if err := pki.Check(pki.DirSource(filepath.Join(dir, "gameplane-pki-web"))); err != nil {
		t.Fatalf("a removed folder did not come back: %v", err)
	}
}

func TestFileStoreModes(t *testing.T) {
	dir := t.TempDir()
	pass(t, fileIssuer(t, dir))
	for path, want := range map[string]os.FileMode{
		"gameplane-ca": 0o700, "gameplane-pki-api": 0o700, "gameplane-ca/ca.key": 0o600, "gameplane-pki-web/tls.key": 0o600,
		"gameplane-ca-bundle": 0o755, "gameplane-pki-status": 0o755,
	} {
		info, err := os.Stat(filepath.Join(dir, path))
		if err != nil {
			t.Fatal(err)
		}
		// The umask of the test run may take rights away, never add any.
		if got := info.Mode().Perm(); got&^want != 0 {
			t.Errorf("%s has mode %o, want at most %o", path, got, want)
		}
	}
}

func TestFileStoreReplacesAGeneration(t *testing.T) {
	dir := t.TempDir()
	store, err := NewFileStore(dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetSecret(t.Context(), "", "a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing Secret: %v", err)
	}
	for _, value := range []string{"one", "two"} {
		if err := store.UpdateSecret(t.Context(), &Secret{Name: "a", Data: map[string][]byte{"k": []byte(value)}}); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(filepath.Join(dir, "a", "k")); err != nil || string(got) != value {
			t.Fatalf("read %q (%v), want %q", got, err, value)
		}
	}
	entries, err := os.ReadDir(filepath.Join(dir, "a"))
	if err != nil {
		t.Fatal(err)
	}
	generations := 0
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "..g") {
			generations++
		}
	}
	if generations != 1 {
		t.Fatalf("%d generations left, want 1", generations)
	}
	secret, err := store.GetSecret(t.Context(), "", "a")
	if err != nil || string(secret.Data["k"]) != "two" || !secret.managed() {
		t.Fatalf("%+v, %v", secret, err)
	}
	if err := store.DeleteSecret(t.Context(), secret); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetSecret(t.Context(), "", "a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
}

// A write removes the generation that a reader may have just looked up.
func TestFileStoreCanBeReadWhileItChanges(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pki")
	pass(t, fileIssuer(t, dir))
	source := pki.DirSource(filepath.Join(dir, "gameplane-pki-api"))
	m, err := source.Load()
	if err != nil {
		t.Fatal(err)
	}
	store, err := NewFileStore(dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	written := make(chan error, 1)
	go func() {
		for range 200 {
			if err := store.UpdateSecret(t.Context(), &Secret{Name: "gameplane-pki-api", Data: map[string][]byte{
				pki.CertFile: m.Cert, pki.KeyFile: m.Key, pki.CAFile: m.CA,
			}}); err != nil {
				written <- err
				return
			}
			time.Sleep(time.Millisecond)
		}
		written <- nil
	}()
	for {
		select {
		case err := <-written:
			if err != nil {
				t.Fatal(err)
			}
			return
		default:
			if _, err := source.Load(); err != nil {
				t.Fatal(err)
			}
		}
	}
}
