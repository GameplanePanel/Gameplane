//go:build e2e

package e2e

import (
	"fmt"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// TestRestrictedWorkloads_ImageDefaultUser installs the chart's default Pod
// security (enforceRestricted=auto) and starts a game whose template sets no
// user. It runs serially because it upgrades the shared Helm release, and
// after the enforced-mode test, whose extra game namespace is gone by then.
func TestRestrictedWorkloads_ImageDefaultUser(t *testing.T) {
	ctx := t.Context()
	const ns = "gameplane-games"
	name := fmt.Sprintf("image-default-%d", time.Now().UnixNano())
	helmUpgradeReuseJSON(ctx, t, []string{"operator.gameNamespaces=[]"}, "podSecurity.enforceRestricted=auto")

	games, err := envInstance.K8s.CoreV1().Namespaces().Get(ctx, ns, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := games.Labels["pod-security.kubernetes.io/enforce"]; got != "baseline" {
		t.Fatalf("game namespace enforces %q, want baseline", got)
	}
	applyBusyboxTemplate(t, name)
	applyBusyboxGameServer(t, ns, name, name)
	pod := waitGameContainerReady(t, ns, name+"-0", 3*time.Minute)
	if got := pod.Annotations["gameplane.local/workload-security"]; got != "image-default" {
		t.Fatalf("workload profile = %q, want image-default", got)
	}
	if out, err := envInstance.KubectlExec(t, ns, "pod/"+name+"-0", "sh", "-c", "test $(id -u) = 0 && echo ok > /data/marker && test ! -e /var/run/secrets/kubernetes.io/serviceaccount/token"); err != nil {
		t.Fatalf("the game must run as the image's user, write its data and hold no token: %v %s", err, out)
	}
	requireAgentReady(t, ns, name)
}
