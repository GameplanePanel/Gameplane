package controller

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"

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
}

func unixSeconds(t time.Time) float64 { return float64(t.Unix()) }
