// Package kubestore keeps the issuer's certificates in Kubernetes.
package kubestore

import (
	"context"
	"fmt"
	"maps"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/GameplanePanel/gameplane/pki/issuer"
)

// PartsLabel marks the ConfigMaps that hold a part list.
const PartsLabel = "gameplane.local/pki-parts"

// Store reads and writes the objects of one release namespace.
type Store struct {
	client    kubernetes.Interface
	namespace string
}

// New returns the store of a release namespace.
func New(client kubernetes.Interface, namespace string) *Store {
	return &Store{client: client, namespace: namespace}
}

// PartLists returns the part list of every installed chart.
func (s *Store) PartLists(ctx context.Context) (map[string][]byte, error) {
	list, err := s.client.CoreV1().ConfigMaps(s.namespace).List(ctx, metav1.ListOptions{LabelSelector: PartsLabel + "=true"})
	if err != nil {
		return nil, translate(err)
	}
	out := make(map[string][]byte, len(list.Items))
	for i := range list.Items {
		out[list.Items[i].Name] = []byte(list.Items[i].Data[issuer.PartsKey])
	}
	return out, nil
}

// GetSecret reads one Secret from the API server, never from a cache.
func (s *Store) GetSecret(ctx context.Context, namespace, name string) (*issuer.Secret, error) {
	secret, err := s.client.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, translate(err)
	}
	return &issuer.Secret{
		Namespace: namespace, Name: name, Annotations: secret.Annotations, Data: secret.Data, Version: secret.ResourceVersion,
	}, nil
}

// CreateSecret creates a Secret and never replaces one.
func (s *Store) CreateSecret(ctx context.Context, secret *issuer.Secret) error {
	_, err := s.client.CoreV1().Secrets(secret.Namespace).Create(ctx, toObject(secret), metav1.CreateOptions{})
	return translate(err)
}

// UpdateSecret replaces the content of a Secret read before.
func (s *Store) UpdateSecret(ctx context.Context, secret *issuer.Secret) error {
	current, err := s.client.CoreV1().Secrets(secret.Namespace).Get(ctx, secret.Name, metav1.GetOptions{})
	if err != nil {
		return translate(err)
	}
	// Labels and owners somebody added stay. The version of the first read
	// makes the API server refuse the update when the Secret changed since.
	current.ResourceVersion = secret.Version
	current.Annotations = secret.Annotations
	current.Data = secret.Data
	_, err = s.client.CoreV1().Secrets(secret.Namespace).Update(ctx, current, metav1.UpdateOptions{})
	return translate(err)
}

// DeleteSecret deletes the Secret that was read, not a newer one.
func (s *Store) DeleteSecret(ctx context.Context, secret *issuer.Secret) error {
	return translate(s.client.CoreV1().Secrets(secret.Namespace).Delete(ctx, secret.Name, metav1.DeleteOptions{
		Preconditions: &metav1.Preconditions{ResourceVersion: &secret.Version},
	}))
}

// Publish writes a ConfigMap in the release namespace.
func (s *Store) Publish(ctx context.Context, name string, data map[string]string) error {
	configMaps := s.client.CoreV1().ConfigMaps(s.namespace)
	current, err := configMaps.Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err = configMaps.Create(ctx, &corev1.ConfigMap{ObjectMeta: s.meta(name), Data: data}, metav1.CreateOptions{})
		return translate(err)
	}
	if err != nil {
		return translate(err)
	}
	if maps.Equal(current.Data, data) {
		return nil
	}
	current.Data = data
	_, err = configMaps.Update(ctx, current, metav1.UpdateOptions{})
	return translate(err)
}

// Published reads a ConfigMap of the release namespace.
func (s *Store) Published(ctx context.Context, name string) (map[string]string, error) {
	current, err := s.client.CoreV1().ConfigMaps(s.namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, translate(err)
	}
	return current.Data, nil
}

func (s *Store) meta(name string) metav1.ObjectMeta {
	return metav1.ObjectMeta{
		Name: name, Namespace: s.namespace,
		Labels:      map[string]string{"app.kubernetes.io/name": "gameplane"},
		Annotations: map[string]string{issuer.ManagedByKey: issuer.ManagedByValue},
	}
}

func toObject(secret *issuer.Secret) *corev1.Secret {
	object := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name: secret.Name, Namespace: secret.Namespace, Annotations: secret.Annotations,
			Labels: map[string]string{"app.kubernetes.io/name": "gameplane"},
		},
		Type: corev1.SecretTypeTLS,
		Data: secret.Data,
	}
	if _, serving := secret.Data[corev1.TLSCertKey]; !serving {
		object.Type = corev1.SecretTypeOpaque
	}
	return object
}

func translate(err error) error {
	switch {
	case err == nil:
		return nil
	case apierrors.IsNotFound(err):
		return fmt.Errorf("%w: %w", issuer.ErrNotFound, err)
	case apierrors.IsConflict(err), apierrors.IsAlreadyExists(err):
		return fmt.Errorf("%w: %w", issuer.ErrConflict, err)
	}
	return err
}
