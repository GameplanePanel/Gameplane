package controller

import (
	"context"
	"fmt"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	"github.com/GameplanePanel/gameplane/pki"
	"github.com/GameplanePanel/gameplane/pki/issuer"
)

var (
	certificateNotAfterDesc = prometheus.NewDesc(
		"gameplane_pki_certificate_not_after_seconds",
		"End of validity of the certificate of a Gameplane part, as a Unix time.",
		[]string{"role", "secret"}, nil,
	)
	caNotAfterDesc = prometheus.NewDesc(
		"gameplane_pki_ca_not_after_seconds",
		"End of validity of the CA that signs Gameplane's certificates, as a Unix time.",
		nil, nil,
	)
	legacyDependentsDesc = prometheus.NewDesc(
		"gameplane_pki_legacy_dependents",
		"Parts that still run on a certificate of the CA from before the install CA.",
		[]string{"role"}, nil,
	)
)

// partCertificateCollector reports what the issuer saw in its last pass. A
// replica that is not the leader issues nothing and reports nothing.
type partCertificateCollector struct {
	snapshot func() issuer.Snapshot
}

// NewPartCertificateCollector reports the ends of the control-plane
// certificates and of the CA.
func NewPartCertificateCollector(loop *issuer.Issuer) prometheus.Collector {
	return &partCertificateCollector{snapshot: loop.Snapshot}
}

// Describe implements prometheus.Collector.
func (c *partCertificateCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- certificateNotAfterDesc
	ch <- caNotAfterDesc
	ch <- legacyDependentsDesc
}

// Collect implements prometheus.Collector.
func (c *partCertificateCollector) Collect(ch chan<- prometheus.Metric) {
	seen := c.snapshot()
	if seen.CAFingerprint == "" {
		return
	}
	ch <- prometheus.MustNewConstMetric(caNotAfterDesc, prometheus.GaugeValue, unixSeconds(seen.CANotAfter))
	for name, certificate := range seen.Certificates {
		ch <- prometheus.MustNewConstMetric(certificateNotAfterDesc, prometheus.GaugeValue,
			unixSeconds(certificate.NotAfter), string(certificate.Role), name)
	}
	if seen.Legacy == nil {
		return
	}
	// Only agents move one by one; every other part is replaced at once.
	counts := map[pki.Role]int{pki.RoleAgent: 0}
	for _, dependent := range seen.Legacy.Dependents {
		counts[dependent.Role]++
	}
	for role, count := range counts {
		ch <- prometheus.MustNewConstMetric(legacyDependentsDesc, prometheus.GaugeValue, float64(count), string(role))
	}
}

// LegacyCertificates reports the agent CA of an older release and the servers
// whose agent still has a certificate of it. reader must serve GameServers and
// Secrets from a cache: the issuer asks on every pass.
func LegacyCertificates(reader client.Reader, caNamespace, caName string) func(context.Context) (*issuer.Legacy, error) {
	return func(ctx context.Context) (*issuer.Legacy, error) {
		seen := &issuer.Legacy{}
		var old corev1.Secret
		err := reader.Get(ctx, types.NamespacedName{Namespace: caNamespace, Name: caName}, &old)
		if client.IgnoreNotFound(err) != nil {
			return nil, fmt.Errorf("get agent CA Secret %s/%s: %w", caNamespace, caName, err)
		}
		if err == nil {
			// An unreadable old CA is still there, so it is reported too.
			authority, err := pki.FingerprintOf(old.Data["ca.crt"])
			if err != nil {
				authority = "unreadable"
			}
			seen.Authorities = []string{authority}
		}

		var servers gameplanev1alpha1.GameServerList
		if err := reader.List(ctx, &servers); err != nil {
			return nil, fmt.Errorf("list game servers: %w", err)
		}
		for i := range servers.Items {
			gs := &servers.Items[i]
			var sec corev1.Secret
			key := types.NamespacedName{Namespace: gs.Namespace, Name: agentTLSSecretName(gs)}
			if err := reader.Get(ctx, key, &sec); apierrors.IsNotFound(err) {
				continue
			} else if err != nil {
				return nil, fmt.Errorf("get agent TLS Secret %s: %w", key, err)
			}
			if unidentifiedCertificate(sec.Data[corev1.TLSCertKey]) {
				seen.Dependents = append(seen.Dependents, issuer.Dependent{Namespace: gs.Namespace, Server: gs.Name, Role: pki.RoleAgent})
			}
		}
		return seen, nil
	}
}

func unixSeconds(t time.Time) float64 { return float64(t.Unix()) }
