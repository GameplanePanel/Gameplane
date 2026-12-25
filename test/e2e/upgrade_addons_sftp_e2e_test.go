//go:build e2e

package e2e

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const sftpTokenSecret = "gameplane-sftp-service-token"

// sftpKept is what users and the panel rely on across the move: the key that
// clients have pinned, the token the panel knows, and the endpoint's address.
type sftpKept struct {
	secretUID  map[string]types.UID
	secretData map[string]map[string][]byte
	serviceUID types.UID
	clusterIP  string
	ports      []corev1.ServicePort
}

func readSFTPKept(t *testing.T) sftpKept {
	t.Helper()
	kept := sftpKept{secretUID: map[string]types.UID{}, secretData: map[string]map[string][]byte{}}
	for _, name := range []string{sftpHostKeySecret, sftpTokenSecret} {
		s, err := envInstance.K8s.CoreV1().Secrets(sftpSystemNS).Get(t.Context(), name, metav1.GetOptions{})
		if err != nil {
			t.Fatalf("get Secret %s: %v", name, err)
		}
		if len(s.Data) == 0 {
			t.Fatalf("Secret %s is empty", name)
		}
		kept.secretUID[name], kept.secretData[name] = s.UID, s.Data
	}
	svc, err := envInstance.K8s.CoreV1().Services(sftpSystemNS).Get(t.Context(), sftpRelease, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get the SFTP Service: %v", err)
	}
	if len(svc.Spec.Ports) != 1 || svc.Spec.Ports[0].NodePort == 0 {
		t.Fatalf("SFTP Service ports = %+v, want one with a node port", svc.Spec.Ports)
	}
	kept.serviceUID, kept.clusterIP, kept.ports = svc.UID, svc.Spec.ClusterIP, svc.Spec.Ports
	return kept
}

// requireSFTPKept compares without printing key material.
func requireSFTPKept(t *testing.T, when string, want sftpKept) {
	t.Helper()
	got := readSFTPKept(t)
	for name, uid := range want.secretUID {
		if got.secretUID[name] != uid {
			t.Fatalf("Secret %s is another object %s", name, when)
		}
		if !maps.EqualFunc(got.secretData[name], want.secretData[name], slices.Equal[[]byte]) {
			t.Fatalf("Secret %s has other content %s", name, when)
		}
	}
	if got.serviceUID != want.serviceUID || got.clusterIP != want.clusterIP || !slices.Equal(got.ports, want.ports) {
		t.Fatalf("SFTP Service %s: uid %s at %s %+v, want uid %s at %s %+v", when,
			got.serviceUID, got.clusterIP, got.ports, want.serviceUID, want.clusterIP, want.ports)
	}
}

// offeredSFTPHostKey is the key the endpoint shows a client. It stops at the
// key exchange, so no login reaches the API and its rate limit.
func offeredSFTPHostKey(t *testing.T) ssh.PublicKey {
	t.Helper()
	port, stop := envInstance.PortForward(t, sftpSystemNS, sftpService, sftpServicePort)
	defer stop()
	seen := errors.New("host key seen")
	var offered ssh.PublicKey
	envInstance.Eventually(t, time.Minute, func() (bool, string) {
		conn, err := ssh.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port), &ssh.ClientConfig{
			User: "known-hosts",
			HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
				offered = key
				return seen
			},
			Timeout: 20 * time.Second,
		})
		if err == nil {
			_ = conn.Close()
		}
		return offered != nil, fmt.Sprintf("SSH handshake: %v", err)
	})
	return offered
}

// TestSFTP_UpgradeSplit moves SFTP from the main chart to its add-on (spec
// 058, user story 1). The bucket's release first renders the SFTP objects
// itself, as it did before the split.
//
//   - the upgrade is refused while the old setting is on;
//   - without it, the upgrade removes the endpoint and keeps its host key,
//     service token and Service;
//   - the add-on takes the same objects over: the same address answers with the
//     same host key, so a client with an old known_hosts entry sees no warning.
//
// It is not parallel, so it runs before TestSFTP_Lifecycle, which starts
// without SFTP: the add-on is uninstalled at the end. That keeps both Secrets.
// It makes no login.
func TestSFTP_UpgradeSplit(t *testing.T) {
	p := newSplitPanel(t, sftpSystemNS, "gameplane")
	const values = "serviceType=NodePort"
	legacy := p.legacyChart(legacyAddonTemplate(t, sftpRelease, sftpSystemNS, values))
	if out, err := p.helm("upgrade", p.release, legacy, "--reuse-values", "--wait", "--timeout", "6m"); err != nil {
		t.Fatalf("give the main release its SFTP objects: %v\n%s", err, out)
	}
	kept := readSFTPKept(t)
	known := offeredSFTPHostKey(t)
	if want := sftpHostKey(t); string(known.Marshal()) != string(want.Marshal()) {
		t.Fatalf("host key before the upgrade = %s, want the one in the Secret, %s", ssh.FingerprintSHA256(known), ssh.FingerprintSHA256(want))
	}
	revision := p.revision()

	out, err := p.helm("upgrade", p.release, p.chart, "--reuse-values", "--set", "sftp.enabled=true")
	if err == nil {
		t.Fatalf("the upgrade with the old setting on succeeded\n%s", out)
	}
	for _, want := range []string{"sftp.enabled=true", "helm install gameplane-sftp oci://ghcr.io/gameplanepanel/charts/gameplane-sftp"} {
		if !strings.Contains(out, want) {
			t.Fatalf("refusal lacks %q:\n%s", want, out)
		}
	}
	if got := p.revision(); got != revision {
		t.Fatalf("release history = %s after the refusal, want %s", got, revision)
	}
	requireSFTPKept(t, "after a refused upgrade", kept)

	if out, err := p.helm("upgrade", p.release, p.chart, "--reuse-values", "--wait", "--timeout", "6m"); err != nil {
		t.Fatalf("upgrade to the chart after the split: %v\n%s", err, out)
	}
	if !p.handsOver() {
		t.Fatal("the upgrade had no hand-over step, want one for the SFTP Secrets and Service")
	}
	requireSFTPKept(t, "after the upgrade", kept)
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		_, err := envInstance.K8s.AppsV1().Deployments(sftpSystemNS).Get(t.Context(), sftpRelease, metav1.GetOptions{})
		return apierrors.IsNotFound(err), fmt.Sprintf("get the SFTP Deployment: %v, want it gone", err)
	})

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		if out, err := addonHelm(ctx, "uninstall", sftpRelease, "--namespace", sftpSystemNS, "--ignore-not-found", "--wait", "--timeout", "2m"); err != nil {
			t.Errorf("uninstall the SFTP add-on: %v\n%s", err, out)
		}
	})
	upgradeAddon(t, sftpRelease, sftpSystemNS, values)
	requireSFTPKept(t, "after the add-on install", kept)
	svc, err := envInstance.K8s.CoreV1().Services(sftpSystemNS).Get(t.Context(), sftpRelease, metav1.GetOptions{})
	if err != nil || svc.Annotations["meta.helm.sh/release-name"] != sftpRelease {
		t.Fatalf("SFTP Service after the add-on install: err %v, want it owned by %s", err, sftpRelease)
	}
	if got := offeredSFTPHostKey(t); string(got.Marshal()) != string(known.Marshal()) {
		t.Fatalf("host key after the move = %s, want %s: every client would see a changed-key warning",
			ssh.FingerprintSHA256(got), ssh.FingerprintSHA256(known))
	}
}
