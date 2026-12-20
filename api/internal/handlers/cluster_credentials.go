package handlers

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
)

// clusterKubeconfigSecretName returns the Kubernetes Secret name that POST /clusters
// generates for a cluster's kubeconfig.
func clusterKubeconfigSecretName(cluster string) string {
	return "cluster-" + cluster + "-kubeconfig"
}

func identifiedCredential(secret *corev1.Secret, ns, name string) bool {
	return secret != nil && secret.Namespace == ns && secret.Name == name && secret.UID != "" &&
		secret.ResourceVersion != "" && secret.DeletionTimestamp == nil
}

func apiKubeconfigCredential(secret *corev1.Secret, ns, cluster, name string) bool {
	if !identifiedCredential(secret, ns, name) || !ownedKubeconfigSecretName(cluster, name) || secret.Labels[kube.ClusterKubeconfigLabel] != "true" {
		return false
	}
	// A legacy fixed name can predate managed-by. Never adopt an explicitly
	// different manager, or an unlabeled immutable rotation.
	manager, marked := secret.Labels[ManagedByLabel]
	return manager == managedByValue || !marked && name == clusterKubeconfigSecretName(cluster)
}

func clusterKubeconfigSecret(ctx context.Context, k *kube.Client, ns, cluster, secretName string) (*corev1.Secret, error) {
	// Permit the legacy fixed name and API-generated immutable rotations.
	if !ownedKubeconfigSecretName(cluster, secretName) {
		return nil, apierrors.NewNotFound(corev1.Resource("secrets"), secretName)
	}

	// Fetch the Secret to check its labels.
	secret, err := k.Secrets(ns).Get(ctx, secretName, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}

	if !apiKubeconfigCredential(secret, ns, cluster, secretName) {
		return nil, apierrors.NewNotFound(corev1.Resource("secrets"), secretName)
	}

	return secret, nil
}

func (h clustersHandler) managementCurrent(ctx context.Context) bool {
	rt := access.RuntimeFrom(ctx)
	return ctx.Err() == nil && accessRuntimeReady(rt) && h.reg == rt.Registry && h.k != nil && h.reg.Management() == h.k
}

func (h clustersHandler) canRegister(ctx context.Context) bool {
	return h.managementCurrent(ctx) && rbac.RegistrationMatches(ctx, "", rbac.RegistrationCollection, "cluster:register")
}

func (h clustersHandler) admitRegistration(w http.ResponseWriter, req *http.Request, name, key string) bool {
	ctx := req.Context()
	if !h.managementCurrent(ctx) || !rbac.RegistrationAdmitted(ctx, name, key) {
		http.NotFound(w, req)
		return false
	}
	return true
}

// Each compare-and-swap retries against a new object. Verify both the original
// generation and current actor before issuing any credential or object write.
func (h clustersHandler) registrationMatches(ctx context.Context, name string, obj *unstructured.Unstructured, key string) bool {
	return obj != nil && obj.GetName() == name && obj.GetNamespace() == "" && obj.GetDeletionTimestamp() == nil &&
		h.managementCurrent(ctx) && rbac.RegistrationMatches(ctx, name, string(obj.GetUID()), key)
}

// A replacement or another registration can reference a fixed-name Secret
// through either field. Unreadable or incomplete evidence preserves it.
func (h clustersHandler) credentialDetached(ctx context.Context, cluster, name string) bool {
	ok, err := h.checkRegistrationCredential(ctx, cluster, name, false)
	return err == nil && ok
}

// A create also requires the registration itself to be absent. Cleanup can
// follow a successful rotation, so it only requires the old name to be unused.
func (h clustersHandler) checkRegistrationCredential(ctx context.Context, cluster, name string, create bool) (bool, error) {
	store := h.k.Clusters()
	if store == nil || !h.managementCurrent(ctx) {
		return false, errors.New("management store unavailable")
	}
	available, err := walkRegistrations(ctx, store, func(current *unstructured.Unstructured) bool {
		return (!create || current.GetName() != cluster) && kube.RegistrationExcludesCredential(current, name)
	})
	if err != nil {
		slog.Warn("cannot verify registration credential references", "cluster", cluster)
		return false, errors.New("registration credential verification failed")
	}
	if !available {
		return false, nil
	}
	// The original name can be reused during enumeration.
	current, err := store.Get(ctx, cluster, metav1.GetOptions{})
	if !h.managementCurrent(ctx) {
		return false, errors.New("management store changed")
	}
	if apierrors.IsNotFound(err) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return !create && kube.RegistrationExcludesCredential(current, name) && current.GetName() == cluster, nil
}
