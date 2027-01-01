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

// issueCertificate signs a certificate with the CA of the install in ns, for a
// part that a test runs itself instead of a chart.
func (e *Env) issueCertificate(ctx context.Context, ns string, request pki.Request) (pki.Material, error) {
	secret, err := e.K8s.CoreV1().Secrets(ns).Get(ctx, issuer.CASecret, metav1.GetOptions{})
	if err != nil {
		return pki.Material{}, fmt.Errorf("read the install CA: %w", err)
	}
	ca, err := pki.ParseCA(secret.Data[pki.CAFile], secret.Data[issuer.CAKeyFile])
	if err != nil {
		return pki.Material{}, fmt.Errorf("parse the install CA: %w", err)
	}
	request.Identity.Namespace, request.Lifetime = ns, 24*time.Hour
	material, err := ca.Issue(request, time.Now())
	if err != nil {
		return pki.Material{}, fmt.Errorf("issue a certificate for %s: %w", request.Identity.Role, err)
	}
	return material, nil
}
