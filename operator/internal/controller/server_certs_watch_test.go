package controller

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/event"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	"github.com/GameplanePanel/gameplane/pki"
	"github.com/GameplanePanel/gameplane/pki/issuer"
)

func watchedServer(name string) *gameplanev1alpha1.GameServer {
	return &gameplanev1alpha1.GameServer{ObjectMeta: metav1.ObjectMeta{Namespace: "games", Name: name, UID: "uid-1"}}
}

func watchedSecret(t *testing.T, ca *pki.CA, gs *gameplanev1alpha1.GameServer, name string, lifetime time.Duration) *corev1.Secret {
	t.Helper()
	m, err := ca.Issue(pki.Request{
		Identity: pki.Identity{Role: pki.RoleAgent, Namespace: gs.Namespace, Server: gs.Name},
		DNSNames: []string{"a"}, Serves: true, Lifetime: lifetime,
	}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: gs.Namespace, Name: name, OwnerReferences: []metav1.OwnerReference{{
			APIVersion: "gameplane.local/v1alpha1", Kind: "GameServer", Name: gs.Name, UID: gs.UID, Controller: ptr.To(true),
		}}},
		Data: certificateData(m),
	}
}

func watchPass(t *testing.T, ca *corev1.Secret, objects ...client.Object) ([]string, *published) {
	t.Helper()
	out := &published{}
	stale := make(chan event.GenericEvent, 10)
	reader := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(append(objects, ca)...).Build()
	w := &serverCertificateWatcher{
		certificates: &InstallCertificates{Reader: reader, Namespace: ca.Namespace, Name: ca.Name, Lifetime: 10 * time.Hour, RenewBefore: time.Hour, Publisher: out},
		reader:       reader, stale: stale,
	}
	if err := w.pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := w.pass(t.Context()); err != nil || out.count != 1 {
		t.Fatalf("written %d times, %v; an unchanged state is written once", out.count, err)
	}
	close(stale)
	var woken []string
	for e := range stale {
		woken = append(woken, e.Object.GetName())
	}
	slices.Sort(woken)
	return slices.Compact(woken), out
}

func installCASecret(t *testing.T) (*pki.CA, *corev1.Secret) {
	t.Helper()
	ca, certPEM, keyPEM, err := pki.NewCA("install", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return ca, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "system", Name: issuer.CASecret},
		Data:       map[string][]byte{"ca.crt": certPEM, "ca.key": keyPEM},
	}
}

func TestServerCertificateWatcher(t *testing.T) {
	ca, caSecret := installCASecret(t)
	other, _ := installCASecret(t)
	gs := watchedServer("a")
	foreign := watchedSecret(t, other, gs, captureTLSSecretName(gs), 10*time.Hour)
	foreign.OwnerReferences = nil

	for name, tc := range map[string]struct {
		secrets []client.Object
		behind  bool
	}{
		"no Secret yet":         {},
		"current":               {secrets: []client.Object{watchedSecret(t, ca, gs, agentTLSSecretName(gs), 10*time.Hour)}},
		"not its own Secret":    {secrets: []client.Object{foreign}},
		"another CA":            {secrets: []client.Object{watchedSecret(t, other, gs, agentTLSSecretName(gs), 10*time.Hour)}, behind: true},
		"capture on another CA": {secrets: []client.Object{watchedSecret(t, other, gs, captureTLSSecretName(gs), 10*time.Hour)}, behind: true},
		"valid for too long":    {secrets: []client.Object{watchedSecret(t, ca, gs, agentTLSSecretName(gs), 20*time.Hour)}, behind: true},
		"tunnel that ends soon": {secrets: []client.Object{watchedSecret(t, ca, gs, tunnelTLSSecretName(gs), 30*time.Minute)}, behind: true},
	} {
		t.Run(name, func(t *testing.T) {
			woken, out := watchPass(t, caSecret.DeepCopy(), append(slices.Clone(tc.secrets), gs.DeepCopy())...)
			if got := len(woken) == 1; got != tc.behind {
				t.Fatalf("woke %v, want behind=%v", woken, tc.behind)
			}
			want, total := ca.Generation(), "0"
			if tc.behind {
				want, total = "", "1"
			}
			if out.name != issuer.ServerStatus || out.data[issuer.ServerGenerationKey] != want || out.data["behindTotal"] != total {
				t.Fatalf("published %+v", out)
			}
		})
	}
}

func TestServerCertificateWatcher_Errors(t *testing.T) {
	_, caSecret := installCASecret(t)
	reader := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(caSecret).Build()
	refused := errors.New("refused")
	certificates := &InstallCertificates{Reader: reader, Namespace: "system", Name: "absent", Publisher: &published{err: refused}}
	w := &serverCertificateWatcher{certificates: certificates, reader: reader}
	if err := w.pass(t.Context()); err == nil {
		t.Fatal("a missing CA must be an error")
	}
	certificates.Name = caSecret.Name
	if err := w.pass(t.Context()); !errors.Is(err, refused) {
		t.Fatalf("got %v", err)
	}
}

// refusingReader answers like the operator's cache for a namespace it has no
// right to read Secrets in.
type refusingReader struct {
	client.Reader
	namespace string
}

func (r refusingReader) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if _, ok := obj.(*corev1.Secret); ok && key.Namespace == r.namespace {
		return errors.New("unknown namespace for the cache")
	}
	return r.Reader.Get(ctx, key, obj, opts...)
}

// One server that cannot be read must not stop the report on the others.
func TestServerCertificateWatcher_UnreadableNamespace(t *testing.T) {
	ca, caSecret := installCASecret(t)
	gs, stray := watchedServer("a"), watchedServer("b")
	stray.Namespace = "elsewhere"
	reader := refusingReader{namespace: stray.Namespace, Reader: fake.NewClientBuilder().WithScheme(testScheme(t)).
		WithObjects(caSecret, gs, stray, watchedSecret(t, ca, gs, agentTLSSecretName(gs), 10*time.Hour)).Build()}
	for name, tc := range map[string]struct {
		namespaces       []string
		generation, list string
	}{
		"not managed": {namespaces: []string{"games"}, generation: ca.Generation()},
		"managed":     {list: "elsewhere/b"},
	} {
		t.Run(name, func(t *testing.T) {
			out := &published{}
			w := &serverCertificateWatcher{
				certificates: &InstallCertificates{
					Reader: reader, Namespace: caSecret.Namespace, Name: caSecret.Name,
					Lifetime: 10 * time.Hour, RenewBefore: time.Hour, Publisher: out, Namespaces: tc.namespaces,
				},
				reader: reader, stale: make(chan event.GenericEvent, 1),
			}
			if err := w.pass(t.Context()); (err != nil) != (tc.list != "") {
				t.Fatalf("got %v", err)
			}
			if out.data[issuer.ServerGenerationKey] != tc.generation || out.data["behind"] != tc.list {
				t.Fatalf("published %v", out.data)
			}
		})
	}

	r, out := legacyReporter(t)
	r.Reader, r.Namespaces = reader, []string{"games"}
	if err := r.pass(t.Context()); err != nil || out.data["phase"] != phaseInstallOnly {
		t.Fatalf("report on old certificates: %v, %v", out.data, err)
	}
}
