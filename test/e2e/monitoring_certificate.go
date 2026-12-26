//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/pki"
	"github.com/GameplanePanel/gameplane/pki/issuer"
)

// monitoringSecretName is the certificate every metrics port asks for. An
// install has it only with an add-on that brings a scrape setting.
const monitoringSecretName = "gameplane-pki-monitoring"

// monitoringCertificate issues the certificate Prometheus presents, from the
// CA of the install in ns. A test has its own, so that it works in a bucket
// without the monitoring add-on too.
func (e *Env) monitoringCertificate(ctx context.Context, ns string) (pki.Material, error) {
	secret, err := e.K8s.CoreV1().Secrets(ns).Get(ctx, issuer.CASecret, metav1.GetOptions{})
	if err != nil {
		return pki.Material{}, fmt.Errorf("read the install CA: %w", err)
	}
	ca, err := pki.ParseCA(secret.Data[pki.CAFile], secret.Data[issuer.CAKeyFile])
	if err != nil {
		return pki.Material{}, fmt.Errorf("parse the install CA: %w", err)
	}
	material, err := ca.Issue(pki.Request{
		Identity: pki.Identity{Role: pki.RoleMonitoring, Namespace: ns}, Calls: true, Lifetime: 24 * time.Hour,
	}, time.Now())
	if err != nil {
		return pki.Material{}, fmt.Errorf("issue a monitoring certificate: %w", err)
	}
	return material, nil
}
