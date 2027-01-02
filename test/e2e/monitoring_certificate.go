//go:build e2e

package e2e

import (
	"context"

	"github.com/GameplanePanel/gameplane/pki"
)

// monitoringCertName is the certificate every metrics port asks for. An
// install has it only with an add-on that brings a scrape setting.
const monitoringCertName = "gameplane-pki-monitoring"

// monitoringCertificate issues the certificate Prometheus presents, from the
// CA of the install in ns. A test has its own, so that it works in a bucket
// without the monitoring add-on too.
func (e *Env) monitoringCertificate(ctx context.Context, ns string) (pki.Material, error) {
	return e.issueCertificate(ctx, ns, pki.Request{Identity: pki.Identity{Role: pki.RoleMonitoring}, Calls: true})
}
