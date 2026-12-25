//go:build e2e

package e2e

import (
	"os"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// TestNetworkIsolation_BundledDatabase checks the NetworkPolicy of the
// bundled panel database where the network plugin enforces it (spec 055
// FR-007): the panel and CloudNativePG reach the database, since the copy
// becomes healthy and the administrator signs in; a Pod that carries the
// panel's label is let in; any other Pod, in the same namespace or another
// one, is not, on the database port or on the status port.
func TestNetworkIsolation_BundledDatabase(t *testing.T) {
	if _, err := envInstance.Dyn.Resource(cnpgClusters).Namespace("default").List(t.Context(), metav1.ListOptions{}); err != nil {
		if apierrors.IsNotFound(err) && os.Getenv("GITHUB_ACTIONS") != "true" {
			t.Skip("CloudNativePG is not installed: run deploy/kind/cnpg.sh install first")
		}
		t.Fatalf("CloudNativePG is not installed in the network-isolation cluster: %v", err)
	}
	p := &standalonePanel{t: t, password: recoveryRandom(t), extraSets: []string{"api.db.driver=postgres", "api.db.bundled.instances=1"}}
	p.install(standaloneAllowedCIDR(t))
	bundledDBWaitHealthy(t, standaloneNamespace, 1, 5*time.Minute)
	p.bootstrapAdmin()
	admin := p.login()
	defer admin.Close()

	pods := bundledDBPods(t, standaloneNamespace)
	if len(pods) != 1 || pods[0].Status.PodIP == "" {
		t.Fatalf("database Pods: %d, want 1 with an address", len(pods))
	}
	ip := pods[0].Status.PodIP
	const connect = `nc -w 3 "$1" "$2" </dev/null`
	asPanel := isolationClient(t, standaloneNamespace, "bundled-db-as-panel", map[string]string{"app.kubernetes.io/name": "gameplane-api"})
	isolationAttempt(t, standaloneNamespace, asPanel, true, connect, ip, "5432")
	isolationAttempt(t, standaloneNamespace, asPanel, false, connect, ip, "8000")
	neighbour := isolationClient(t, standaloneNamespace, "bundled-db-neighbour", map[string]string{"app.kubernetes.io/name": "something-else"})
	foreign := isolationClient(t, "default", "bundled-db-foreign", map[string]string{"app.kubernetes.io/name": "gameplane-api"})
	for _, port := range []string{"5432", "8000"} {
		isolationAttempt(t, standaloneNamespace, neighbour, false, connect, ip, port)
		isolationAttempt(t, "default", foreign, false, connect, ip, port)
	}
}
