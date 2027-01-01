package controller

import (
	"context"
	"crypto/x509"
	"encoding/pem"

	"github.com/prometheus/client_golang/prometheus"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	"github.com/GameplanePanel/gameplane/pki"
)

var serverCertificateNotAfterDesc = prometheus.NewDesc(
	"gameplane_pki_server_certificate_not_after_seconds",
	"End of validity of a certificate that belongs to one game server, as a Unix time.",
	[]string{"server_namespace", "server", "role"}, nil,
)

type serverCertificateCollector struct{ reader client.Reader }

// NewServerCertificateCollector reports the ends of the certificates the
// operator keeps for each game server: agent, capture sidecar and relay. They
// are read from their Secrets, so an end stays visible when renewal fails.
func NewServerCertificateCollector(reader client.Reader) prometheus.Collector {
	return &serverCertificateCollector{reader: reader}
}

// Describe implements prometheus.Collector.
func (c *serverCertificateCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- serverCertificateNotAfterDesc
}

// Collect implements prometheus.Collector.
func (c *serverCertificateCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, logger := context.Background(), ctrllog.Log.WithName("metrics").V(1)
	var list gameplanev1alpha1.GameServerList
	if err := c.reader.List(ctx, &list); err != nil {
		logger.Info("server certificate metric: list failed", "error", err)
		return
	}
	for i := range list.Items {
		gs := &list.Items[i]
		for _, certificate := range []struct {
			role   pki.Role
			secret string
		}{
			{pki.RoleAgent, agentTLSSecretName(gs)},
			{pki.RoleCapture, captureTLSSecretName(gs)},
			{pki.RoleTunnel, tunnelTLSSecretName(gs)},
		} {
			var sec corev1.Secret
			if err := c.reader.Get(ctx, client.ObjectKey{Namespace: gs.Namespace, Name: certificate.secret}, &sec); err != nil {
				if client.IgnoreNotFound(err) != nil {
					logger.Info("server certificate metric: read failed", "secret", certificate.secret, "namespace", gs.Namespace, "error", err)
				}
				continue
			}
			// Somebody else's Secret of that name is not the server's.
			if !metav1.IsControlledBy(&sec, gs) {
				continue
			}
			block, _ := pem.Decode(sec.Data[corev1.TLSCertKey])
			if block == nil {
				continue
			}
			cert, err := x509.ParseCertificate(block.Bytes)
			if err != nil {
				continue
			}
			ch <- prometheus.MustNewConstMetric(serverCertificateNotAfterDesc, prometheus.GaugeValue,
				unixSeconds(cert.NotAfter), gs.Namespace, gs.Name, string(certificate.role))
		}
	}
}
