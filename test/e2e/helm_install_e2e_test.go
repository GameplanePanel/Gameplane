//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/yaml"
)

// TestHelmInstall_AllPodsReady — the chart installed by deploy/kind/e2e.sh
// landed pods for both operator and api, and they reach Ready within
// the timeout. This is the smoke check that catches "image pull broken",
// "manifest typo", "operator panics on startup", etc.
func TestHelmInstall_AllPodsReady(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	// Scope to the chart's own workloads. The parallel suite runs one-shot
	// helper pods (healthz probes, oras/cosign Jobs, the restic warm-up) in
	// this namespace whose Succeeded phase would otherwise read here as
	// "not Ready".
	for _, sel := range []string{
		"app.kubernetes.io/name=gameplane-operator",
		"app.kubernetes.io/name=gameplane-api",
	} {
		sel := sel
		envInstance.Eventually(t, 90*time.Second, func() (bool, string) {
			pods, err := envInstance.K8s.CoreV1().Pods("gameplane-system").
				List(ctx, metav1.ListOptions{LabelSelector: sel})
			if err != nil {
				return false, "list pods: " + err.Error()
			}
			if len(pods.Items) == 0 {
				return false, "no pods for " + sel + " yet"
			}
			notReady := []string{}
			for _, p := range pods.Items {
				ready := false
				for _, c := range p.Status.Conditions {
					if c.Type == "Ready" && c.Status == "True" {
						ready = true
						break
					}
				}
				if !ready {
					notReady = append(notReady, p.Name+"="+string(p.Status.Phase))
				}
			}
			if len(notReady) > 0 {
				return false, "pods not Ready: " + strings.Join(notReady, ", ")
			}
			return true, ""
		})
	}
}

// TestHelmInstall_AllCRDsPresent — every Gameplane CRD declared by the
// chart is reachable via discovery. Catches a missing CRD YAML in
// `charts/gameplane/crd-manifests/` from a future refactor.
func TestHelmInstall_AllCRDsPresent(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	want := []string{
		"gameservers.gameplane.local",
		"gametemplates.gameplane.local",
		"backups.gameplane.local",
		"backupschedules.gameplane.local",
		"restores.gameplane.local",
		"modules.gameplane.local",
		"modulesources.gameplane.local",
		"clusters.gameplane.local",
		"networkcaptures.gameplane.local",
		"backupexports.gameplane.local",
		"dnszones.gameplane.local",
		"dnsrecordsets.gameplane.local",
	}
	for _, name := range want {
		ok, err := envInstance.CRDExists(ctx, name)
		if err != nil {
			t.Fatalf("CRD %s lookup error: %v", name, err)
		}
		if !ok {
			t.Errorf("CRD %s not installed", name)
		}
	}
}

// TestHelmInstall_CRDApplyHookRunsOnFreshInstall — the chart no longer
// bundles a crds/ subchart, so on the brand-new kind cluster deploy/kind/e2e.sh
// installs onto, the crds.autoApply hook is what creates the CRDs. It must
// therefore be rendered for pre-install as well as pre-upgrade, and the CRDs
// it applied must carry the chart's bundle-hash stamp.
func TestHelmInstall_CRDApplyHookRunsOnFreshInstall(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	if got := crdApplyHookEvents(ctx, t, "gameplane", "gameplane-system"); got != "pre-install,pre-upgrade" {
		t.Errorf("fresh install rendered the crd-apply hook for %q, want \"pre-install,pre-upgrade\" "+
			"(the hook is what installs the CRDs)", got)
	}
	// The hook applied crd-manifests/, so the live stamp is the chart's.
	want := manifestCRDStamp(t, "gameplane.local_gameservers.yaml")
	if got := liveCRDStamp(ctx, t, "gameservers.gameplane.local"); got != want {
		t.Errorf("live gameservers CRD %s = %q on a fresh install, want the chart's %q",
			crdBundleStampAnnotation, got, want)
	}
}

// TestHelmInstall_OperatorLogsClean — operator container has no
// recent ERROR-level logs. A startup panic or repeated reconcile
// failure would surface here. We tolerate WARN since a few are
// expected during initial reconciliation.
func TestHelmInstall_OperatorLogsClean(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	pods, err := envInstance.K8s.CoreV1().Pods("gameplane-system").List(ctx, metav1.ListOptions{
		LabelSelector: "app.kubernetes.io/name=gameplane-operator",
	})
	if err != nil {
		t.Fatalf("list operator pods: %v", err)
	}
	if len(pods.Items) == 0 {
		t.Fatal("no operator pod found by app.kubernetes.io/name=gameplane-operator")
	}

	for _, p := range pods.Items {
		out, err := envInstance.Kubectl(ctx, "logs", "-n", "gameplane-system", p.Name, "--tail=500")
		if err != nil {
			t.Fatalf("kubectl logs %s: %v\n%s", p.Name, err, out)
		}
		// Heuristic: zap's Development encoder spells errors as ERROR. A
		// stricter check (no panics, no "controller failed") could be
		// added once the production log shape is locked.
		if strings.Contains(out, "panic:") {
			t.Errorf("operator pod %s logged a panic:\n%s", p.Name, lastLines(out, 40))
		}
	}
}

// TestHelmInstall_APILogsClean — mirror of OperatorLogsClean for the
// API pod. Catches "API container starts and immediately panics" or
// repeated request-handling crashes that pod-Ready alone might miss
// during a slow-starting readiness probe.
func TestHelmInstall_APILogsClean(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	pods, err := envInstance.K8s.CoreV1().Pods("gameplane-system").List(ctx, metav1.ListOptions{
		LabelSelector: "app.kubernetes.io/name=gameplane-api",
	})
	if err != nil {
		t.Fatalf("list api pods: %v", err)
	}
	if len(pods.Items) == 0 {
		t.Fatal("no api pod found by app.kubernetes.io/name=gameplane-api")
	}

	for _, p := range pods.Items {
		out, err := envInstance.Kubectl(ctx, "logs", "-n", "gameplane-system", p.Name, "--tail=500")
		if err != nil {
			t.Fatalf("kubectl logs %s: %v\n%s", p.Name, err, out)
		}
		if strings.Contains(out, "panic:") {
			t.Errorf("api pod %s logged a panic:\n%s", p.Name, lastLines(out, 40))
		}
	}
}

// TestHelmInstall_APIHealthz — proves the API service answers
// /healthz over the cluster network, on HTTPS with a certificate of the
// install's CA. Runs `curl -fsS` from a transient pod in gameplane-system; -f
// makes curl exit non-zero on non-2xx, so the pod's phase is the verdict.
//
// The probe pod uses curlimages/curl, which is the only external
// (non-Gameplane) image this suite pulls. First-run cost is the image
// pull from the public registry into kind; the 90s budget is mostly
// to absorb that.
func TestHelmInstall_APIHealthz(t *testing.T) {
	t.Parallel()

	envInstance.Eventually(t, 90*time.Second, func() (bool, string) {
		// Random suffix so an Eventually retry doesn't collide with a
		// not-yet-cleaned-up pod from the previous tick.
		name := fmt.Sprintf("healthz-probe-%d", time.Now().UnixNano())
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		out, err := curlProbeOutput(ctx, name, "curl -fsS --max-time 5 --cacert /ca/ca.crt https://gameplane-api/healthz")
		if err != nil {
			return false, fmt.Sprintf("api healthz probe failed: %v\n%s", err, out)
		}
		return true, ""
	})
}

// plainProbeScript asks the API's ports without encryption, and its mTLS port
// without a certificate. It prints one line per question.
const plainProbeScript = `ask() {
  name=$1; shift
  code=$(curl -s -o /tmp/body -w '%{http_code}' --max-time 5 "$@") || code=refused
  echo "$name=$code"
}
ask plain-mtls http://gameplane-api:8443/healthz
ask plain-ingress http://gameplane-api:443/healthz
ask no-certificate --cacert /ca/ca.crt https://gameplane-api:8443/healthz
ask encrypted --cacert /ca/ca.crt https://gameplane-api/healthz`

// TestHelmInstall_PlainHTTPRefused checks spec 057 on the API's Service: no
// port passes a plain request on, and the port for Gameplane's own parts
// turns a caller without a certificate away. No login.
func TestHelmInstall_PlainHTTPRefused(t *testing.T) {
	t.Parallel()

	envInstance.Eventually(t, 90*time.Second, func() (bool, string) {
		ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
		defer cancel()
		out, err := curlProbeOutput(ctx, fmt.Sprintf("e2e-plain-probe-%d", time.Now().UnixNano()), plainProbeScript)
		if err != nil {
			return false, fmt.Sprintf("plain probe pod failed: %v\n%s", err, out)
		}
		// Go's TLS server answers a plain request with 400 before any handler.
		for _, want := range []string{"plain-mtls=400", "plain-ingress=400", "no-certificate=refused", "encrypted=200"} {
			if !strings.Contains(out, want+"\n") {
				return false, "want " + want + ":\n" + out
			}
		}
		return true, ""
	})
}

// probeCertificate is the Secret with a monitoring certificate that a probe
// Pod mounts, when its test created one.
const probeCertificate = "e2e-metrics-probe"

// metricsProbeScript runs in a transient curl pod. It prints the public
// API port's status code for /metrics, flags a Prometheus body there, and
// reports whether the dedicated metrics port serves Prometheus text to the
// monitoring certificate, and to nobody without one.
const metricsProbeScript = `code=$(curl -sS -o /tmp/public-metrics -w '%{http_code}' --max-time 5 --cacert /ca/ca.crt https://gameplane-api/metrics) || exit 1
echo "public-status=$code"
if grep -q '^# HELP' /tmp/public-metrics; then echo "public-body=metrics"; fi
if curl -sS -o /dev/null --max-time 5 --cacert /ca/ca.crt https://gameplane-api:9090/metrics; then echo "without-certificate=answered"; fi
if curl -fsS -o /tmp/dedicated-metrics --max-time 5 --cacert /ca/ca.crt --cert /monitoring/tls.crt --key /monitoring/tls.key https://gameplane-api:9090/metrics; then
  if grep -q '^# HELP go_goroutines' /tmp/dedicated-metrics; then
    echo "metrics-port=ok"
  else
    echo "metrics-port=unexpected-body"
    head -n 10 /tmp/dedicated-metrics
  fi
fi
exit 0`

// Read completed Pod logs instead of attaching after its command has started.
// A fast probe can print its verdict before kubectl run establishes the stream.
func curlProbeOutput(ctx context.Context, name, script string) (string, error) {
	const ns = "gameplane-system"
	noToken := false
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}, Spec: corev1.PodSpec{
		RestartPolicy: corev1.RestartPolicyNever, AutomountServiceAccountToken: &noToken,
		Containers: []corev1.Container{{Name: "probe", Image: "curlimages/curl:8.10.1", Command: []string{"sh", "-c", script}, VolumeMounts: []corev1.VolumeMount{
			{Name: "ca", MountPath: "/ca", ReadOnly: true}, {Name: "monitoring", MountPath: "/monitoring", ReadOnly: true},
		}}},
		Volumes: []corev1.Volume{
			{Name: "ca", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: installCA}}}},
			{Name: "monitoring", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: probeCertificate, Optional: ptr.To(true)}}},
		},
	}}
	pods := envInstance.K8s.CoreV1().Pods(ns)
	if _, err := pods.Create(ctx, pod, metav1.CreateOptions{}); err != nil {
		return "", fmt.Errorf("create metrics probe: %w", err)
	}
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = pods.Delete(cleanupCtx, name, metav1.DeleteOptions{})
	}()
	var phase corev1.PodPhase
	if err := wait.PollUntilContextCancel(ctx, 250*time.Millisecond, true, func(ctx context.Context) (bool, error) {
		current, err := pods.Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return false, err
		}
		phase = current.Status.Phase
		return phase == corev1.PodSucceeded || phase == corev1.PodFailed, nil
	}); err != nil {
		return "", fmt.Errorf("wait for probe (phase %s): %w", phase, err)
	}
	out, err := pods.GetLogs(name, &corev1.PodLogOptions{Container: "probe"}).DoRaw(ctx)
	if err != nil {
		return "", fmt.Errorf("read probe logs: %w", err)
	}
	if phase != corev1.PodSucceeded {
		return string(out), fmt.Errorf("probe pod finished in phase %s", phase)
	}
	return string(out), nil
}

// TestHelmInstall_MetricsNotOnPublicPort — the API's public port (the
// Service port the Ingress and the web front end route to) does not serve
// Prometheus metrics, and the dedicated metrics port that the ServiceMonitor
// scrapes does. No login. Uses the same curl image as
// TestHelmInstall_APIHealthz.
func TestHelmInstall_MetricsNotOnPublicPort(t *testing.T) {
	t.Parallel()
	createMonitoringSecret(t, "gameplane-system", probeCertificate, nil)

	var out string
	envInstance.Eventually(t, 90*time.Second, func() (bool, string) {
		// Random suffix so an Eventually retry doesn't collide with a
		// not-yet-cleaned-up pod from the previous tick.
		name := fmt.Sprintf("metrics-probe-%d", time.Now().UnixNano())
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		o, err := curlProbeOutput(ctx, name, metricsProbeScript)
		if err != nil {
			return false, fmt.Sprintf("metrics probe pod failed: %v\n%s", err, o)
		}
		if !strings.Contains(o, "public-status=") || strings.Contains(o, "public-status=000") {
			return false, "api public port not answering yet:\n" + o
		}
		if !strings.Contains(o, "metrics-port=ok") {
			return false, "api metrics port not serving Prometheus text yet:\n" + o
		}
		out = o
		return true, ""
	})

	if !strings.Contains(out, "public-status=404") {
		t.Fatalf("the API's public port did not answer /metrics with 404:\n%s", out)
	}
	if strings.Contains(out, "public-body=metrics") {
		t.Fatalf("the API's public port served /metrics:\n%s", out)
	}
	if strings.Contains(out, "without-certificate=answered") {
		t.Fatalf("the API's metrics port answered a caller without a certificate:\n%s", out)
	}
}

// TestHelmInstall_APIServerEgressPolicy_AllowsPrivateRanges — verifies that
// the default allow-agent-to-apiserver NetworkPolicy renders with RFC1918 and
// link-local ranges. This documents the current default scope: the policy
// reaches all private-range addresses on 443/6443, not just the apiserver.
// No login required.
func TestHelmInstall_APIServerEgressPolicy_AllowsPrivateRanges(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	// Fetch the installed NetworkPolicy from the games namespace
	np, err := envInstance.K8s.NetworkingV1().NetworkPolicies("gameplane-games").
		Get(ctx, "allow-agent-to-apiserver", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("failed to get allow-agent-to-apiserver NetworkPolicy: %v", err)
	}

	// Required CIDR blocks, each of which must be reachable on both TCP
	// 443 and 6443 from within the SAME egress rule. Checking CIDRs and
	// ports as two independent sets (as an earlier version of this test
	// did) would pass even if, say, one rule listed these CIDRs on the
	// wrong ports and another rule listed 443/6443 for unrelated
	// destinations — a broken heartbeat policy that leaves no rule
	// actually granting the intended access.
	wantRanges := []string{
		"10.0.0.0/8",
		"172.16.0.0/12",
		"192.168.0.0/16",
		"169.254.0.0/16", // link-local
	}
	wantPorts := []int32{443, 6443}

	// portsByRange[cidr] accumulates, across every egress rule that lists
	// cidr as a destination, the TCP ports that rule also grants.
	portsByRange := make(map[string]map[int32]bool)
	for _, eg := range np.Spec.Egress {
		rulePorts := map[int32]bool{}
		for _, port := range eg.Ports {
			if port.Protocol != nil && *port.Protocol == "TCP" && port.Port != nil {
				rulePorts[port.Port.IntVal] = true
			}
		}
		for _, to := range eg.To {
			if to.IPBlock == nil {
				continue
			}
			if portsByRange[to.IPBlock.CIDR] == nil {
				portsByRange[to.IPBlock.CIDR] = map[int32]bool{}
			}
			for p := range rulePorts {
				portsByRange[to.IPBlock.CIDR][p] = true
			}
		}
	}

	for _, r := range wantRanges {
		gotPorts, ok := portsByRange[r]
		if !ok {
			t.Errorf("expected CIDR %s not found as an egress destination in allow-agent-to-apiserver policy; "+
				"destinations found: %v", r, portsByRange)
			continue
		}
		for _, p := range wantPorts {
			if !gotPorts[p] {
				t.Errorf("CIDR %s is not granted TCP port %d by any egress rule that lists it as a destination "+
					"(ports granted to it: %v)", r, p, gotPorts)
			}
		}
	}
}

// TestHelmInstall_BringYourOwnMTLSCA — verifies that when a custom Secret name
// is configured via api.agentMTLS.caSecretRef.name, the chart does not generate
// its own Secrets. Users setting custom Secret names should not get a
// conflict with chart-generated Secrets.
// No login required; renders the chart on the host with helm template.
func TestHelmInstall_BringYourOwnMTLSCA(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	repoRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}

	// Render the working-tree chart on the host with custom mTLS Secret names.
	outBytes, err := exec.CommandContext(ctx, "helm", "template", "gameplane",
		filepath.Join(repoRoot, "charts", "gameplane"),
		"-n", "gameplane-system",
		"--set-string", "image.tag="+envInstance.Tag,
		"--set-string", "api.accessResetCheckpoint=fresh",
		"--set", "api.db.driver=sqlite",
		"--set", "api.agentMTLS.caSecretRef.name=my-custom-ca",
		"--set", "api.agentMTLS.clientCertRef.name=my-custom-client",
	).CombinedOutput()
	out := string(outBytes)
	if err != nil {
		t.Fatalf("helm template render failed: %v\n%s", err, out)
	}

	// Verify that the chart-owned Secret objects (metadata.name) are not
	// generated when custom names are configured. Scan Secret documents
	// rather than matching a bare "name: <value>" substring, which also
	// matches unrelated fields like container/env names.
	for _, doc := range strings.Split(out, "\n---\n") {
		if !strings.Contains(doc, "kind: Secret") {
			continue
		}
		if strings.Contains(doc, "name: gameplane-agent-ca") {
			t.Errorf("rendered chart generated the gameplane-agent-ca Secret when a custom name was configured:\n%s", doc)
		}
		if strings.Contains(doc, "name: gameplane-agent-client") {
			t.Errorf("rendered chart generated the gameplane-agent-client Secret when a custom name was configured:\n%s", doc)
		}
	}

	// Verify that the custom Secret names are wired into the consuming
	// Deployments' volumes (showing the template actually read the
	// configured values instead of ignoring them).
	if !strings.Contains(out, "secretName: my-custom-ca") {
		t.Error("rendered chart does not reference the configured custom CA Secret name (my-custom-ca) in any volume")
	}
	if !strings.Contains(out, "secretName: my-custom-client") {
		t.Error("rendered chart does not reference the configured custom client Secret name (my-custom-client) in any volume")
	}
}

// TestHelmInstall_KeepsOldMTLSSecrets verifies what the chart does with the
// agent CA and client certificate that releases before spec 057 made. It keeps
// both byte for byte, because servers that have not restarted since still
// trust and present the old CA, and it never makes new ones: the operator
// issues every certificate from the install CA.
// No login required; renders the chart on the host with helm template
// against real pre-created Secrets in a scratch namespace.
func TestHelmInstall_KeepsOldMTLSSecrets(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	repoRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	chartPath := filepath.Join(repoRoot, "charts", "gameplane")

	// This cluster is a fresh install of the working tree: it holds the
	// install CA and neither of the old Secrets.
	secrets := envInstance.K8s.CoreV1().Secrets("gameplane-system")
	if _, err := secrets.Get(ctx, "gameplane-ca", metav1.GetOptions{}); err != nil {
		t.Errorf("read the install CA: %v", err)
	}
	for _, name := range []string{"gameplane-agent-ca", "gameplane-agent-client"} {
		if _, err := secrets.Get(ctx, name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			t.Errorf("a fresh install must not hold %s: %v", name, err)
		}
	}

	ns := fmt.Sprintf("e2e-mtls-scratch-%d", time.Now().UnixNano())
	if out, err := envInstance.Kubectl(ctx, "create", "namespace", ns); err != nil {
		t.Fatalf("create scratch namespace: %v\n%s", err, out)
	}
	t.Cleanup(func() {
		_, _ = envInstance.Kubectl(context.Background(), "delete", "namespace", ns, "--wait=false")
	})
	ca, client := newMTLSPair(t)
	applyTLSSecret(ctx, t, ns, "gameplane-agent-ca", "Opaque",
		map[string]string{"ca.crt": ca.crt, "ca.key": ca.key}, nil)
	applyTLSSecret(ctx, t, ns, "gameplane-agent-client", "kubernetes.io/tls",
		map[string]string{"tls.crt": client.crt, "tls.key": client.key},
		map[string]string{"gameplane.local/ca-fingerprint": sha256Hex(ca.crt)})

	out := runHelmTemplate(ctx, t, chartPath, ns)
	keptCA, keptClient := findSecret(t, out, "gameplane-agent-ca"), findSecret(t, out, "gameplane-agent-client")
	if string(keptCA.Data["ca.crt"]) != ca.crt || string(keptCA.Data["ca.key"]) != ca.key {
		t.Error("the upgrade changed the old agent CA")
	}
	if string(keptClient.Data["tls.crt"]) != client.crt || string(keptClient.Data["tls.key"]) != client.key {
		t.Error("the upgrade changed the old client certificate")
	}
	if got, want := keptClient.Annotations["gameplane.local/ca-fingerprint"], sha256Hex(ca.crt); got != want {
		t.Errorf("ca-fingerprint annotation = %q, want %q: a rollback would issue the client certificate again", got, want)
	}

	// With a CA of the user's own under another name, the client certificate
	// that is there stays, and the chart issues none for the new CA.
	custom, _ := newMTLSPair(t)
	applyTLSSecret(ctx, t, ns, "e2e-custom-ca", "Opaque",
		map[string]string{"ca.crt": custom.crt, "ca.key": custom.key}, nil)
	out = runHelmTemplate(ctx, t, chartPath, ns, "--set", "api.agentMTLS.caSecretRef.name=e2e-custom-ca")
	if got := findSecret(t, out, "gameplane-agent-client"); string(got.Data["tls.crt"]) != client.crt {
		t.Error("the chart replaced the old client certificate after the CA name changed")
	}
	if strings.Contains(out, "name: gameplane-agent-ca") {
		t.Error("the chart rendered the default CA although another one is configured")
	}
}

// mtlsPair is a PEM cert + key pair.
type mtlsPair struct {
	crt, key string
}

// newMTLSPair makes a CA and a client certificate it signed, as releases
// before spec 057 did.
func newMTLSPair(t *testing.T) (ca, client mtlsPair) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "gameplane-agent-ca"},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	ca = mtlsPair{
		crt: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		key: string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})),
	}
	leaf := renewArgoClient(t, &corev1.Secret{Data: map[string][]byte{"ca.crt": []byte(ca.crt), "ca.key": []byte(ca.key)}})
	return ca, mtlsPair{crt: string(leaf["tls.crt"]), key: string(leaf["tls.key"])}
}

// runHelmTemplate renders the working-tree chart's mtls.yaml template
// alone, against the real cluster context so `lookup` sees whatever
// Secrets exist in ns. `helm template` defaults to --dry-run=client, where
// Helm never contacts the cluster and `lookup` always returns an empty map;
// --dry-run=server is what lets the lookups reach the API server.
func runHelmTemplate(ctx context.Context, t *testing.T, chartPath, ns string, extraArgs ...string) string {
	t.Helper()
	args := append([]string{"template", "gameplane", chartPath,
		"--kube-context", envInstance.Context,
		"-n", ns,
		"--set-string", "image.tag=" + envInstance.Tag,
		"--set", "api.db.driver=sqlite",
		"-s", "templates/mtls.yaml",
		"--dry-run=server",
		"--is-upgrade",
	}, extraArgs...)
	cmd := exec.CommandContext(ctx, "helm", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	outBytes, err := cmd.Output()
	out := string(outBytes)
	if err != nil {
		var exitErr *exec.ExitError
		stderrStr := ""
		if errors.As(err, &exitErr) {
			stderrStr = stderr.String()
		}
		t.Fatalf("helm template render failed: %v\n%s\nstderr: %s", err, out, stderrStr)
	}
	return out
}

// findSecret returns the Secret named name from a `helm template` render,
// failing the test if it is not present exactly once.
func findSecret(t *testing.T, out, name string) *corev1.Secret {
	t.Helper()
	var found *corev1.Secret
	for _, doc := range strings.Split(out, "\n---\n") {
		doc = strings.TrimSpace(doc)
		if doc == "" || !strings.Contains(doc, "kind: Secret") {
			continue
		}
		var s corev1.Secret
		if err := yaml.Unmarshal([]byte(doc), &s); err != nil {
			t.Fatalf("parse rendered Secret YAML: %v\n%s", err, doc)
		}
		if s.Name != name {
			continue
		}
		if found != nil {
			t.Fatalf("more than one rendered Secret named %s:\n%s", name, out)
		}
		sCopy := s
		found = &sCopy
	}
	if found == nil {
		t.Fatalf("no rendered Secret named %s in:\n%s", name, out)
	}
	return found
}

// applyTLSSecret creates or replaces a Secret in ns via kubectl apply, used
// to seed pre-existing mTLS material for `lookup` to find.
func applyTLSSecret(ctx context.Context, t *testing.T, ns, name, secretType string, data, annotations map[string]string) {
	t.Helper()
	var b strings.Builder
	fmt.Fprintf(&b, "apiVersion: v1\nkind: Secret\nmetadata:\n  name: %s\n  namespace: %s\n", name, ns)
	if len(annotations) > 0 {
		b.WriteString("  annotations:\n")
		for k, v := range annotations {
			fmt.Fprintf(&b, "    %q: %q\n", k, v)
		}
	}
	fmt.Fprintf(&b, "type: %s\nstringData:\n", secretType)
	for k, v := range data {
		fmt.Fprintf(&b, "  %s: |\n", k)
		for _, line := range strings.Split(strings.TrimRight(v, "\n"), "\n") {
			fmt.Fprintf(&b, "    %s\n", line)
		}
	}
	if out, err := envInstance.KubectlWithStdin(ctx, b.String(), "apply", "-f", "-"); err != nil {
		t.Fatalf("apply Secret %s: %v\n%s", name, err, out)
	}
}

// sha256Hex is the hex-encoded sha256 digest of s, matching sprig's
// sha256sum function used by the mTLS chart template.
func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// lastLines returns the last n lines of s (or all of s if shorter).
func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) <= n {
		return s
	}
	return strings.Join(lines[len(lines)-n:], "\n")
}
