package controller

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	"github.com/GameplanePanel/gameplane/pki"
)

func TestServerCertificateCollector(t *testing.T) {
	// Issued in 1970, so that the ends are short numbers.
	epoch := time.Unix(0, 0)
	ca, _, _, err := pki.NewCA("gameplane-ca", epoch)
	if err != nil {
		t.Fatal(err)
	}
	server := func(name string) *gameplanev1alpha1.GameServer {
		return &gameplanev1alpha1.GameServer{ObjectMeta: metav1.ObjectMeta{Namespace: "games", Name: name, UID: types.UID("uid-" + name)}}
	}
	arena, bare := server("arena"), server("bare")
	secret := func(name string, owner *gameplanev1alpha1.GameServer, role pki.Role, lifetime time.Duration) *corev1.Secret {
		m, err := ca.Issue(pki.Request{
			Identity: pki.Identity{Role: role, Namespace: "games", Server: owner.Name},
			DNSNames: []string{"part.games.svc"}, Serves: true, Lifetime: lifetime,
		}, epoch)
		if err != nil {
			t.Fatal(err)
		}
		return &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: "games", Name: name, OwnerReferences: []metav1.OwnerReference{
				*metav1.NewControllerRef(owner, gameplanev1alpha1.GroupVersion.WithKind("GameServer")),
			}},
			Data: certificateData(m),
		}
	}
	unreadable := secret(captureTLSSecretName(bare), bare, pki.RoleCapture, time.Hour)
	unreadable.Data[corev1.TLSCertKey] = []byte("not a certificate")

	collector := NewServerCertificateCollector(fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(
		arena, bare, unreadable,
		secret(agentTLSSecretName(arena), arena, pki.RoleAgent, 1000*time.Second),
		secret(tunnelTLSSecretName(arena), arena, pki.RoleTunnel, 2000*time.Second),
		// It has the name of bare's Secret, but belongs to another server.
		secret(agentTLSSecretName(bare), arena, pki.RoleAgent, 3000*time.Second),
	).Build())
	want := `
# HELP gameplane_pki_server_certificate_not_after_seconds End of validity of a certificate that belongs to one game server, as a Unix time.
# TYPE gameplane_pki_server_certificate_not_after_seconds gauge
gameplane_pki_server_certificate_not_after_seconds{role="agent",server="arena",server_namespace="games"} 1000
gameplane_pki_server_certificate_not_after_seconds{role="tunnel",server="arena",server_namespace="games"} 2000
`
	if err := testutil.CollectAndCompare(collector, strings.NewReader(want)); err != nil {
		t.Fatal(err)
	}

	// A cache that is not ready must not fail the whole scrape.
	if n := testutil.CollectAndCount(NewServerCertificateCollector(fake.NewClientBuilder().WithScheme(testScheme(t)).
		WithInterceptorFuncs(interceptor.Funcs{
			List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
				return errors.New("cache not ready")
			},
		}).Build())); n != 0 {
		t.Errorf("a failed list: %d samples", n)
	}
}
