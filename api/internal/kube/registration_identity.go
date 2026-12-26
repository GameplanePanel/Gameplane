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
		start := r.workloadClient(cluster)
		home := start.client
		if home == nil || home.Typed == nil {
			return "", errors.New("local registration unavailable")
		}
		uid, err := workloadNamespaceUID(ctx, home, metav1.NamespaceSystem)
		if err != nil {
			return "", err
		}
		if ctx.Err() != nil || r.workloadClient(cluster) != start {
			return "", errors.New("local registration changed")
		}
		return uid, nil
	}
	if cluster == "" || cluster == "*" {
		return "", errors.New("invalid registration")
	}
	home := r.Management()
	registrations := home.Clusters()
	if registrations == nil {
		return "", errors.New("registration storage unavailable")
	}
	cr, err := registrations.Get(ctx, cluster, metav1.GetOptions{})
	if err != nil {
		return "", err
	}
	if ctx.Err() != nil || r.Management() != home || cr == nil || cr.GetName() != cluster || cr.GetNamespace() != "" || cr.GetUID() == "" || cr.GetDeletionTimestamp() != nil {
		return "", errors.New("inactive registration")
	}
	return string(cr.GetUID()), nil
}
