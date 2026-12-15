package kube

import (
	"context"
	"errors"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// RegistrationUID reads the control-plane evidence for an active registration.
// An offline remote can still rotate its connection or SFTP service credentials.
func (r *Registry) RegistrationUID(ctx context.Context, cluster string) (string, error) {
	if cluster == r.DefaultID() {
		home := r.Default()
		if home == nil || home.Typed == nil {
			return "", errors.New("local registration unavailable")
		}
		return workloadNamespaceUID(ctx, home, metav1.NamespaceSystem)
	}
	if cluster == "" || cluster == "*" {
		return "", errors.New("invalid registration")
	}
	registrations := r.Management().Clusters()
	if registrations == nil {
		return "", errors.New("registration storage unavailable")
	}
	cr, err := registrations.Get(ctx, cluster, metav1.GetOptions{})
	if err != nil {
		return "", err
	}
	if cr == nil || cr.GetName() != cluster || cr.GetNamespace() != "" || cr.GetUID() == "" || cr.GetDeletionTimestamp() != nil {
		return "", errors.New("inactive registration")
	}
	return string(cr.GetUID()), nil
}
