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
)

// statusReadTimeout keeps a scrape short when the API server is slow.
const statusReadTimeout = 5 * time.Second

// partCertificateCollector reports what the issuer, a Pod of its own, wrote
// into its status. The ends stay visible when that Pod is gone.
type partCertificateCollector struct {
	reader    client.Reader
	namespace string
}

// NewPartCertificateCollector reports the ends of the control-plane
// certificates and of the CA. reader is asked on every scrape.
func NewPartCertificateCollector(reader client.Reader, namespace string) prometheus.Collector {
	return &partCertificateCollector{reader: reader, namespace: namespace}
}

// Describe implements prometheus.Collector.
func (c *partCertificateCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- certificateNotAfterDesc
	ch <- caNotAfterDesc
}

// Collect implements prometheus.Collector.
func (c *partCertificateCollector) Collect(ch chan<- prometheus.Metric) {
	seen, ok, err := c.read()
	if err != nil {
		ch <- prometheus.NewInvalidMetric(caNotAfterDesc, err)
		return
	}
	if !ok {
		return
	}
	ch <- prometheus.MustNewConstMetric(caNotAfterDesc, prometheus.GaugeValue, unixSeconds(seen.CANotAfter))
	for name, certificate := range seen.Certificates {
		ch <- prometheus.MustNewConstMetric(certificateNotAfterDesc, prometheus.GaugeValue,
			unixSeconds(certificate.NotAfter), string(certificate.Role), name)
	}
}

func (c *partCertificateCollector) read() (issuer.Snapshot, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), statusReadTimeout)
	defer cancel()
	var status corev1.ConfigMap
	err := c.reader.Get(ctx, types.NamespacedName{Namespace: c.namespace, Name: issuer.Status}, &status)
	if apierrors.IsNotFound(err) {
		return issuer.Snapshot{}, false, nil
	}
	if err != nil {
		return issuer.Snapshot{}, false, fmt.Errorf("get %s: %w", issuer.Status, err)
	}
	return issuer.ParseStatus(status.Data)
}

func unixSeconds(t time.Time) float64 { return float64(t.Unix()) }
