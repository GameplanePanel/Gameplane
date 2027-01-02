package controller

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"slices"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	"github.com/GameplanePanel/gameplane/pki"
)

const (
	// caFingerprintAnnotation names the CA that signed a Secret's certificate.
	caFingerprintAnnotation = "gameplane.local/ca-fingerprint"
	// certificateAuthorityAnnotation tells people whether a per-server Secret
	// is served by the install CA or still by the agent CA of an older
	// release. The operator goes by the certificate itself.
	certificateAuthorityAnnotation = "gameplane.local/authority"

	// callerCheckTimeout bounds the question to an agent of an older release.
	// The next heartbeat asks again.
	callerCheckTimeout = 3 * time.Second

	captureTLSVolume = "capture-tls"
	tunnelTLSVolume  = "tunnel-tls"
	tunnelTLSDir     = "/etc/gameplane/pki"

	// metricsTLSPort names a metrics port that needs the monitoring
	// certificate. Pods of older releases serve theirs in the clear under
	// other names, so no scrape reaches the wrong kind.
	metricsTLSPort = "metrics-tls"
)

// InstallCertificates issues the certificates of the parts that belong to one
// game server from the install CA (spec 057). A nil value keeps a reconciler
// on the agent CA of older releases.
type InstallCertificates struct {
	Reader client.Reader
	// Namespace and Name are where the install CA is.
	Namespace, Name string
	Lifetime        time.Duration
	RenewBefore     time.Duration
	// Publisher writes how far the game servers follow the CA. Without one
	// they are only looked at when something else wakes their reconcile.
	Publisher interface {
		Publish(ctx context.Context, name string, data map[string]string) error
	}
	// Namespaces are those of the managed game servers. Empty means all.
	Namespaces []string
}

// manages reports whether the operator looks after game servers in namespace.
// It can read no Secret of any other, so one there must not hold up the rest.
func manages(namespaces []string, namespace string) bool {
	return len(namespaces) == 0 || slices.Contains(namespaces, namespace)
}

func (c *InstallCertificates) authority(ctx context.Context) (*pki.CA, error) {
	var sec corev1.Secret
	if err := c.Reader.Get(ctx, types.NamespacedName{Namespace: c.Namespace, Name: c.Name}, &sec); err != nil {
		return nil, fmt.Errorf("get the install CA %s/%s: %w", c.Namespace, c.Name, err)
	}
	ca, err := pki.ParseCA(sec.Data["ca.crt"], sec.Data["ca.key"])
	if err != nil {
		return nil, fmt.Errorf("install CA %s/%s: %w", c.Namespace, c.Name, err)
	}
	return ca, nil
}

// worker issues the certificate of a part that lives for one task, such as an
// archive worker. name is the Service name callers dial.
func (c *InstallCertificates) worker(
	ctx context.Context, role pki.Role, namespace, name string, dnsNames []string, lifetime time.Duration,
) (pki.Material, error) {
	ca, err := c.authority(ctx)
	if err != nil {
		return pki.Material{}, err
	}
	return ca.Issue(pki.Request{
		Identity: pki.Identity{Role: role, Namespace: namespace, Server: name},
		DNSNames: dnsNames, Serves: true, Lifetime: lifetime,
	}, time.Now())
}

// callerChecker is the part of the agent client that asks whether an agent
// checks its callers, and so may get a certificate of the install CA.
type callerChecker interface {
	ChecksCallers(ctx context.Context, namespace, server, podUID string) (bool, error)
}

// holds reports whether sec is the install CA itself.
func (c *InstallCertificates) holds(sec *corev1.Secret) bool {
	return c != nil && sec.Namespace == c.Namespace && sec.Name == c.Name
}

// captureTLSSecretName returns the Secret of a server's capture sidecar.
func captureTLSSecretName(gs *gameplanev1alpha1.GameServer) string { return gs.Name + "-capture-tls" }

// tunnelTLSSecretName returns the Secret of a server's tunnel.
func tunnelTLSSecretName(gs *gameplanev1alpha1.GameServer) string { return gs.Name + "-tunnel-tls" }

// metricsDNSName is the name Prometheus expects in the certificate of a part
// that it finds by Pod address. It is the same for all servers, because a
// PodMonitor has one server name for all its Pods.
func metricsDNSName(role pki.Role) string { return string(role) + ".metrics.gameplane.internal" }

// reconcileTunnelCertificate keeps the certificate of a server's tunnel.
func (r *GameServerReconciler) reconcileTunnelCertificate(ctx context.Context, gs *gameplanev1alpha1.GameServer) error {
	if r.InstallCertificates == nil {
		return nil
	}
	ca, err := r.InstallCertificates.authority(ctx)
	if err != nil {
		return err
	}
	return r.reconcileServerCertificate(ctx, gs, ca, tunnelTLSSecretName(gs), pki.RoleTunnel, []string{metricsDNSName(pki.RoleTunnel)})
}

// reconcileServerCertificates keeps the certificates of a server's agent and
// capture sidecar current. An agent that still runs on the agent CA of an
// older release stays there until it says that it checks its callers.
func (r *GameServerReconciler) reconcileServerCertificates(ctx context.Context, gs *gameplanev1alpha1.GameServer) error {
	if r.InstallCertificates == nil {
		return r.reconcileAgentTLS(ctx, gs)
	}
	ca, err := r.InstallCertificates.authority(ctx)
	if err != nil {
		return err
	}
	dnsNames := agentDNSNames(gs)
	if err := r.reconcileServerCertificate(ctx, gs, ca, captureTLSSecretName(gs), pki.RoleCapture, dnsNames); err != nil {
		return err
	}
	legacy, err := r.staysOnAgentCA(ctx, gs)
	if err != nil {
		return err
	}
	if legacy {
		return r.reconcileAgentTLS(ctx, gs)
	}
	return r.reconcileServerCertificate(ctx, gs, ca, agentTLSSecretName(gs), pki.RoleAgent, agentCertificateNames(gs))
}

// agentCertificateNames are the DNS names in the certificate of an agent.
func agentCertificateNames(gs *gameplanev1alpha1.GameServer) []string {
	return append(slices.Clone(agentDNSNames(gs)), metricsDNSName(pki.RoleAgent))
}

// staysOnAgentCA reports whether the server's agent must keep a certificate
// of the old agent CA for now.
func (r *GameServerReconciler) staysOnAgentCA(ctx context.Context, gs *gameplanev1alpha1.GameServer) (bool, error) {
	if r.AgentCASecretName == "" || r.AgentCASecretNamespace == "" {
		return false, nil
	}
	var sec corev1.Secret
	err := r.Get(ctx, types.NamespacedName{Namespace: gs.Namespace, Name: agentTLSSecretName(gs)}, &sec)
	if apierrors.IsNotFound(err) {
		return false, nil // A new server starts on the install CA.
	}
	if err != nil {
		return false, fmt.Errorf("get agent TLS Secret %s/%s: %w", gs.Namespace, agentTLSSecretName(gs), err)
	}
	if !unidentifiedCertificate(sec.Data[corev1.TLSCertKey]) {
		return false, nil
	}
	var old corev1.Secret
	err = r.Get(ctx, types.NamespacedName{Namespace: r.AgentCASecretNamespace, Name: r.AgentCASecretName}, &old)
	if apierrors.IsNotFound(err) {
		return false, nil // Nothing could renew the old certificate.
	}
	if err != nil {
		return false, fmt.Errorf("get agent CA Secret %s/%s: %w", r.AgentCASecretNamespace, r.AgentCASecretName, err)
	}
	checks, err := r.agentChecksCallers(ctx, gs)
	if err != nil {
		log.FromContext(ctx).V(1).Info("agent keeps its old certificate for now", "reason", err.Error())
	}
	return !checks, nil
}

// unidentifiedCertificate reports whether certPEM is a certificate without an
// identity, which is what releases before the install CA issued. Anything
// unreadable is not one, and is replaced.
func unidentifiedCertificate(certPEM []byte) bool {
	block, _ := pem.Decode(certPEM)
	if block == nil {
		return false
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return false
	}
	_, err = pki.IdentityOf(cert)
	return err != nil
}

func (r *GameServerReconciler) agentChecksCallers(ctx context.Context, gs *gameplanev1alpha1.GameServer) (bool, error) {
	checker, ok := r.AgentClient.(callerChecker)
	if !ok || !r.AgentClient.Enabled() {
		return false, nil
	}
	var pod corev1.Pod
	err := r.Get(ctx, types.NamespacedName{Namespace: gs.Namespace, Name: gs.Name + "-0"}, &pod)
	if apierrors.IsNotFound(err) {
		return false, nil // A stopped server moves after its next start.
	}
	if err != nil {
		return false, fmt.Errorf("get the game Pod: %w", err)
	}
	if pod.Status.Phase != corev1.PodRunning || pod.DeletionTimestamp != nil {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, callerCheckTimeout)
	defer cancel()
	return checker.ChecksCallers(ctx, gs.Namespace, gs.Name, string(pod.UID))
}

// reconcileServerCertificate keeps one per-server Secret on the install CA.
// Certificate, key and trust change in one write, so a part that reads one
// generation of its mount never sees a mix.
func (r *GameServerReconciler) reconcileServerCertificate(
	ctx context.Context, gs *gameplanev1alpha1.GameServer, ca *pki.CA, name string, role pki.Role, dnsNames []string,
) error {
	request := pki.Request{
		Identity: pki.Identity{Role: role, Namespace: gs.Namespace, Server: gs.Name},
		DNSNames: dnsNames, Serves: true, Lifetime: r.InstallCertificates.Lifetime,
	}
	sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: gs.Namespace}}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, sec, func() error {
		// Never adopt a Secret this GameServer does not control: whoever
		// planted it would know the part's key.
		if !r.generatedSecretAllowed(gs, sec) {
			return errAgentTLSSecretNotOwned
		}
		m := pki.Material{Cert: sec.Data[corev1.TLSCertKey], Key: sec.Data[corev1.TLSPrivateKeyKey], CA: sec.Data["ca.crt"]}
		if _, current := ca.Current(m, request, r.InstallCertificates.RenewBefore, time.Now()); !current {
			var err error
			if m, err = ca.Issue(request, time.Now()); err != nil {
				return err
			}
		}
		sec.Type = corev1.SecretTypeTLS
		sec.Data = certificateData(m)
		if sec.Annotations == nil {
			sec.Annotations = map[string]string{}
		}
		sec.Annotations[caFingerprintAnnotation] = ca.Fingerprint()
		sec.Annotations[certificateAuthorityAnnotation] = "install"
		return controllerutil.SetControllerReference(gs, sec, r.Scheme)
	})
	if errors.Is(err, errAgentTLSSecretNotOwned) {
		r.recordAgentTLSSecretForeign(gs, name)
	}
	if err != nil {
		return fmt.Errorf("certificate Secret %s/%s: %w", gs.Namespace, name, err)
	}
	return nil
}

func certificateData(m pki.Material) map[string][]byte {
	return map[string][]byte{corev1.TLSCertKey: m.Cert, corev1.TLSPrivateKeyKey: m.Key, "ca.crt": m.CA}
}

// captureCertificateVolume gives a game Pod the certificate of the capture
// sidecar, which is added to the running Pod later and can only mount what
// the Pod already has.
func (r *GameServerReconciler) captureCertificateVolume(gs *gameplanev1alpha1.GameServer) []corev1.Volume {
	if r.InstallCertificates == nil {
		return nil
	}
	return []corev1.Volume{{Name: captureTLSVolume, VolumeSource: corev1.VolumeSource{
		Secret: &corev1.SecretVolumeSource{SecretName: captureTLSSecretName(gs)},
	}}}
}

// predatesInstallCA reports whether a game Pod was made by a release before
// the install CA and has the agent image it would get now, as with a pinned
// one: then nothing else replaces the Pod at the upgrade.
func predatesInstallCA(prior *corev1.PodSpec, agentImage string) bool {
	if slices.ContainsFunc(prior.Volumes, func(v corev1.Volume) bool { return v.Name == captureTLSVolume }) {
		return false
	}
	return slices.ContainsFunc(prior.Containers, func(c corev1.Container) bool {
		return c.Name == "agent" && c.Image == agentImage
	})
}

// keepAgentPorts gives the agent the ports it has in the prior Pod.
func keepAgentPorts(containers, prior []corev1.Container) {
	agent := func(c corev1.Container) bool { return c.Name == "agent" }
	now, before := slices.IndexFunc(containers, agent), slices.IndexFunc(prior, agent)
	if now >= 0 && before >= 0 {
		containers[now].Ports = prior[before].Ports
	}
}

// withCaptureCertificate mounts the sidecar's own certificate where the Pod
// has it. A Pod started by an older release shares the agent's, as before.
func withCaptureCertificate(pod *corev1.Pod, container corev1.EphemeralContainer) corev1.EphemeralContainer {
	for _, volume := range pod.Spec.Volumes {
		if volume.Name != captureTLSVolume {
			continue
		}
		for i := range container.VolumeMounts {
			if container.VolumeMounts[i].Name == "agent-tls" {
				container.VolumeMounts[i].Name = captureTLSVolume
			}
		}
	}
	return container
}
