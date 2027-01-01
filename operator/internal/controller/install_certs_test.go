package controller

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	"github.com/GameplanePanel/gameplane/pki"
)

// askedAgent is an agent client that answers whether the agent checks its
// callers.
type askedAgent struct {
	AgentStopper
	checks bool
	err    error
	asked  int
}

func (a *askedAgent) Enabled() bool { return true }

func (a *askedAgent) ChecksCallers(context.Context, string, string, string) (bool, error) {
	a.asked++
	return a.checks, a.err
}

func runningGamePod(phase corev1.PodPhase) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "srv-0", UID: "pod-uid"},
		Status:     corev1.PodStatus{Phase: phase},
	}
}

// moveReconciler is an upgraded install: the agent CA of the older release,
// the install CA, and one server.
func moveReconciler(t *testing.T, agent AgentStopper, extra ...client.Object) (*GameServerReconciler, *gameplanev1alpha1.GameServer) {
	t.Helper()
	_, installCert, installKey, err := pki.NewCA("gameplane-ca", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	gs := agentOwnershipGameServer()
	oldCert, oldKey, _, _ := agentOwnershipCA(t, "gameplane-agent-ca")
	r := agentOwnershipReconciler(t, oldCert, oldKey, append(extra, gs.DeepCopy(), &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "gameplane-ca"},
		Data:       map[string][]byte{"ca.crt": installCert, "ca.key": installKey},
	})...)
	r.AgentClient = agent
	r.InstallCertificates = &InstallCertificates{
		Reader: r.Client, Namespace: "ns", Name: "gameplane-ca",
		Lifetime: pki.DefaultLifetime, RenewBefore: pki.DefaultRenewBefore,
	}
	return r, gs
}

func serverSecret(t *testing.T, r *GameServerReconciler, name string) *corev1.Secret {
	t.Helper()
	var sec corev1.Secret
	if err := r.Get(t.Context(), types.NamespacedName{Namespace: "ns", Name: name}, &sec); err != nil {
		t.Fatal(err)
	}
	return &sec
}

func assertInstallCertificate(t *testing.T, sec *corev1.Secret, role pki.Role) {
	t.Helper()
	certs, err := pki.ParseCertificates(sec.Data["tls.crt"])
	if err != nil {
		t.Fatal(err)
	}
	want := pki.Identity{Role: role, Namespace: "ns", Server: "srv"}
	if id, err := pki.IdentityOf(certs[0]); err != nil || id != want {
		t.Fatalf("%s names %v, %v; want %v", sec.Name, id, err, want)
	}
	if sec.Annotations[certificateAuthorityAnnotation] != "install" {
		t.Errorf("%s: annotations %v", sec.Name, sec.Annotations)
	}
}

func TestNewServerStartsOnTheInstallCA(t *testing.T) {
	agent := &askedAgent{}
	r, gs := moveReconciler(t, agent)
	if err := r.reconcileServerCertificates(t.Context(), gs); err != nil {
		t.Fatal(err)
	}
	assertInstallCertificate(t, serverSecret(t, r, "srv-agent-tls"), pki.RoleAgent)
	assertInstallCertificate(t, serverSecret(t, r, "srv-capture-tls"), pki.RoleCapture)
	if agent.asked != 0 {
		t.Error("a new server's agent was asked")
	}
	before := serverSecret(t, r, "srv-agent-tls").ResourceVersion
	if err := r.reconcileServerCertificates(t.Context(), gs); err != nil {
		t.Fatal(err)
	}
	if after := serverSecret(t, r, "srv-agent-tls").ResourceVersion; after != before {
		t.Error("a current certificate was written again")
	}
}

func TestOldServerMovesOnceItsAgentChecksCallers(t *testing.T) {
	for _, tc := range []struct {
		name   string
		pod    *corev1.Pod
		checks bool
		err    error
		moves  bool
	}{
		{"agent of the older release", runningGamePod(corev1.PodRunning), false, nil, false},
		{"agent that does not answer", runningGamePod(corev1.PodRunning), false, errors.New("refused"), false},
		{"stopped server", nil, true, nil, false},
		{"starting server", runningGamePod(corev1.PodPending), true, nil, false},
		{"agent of this release", runningGamePod(corev1.PodRunning), true, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var extra []client.Object
			if tc.pod != nil {
				extra = append(extra, tc.pod)
			}
			r, gs := moveReconciler(t, &askedAgent{checks: tc.checks, err: tc.err}, extra...)
			// What the older release left behind.
			if err := r.reconcileAgentTLS(t.Context(), gs); err != nil {
				t.Fatal(err)
			}
			old := serverSecret(t, r, "srv-agent-tls")
			report := (&LegacyReporter{Reader: r.Client, Status: issuerStatus(t, "another"), Namespace: "ns", CANamespace: "ns", CAName: "agent-ca"}).read
			if seen, err := report(t.Context()); err != nil || len(seen.dependents) != 1 || len(seen.authorities) != 1 {
				t.Fatalf("before the move: %+v, %v", seen, err)
			}

			if err := r.reconcileServerCertificates(t.Context(), gs); err != nil {
				t.Fatal(err)
			}
			now := serverSecret(t, r, "srv-agent-tls")
			seen, err := report(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if !tc.moves {
				if now.ResourceVersion != old.ResourceVersion {
					t.Error("the old certificate was replaced")
				}
				if len(seen.dependents) != 1 || seen.dependents[0].String() != "ns/srv/agent" {
					t.Errorf("dependents %v", seen.dependents)
				}
				return
			}
			assertInstallCertificate(t, now, pki.RoleAgent)
			if slices.Equal(now.Data["ca.crt"], old.Data["ca.crt"]) {
				t.Error("the agent still trusts the old CA")
			}
			if len(seen.dependents) != 0 || len(seen.authorities) != 1 {
				t.Errorf("after the move: %+v", seen)
			}

			// The agent is not asked again, whatever it would say now.
			r.AgentClient = &askedAgent{err: errors.New("down")}
			if err := r.reconcileServerCertificates(t.Context(), gs); err != nil {
				t.Fatal(err)
			}
			if again := serverSecret(t, r, "srv-agent-tls"); again.ResourceVersion != now.ResourceVersion {
				t.Error("a moved server was changed again")
			}

			// A rollback runs the older release's code, which knows only its CA.
			if err := r.reconcileAgentTLS(t.Context(), gs); err != nil {
				t.Fatal(err)
			}
			if back := serverSecret(t, r, "srv-agent-tls"); !slices.Equal(back.Data["ca.crt"], old.Data["ca.crt"]) {
				t.Error("a rollback does not bring the old CA back")
			}
		})
	}
}

// Without the old CA nothing could renew the old certificate.
func TestOldServerMovesWhenTheOldCAIsGone(t *testing.T) {
	r, gs := moveReconciler(t, &askedAgent{})
	if err := r.reconcileAgentTLS(t.Context(), gs); err != nil {
		t.Fatal(err)
	}
	if err := r.Delete(t.Context(), serverSecret(t, r, "agent-ca")); err != nil {
		t.Fatal(err)
	}
	if err := r.reconcileServerCertificates(t.Context(), gs); err != nil {
		t.Fatal(err)
	}
	assertInstallCertificate(t, serverSecret(t, r, "srv-agent-tls"), pki.RoleAgent)
}

func TestPlantedServerSecretIsNotAdopted(t *testing.T) {
	r, gs := moveReconciler(t, &askedAgent{}, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "srv-capture-tls"}})
	if err := r.reconcileServerCertificates(t.Context(), gs); !errors.Is(err, errAgentTLSSecretNotOwned) {
		t.Fatalf("err = %v, want errAgentTLSSecretNotOwned", err)
	}
	if sec := serverSecret(t, r, "srv-capture-tls"); len(sec.Data) != 0 {
		t.Error("a key was written to a planted Secret")
	}
}

func TestCaptureSidecarUsesItsOwnCertificateWhereThePodHasIt(t *testing.T) {
	container := corev1.EphemeralContainer{EphemeralContainerCommon: corev1.EphemeralContainerCommon{
		VolumeMounts: []corev1.VolumeMount{{Name: "agent-tls", MountPath: "/etc/gameplane/tls"}},
	}}
	old := &corev1.Pod{}
	if got := withCaptureCertificate(old, *container.DeepCopy()).VolumeMounts[0].Name; got != "agent-tls" {
		t.Errorf("Pod of an older release mounts %s", got)
	}
	r := &GameServerReconciler{InstallCertificates: &InstallCertificates{}}
	pod := &corev1.Pod{Spec: corev1.PodSpec{Volumes: r.captureCertificateVolume(agentOwnershipGameServer())}}
	if got := withCaptureCertificate(pod, *container.DeepCopy()).VolumeMounts[0].Name; got != captureTLSVolume {
		t.Errorf("mounts %s, want %s", got, captureTLSVolume)
	}
}

func TestTunnelMetricsNeedACertificateOfTheTunnel(t *testing.T) {
	r, gs := moveReconciler(t, &askedAgent{})
	// The relay is a Deployment, which the scheme of the other tests lacks.
	ca := serverSecret(t, r, "gameplane-ca")
	ca.ResourceVersion = ""
	r.Scheme = testScheme(t)
	r.Client = fake.NewClientBuilder().WithScheme(r.Scheme).WithObjects(gs.DeepCopy(), ca).Build()
	r.InstallCertificates.Reader = r.Client
	gs.Spec.Networking.Tunnel = &gameplanev1alpha1.GameServerTunnel{
		Enabled: true, Provider: "frp", Frp: &gameplanev1alpha1.FrpTunnelSpec{ServerAddr: "relay.example"},
	}
	tmpl := singlePortTemplate(true, "minecraft")
	tmpl.Spec.Ports[0].Name = "health"
	if err := r.reconcileTunnel(t.Context(), gs, tmpl, true); err != nil {
		t.Fatal(err)
	}
	sec := serverSecret(t, r, "srv-tunnel-tls")
	assertInstallCertificate(t, sec, pki.RoleTunnel)
	certs, err := pki.ParseCertificates(sec.Data["tls.crt"])
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(certs[0].DNSNames, []string{"tunnel.metrics.gameplane.internal"}) {
		t.Errorf("DNS names %v, want the one Prometheus expects", certs[0].DNSNames)
	}

	var dep appsv1.Deployment
	key := types.NamespacedName{Namespace: "ns", Name: "srv-tunnel"}
	if err := r.Get(t.Context(), key, &dep); err != nil {
		t.Fatal(err)
	}
	container := dep.Spec.Template.Spec.Containers[0]
	ports := map[string]int32{}
	for _, port := range container.Ports {
		if port.Name != "" {
			ports[port.Name] = port.ContainerPort
		}
	}
	// The template's own port named "health" has lost its name.
	if len(ports) != 2 || ports["health"] != 8091 || ports["metrics-tls"] != 9092 {
		t.Errorf("named ports %v", ports)
	}
	if !slices.Contains(container.Env, corev1.EnvVar{Name: "TUNNEL_PKI_DIR", Value: "/etc/gameplane/pki"}) {
		t.Errorf("environment %v", container.Env)
	}
	mounted := slices.ContainsFunc(dep.Spec.Template.Spec.Volumes, func(v corev1.Volume) bool {
		return v.Secret != nil && v.Secret.SecretName == "srv-tunnel-tls"
	})
	if !mounted || !slices.ContainsFunc(container.VolumeMounts, func(m corev1.VolumeMount) bool {
		return m.MountPath == "/etc/gameplane/pki" && m.ReadOnly
	}) {
		t.Errorf("the certificate is not mounted: %v, %v", dep.Spec.Template.Spec.Volumes, container.VolumeMounts)
	}

	if err := r.reconcileTunnel(t.Context(), gs, tmpl, false); err != nil {
		t.Fatal(err)
	}
	var gone corev1.Secret
	if err := r.Get(t.Context(), types.NamespacedName{Namespace: "ns", Name: "srv-tunnel-tls"}, &gone); !apierrors.IsNotFound(err) {
		t.Errorf("the certificate of a removed tunnel: %v, want not found", err)
	}
}

func TestAgentCertificateHasTheNamePrometheusExpects(t *testing.T) {
	r, gs := moveReconciler(t, &askedAgent{})
	if err := r.reconcileServerCertificates(t.Context(), gs); err != nil {
		t.Fatal(err)
	}
	certs, err := pki.ParseCertificates(serverSecret(t, r, "srv-agent-tls").Data["tls.crt"])
	if err != nil {
		t.Fatal(err)
	}
	if err := certs[0].VerifyHostname("agent.metrics.gameplane.internal"); err != nil {
		t.Error(err)
	}
}
