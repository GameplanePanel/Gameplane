//go:build e2e

package e2e

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"slices"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// featureAccessCheckContainer fails unless the container runs non-root, with
// a read-only root filesystem, the default seccomp profile and no capability.
func featureAccessCheckContainer(t *testing.T, pod corev1.PodSpec, c corev1.Container) {
	t.Helper()
	sc, psc := c.SecurityContext, pod.SecurityContext
	if sc == nil {
		t.Fatalf("container %s has no security context", c.Name)
	}
	if psc == nil {
		psc = &corev1.PodSecurityContext{}
	}
	yes := func(v *bool) bool { return v != nil && *v }
	if !yes(sc.RunAsNonRoot) && !yes(psc.RunAsNonRoot) {
		t.Errorf("%s may run as root", c.Name)
	}
	for _, uid := range []*int64{sc.RunAsUser, psc.RunAsUser} {
		if uid != nil && *uid == 0 {
			t.Errorf("%s runs as user 0", c.Name)
		}
	}
	if !yes(sc.ReadOnlyRootFilesystem) {
		t.Errorf("%s has a writable root filesystem", c.Name)
	}
	profile := sc.SeccompProfile
	if profile == nil {
		profile = psc.SeccompProfile
	}
	if profile == nil || profile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Errorf("%s lacks the RuntimeDefault seccomp profile", c.Name)
	}
	if sc.Capabilities == nil || !slices.Contains(sc.Capabilities.Drop, "ALL") || len(sc.Capabilities.Add) != 0 {
		t.Errorf("%s keeps capabilities", c.Name)
	}
	if sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation {
		t.Errorf("%s allows privilege escalation", c.Name)
	}
}

func featureAccessHardened(t *testing.T, deployment string) {
	t.Helper()
	d, err := envInstance.K8s.AppsV1().Deployments(featureAccessSystemNS).Get(t.Context(), deployment, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get %s: %v", deployment, err)
	}
	spec := d.Spec.Template.Spec
	if d.Status.ReadyReplicas < 1 {
		t.Fatalf("%s is not running with these settings", deployment)
	}
	for _, c := range slices.Concat(spec.InitContainers, spec.Containers) {
		featureAccessCheckContainer(t, spec, c)
	}
}

func TestFeatureAccess_ControlPlaneHardening(t *testing.T) {
	t.Parallel()
	for _, deployment := range []string{"gameplane-operator", "gameplane-api"} {
		t.Run(deployment+"_pod_is_hardened", func(t *testing.T) { featureAccessHardened(t, deployment) })
	}
}

// featureAccessForeignCert is a client certificate no panel CA signed.
func featureAccessForeignCert(t *testing.T) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "gameplane-api"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// featureAccessMTLS checks who one mTLS listener of a pod talks to.
func featureAccessMTLS(t *testing.T, pod, host string, port int) {
	t.Helper()
	secrets := envInstance.K8s.CoreV1().Secrets(featureAccessSystemNS)
	client, err := secrets.Get(t.Context(), "gameplane-agent-client", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ca, err := secrets.Get(t.Context(), "gameplane-agent-ca", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	cert, err := tls.X509KeyPair(client.Data["tls.crt"], client.Data["tls.key"])
	if err != nil {
		t.Fatal("panel client keypair cannot be loaded")
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca.Data["ca.crt"]) {
		t.Fatal("agent CA cannot be loaded")
	}
	get := func(config *tls.Config) error {
		// kubectl ends a port-forward whose connection the pod resets, as a
		// refused handshake does.
		local, stop := envInstance.PortForward(t, featureAccessGames, "pod/"+pod, port)
		defer stop()
		config.RootCAs = pool
		cli := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{
			TLSClientConfig: config, DisableKeepAlives: true,
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, fmt.Sprintf("127.0.0.1:%d", local))
			},
		}}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://"+host+"/healthz", nil)
		if err != nil {
			return err
		}
		resp, err := cli.Do(req)
		if err != nil {
			return err
		}
		_, err = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return err
	}
	panel := func() *tls.Config {
		return &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}
	}
	envInstance.EventuallyNoErr(t, 2*time.Minute, func() error { return get(panel()) })

	if err := get(&tls.Config{MinVersion: tls.VersionTLS12}); err == nil {
		t.Error("answered without a client certificate")
	}
	foreign := featureAccessForeignCert(t)
	// Send it even though the server does not list its issuer.
	if err := get(&tls.Config{MinVersion: tls.VersionTLS12,
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return &foreign, nil },
	}); err == nil {
		t.Error("answered a certificate from another CA")
	}
	old := panel()
	old.MinVersion, old.MaxVersion = tls.VersionTLS10, tls.VersionTLS11
	if err := get(old); err == nil {
		t.Error("accepted TLS below 1.2")
	}
	// The listener is still there, so the refusals were the TLS rules.
	if err := get(panel()); err != nil {
		t.Errorf("panel certificate after the refusals: %v", err)
	}
}

func TestFeatureAccess_GameSidecars(t *testing.T) {
	t.Parallel()
	const ns = featureAccessGames
	tmpl, name := featureAccessName("fa-mtls-tmpl"), featureAccessName("fa-mtls")
	applyBusyboxTemplate(t, tmpl)
	applyBusyboxGameServerWithCapture(t, ns, name, tmpl)
	pod := name + "-0"
	var spec corev1.PodSpec
	envInstance.Eventually(t, 5*time.Minute, func() (bool, string) {
		p, err := envInstance.K8s.CoreV1().Pods(ns).Get(t.Context(), pod, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		spec = p.Spec
		ready := slices.ContainsFunc(p.Status.Conditions, func(c corev1.PodCondition) bool {
			return c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue
		})
		return ready, "pod phase " + string(p.Status.Phase)
	})

	t.Run("agent_sidecar_is_hardened", func(t *testing.T) {
		all := slices.Concat(spec.InitContainers, spec.Containers)
		i := slices.IndexFunc(all, func(c corev1.Container) bool { return c.Name == "agent" })
		if i < 0 {
			t.Fatal("no agent container")
		}
		featureAccessCheckContainer(t, spec, all[i])
	})

	host := name + "-agent." + ns + ".svc.cluster.local"
	t.Run("agent_requires_the_panel_certificate", func(t *testing.T) { featureAccessMTLS(t, pod, host, 8090) })
	t.Run("capture_sidecar_requires_the_panel_certificate", func(t *testing.T) { featureAccessMTLS(t, pod, host, 9091) })
}
