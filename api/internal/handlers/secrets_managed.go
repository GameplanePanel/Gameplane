// API-managed credential Secrets. Admin Settings lets an admin type a
// sink's (and later a provider's) secret material directly into the
// dashboard; the API persists it as a labelled Secret in the
// credentials namespace so the consuming subsystem (notify, auth) can
// keep its existing "read only labelled Secrets" contract.
//
// Two labels bound what this surface may touch:
//   - the feature label (e.g. gameplane.local/notification-sink=true)
//     gates reads and updates, exactly like destinations.go;
//   - ManagedByLabel gates deletes, so Secrets an admin created with
//     kubectl (or a GitOps pipeline) are never deleted through HTTP even
//     though they carry the feature label.

package handlers

import (
	"context"
	"errors"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

// ManagedByLabel marks Secrets the API created on an admin's behalf.
const ManagedByLabel = "gameplane.local/managed-by"

const managedByValue = "gameplane-api"

var errNotManagedSecret = errors.New("a secret with that name exists but is not managed by Gameplane")

func secretField(secret *corev1.Secret, key string) (string, bool) {
	if v, ok := secret.StringData[key]; ok {
		return v, true
	}
	v, ok := secret.Data[key]
	return string(v), ok
}

type secretWrite struct {
	createOnly bool
	prepare    func(*corev1.Secret) error
}

// upsertSecret creates or updates ns/name with featureLabel=true
// + managed-by and the supplied keys. Callers must pass the complete key
// set for their schema (empty string for unset optionals) — supplied keys
// are merged into the current Secret, so omitted keys retain their value.
// Updating a Secret that lacks featureLabel is refused, so this path
// can't overwrite arbitrary control-plane Secrets.
// The preparation hook runs against the version Update will conditionally write.
func upsertSecret(ctx context.Context, k *kube.Client, ns, name, featureLabel string, data map[string]string, opts secretWrite) (*corev1.Secret, error) {
	labels := map[string]string{featureLabel: "true", ManagedByLabel: managedByValue}
	desired := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: ns,
			Labels:    labels,
		},
		Type:       corev1.SecretTypeOpaque,
		StringData: data,
	}
	vault := k.Secrets(ns)
	if vault == nil || ns == "" {
		return nil, errNotManagedSecret
	}
	created, err := vault.Create(ctx, desired, metav1.CreateOptions{})
	if !apierrors.IsAlreadyExists(err) {
		return created, err
	}
	if opts.createOnly {
		return nil, errCredentialPrecondition
	}
	existing, err := vault.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	if existing == nil || existing.Name != name || existing.Namespace != ns || existing.Labels[featureLabel] != "true" || existing.DeletionTimestamp != nil {
		return nil, errNotManagedSecret
	}
	if opts.prepare != nil {
		if err := opts.prepare(existing); err != nil {
			return nil, err
		}
	}
	// Keep unrelated keys/labels and bind the update to the version just read.
	if existing.Labels == nil {
		existing.Labels = map[string]string{}
	}
	for key, value := range labels {
		existing.Labels[key] = value
	}
	if existing.StringData == nil {
		existing.StringData = map[string]string{}
	}
	for key, value := range data {
		existing.StringData[key] = value
	}
	return vault.Update(ctx, existing, metav1.UpdateOptions{})
}

// deleteManagedSecret deletes ns/name only when it carries BOTH the
// feature label and managed-by=gameplane-api. Anything else reads as
// not-found so the endpoint doesn't leak which Secrets exist.
func deleteManagedSecret(ctx context.Context, k *kube.Client, ns, name, featureLabel string) error {
	return deleteManagedSecretIf(ctx, k, ns, name, featureLabel, nil)
}

// Check mutable references again after the Secret lookup. UID and resource
// version preconditions protect the Secret itself through the deletion.
func deleteManagedSecretIf(ctx context.Context, k *kube.Client, ns, name, featureLabel string, check func(*corev1.Secret) error) error {
	vault := k.Secrets(ns)
	if vault == nil || ns == "" {
		return errNotManagedSecret
	}
	existing, err := vault.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return err
	}
	if existing == nil || existing.Name != name || existing.Namespace != ns || existing.DeletionTimestamp != nil ||
		existing.Labels[featureLabel] != "true" || existing.Labels[ManagedByLabel] != managedByValue {
		return apierrors.NewNotFound(corev1.Resource("secrets"), name)
	}
	if check != nil {
		if err := check(existing); err != nil {
			return err
		}
	}
	return vault.Delete(ctx, name, metav1.DeleteOptions{Preconditions: objectDeletePreconditions(existing)})
}
