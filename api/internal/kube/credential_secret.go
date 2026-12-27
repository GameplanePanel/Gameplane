package kube

import (
	"maps"
	"os"

	corev1 "k8s.io/api/core/v1"

	"github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// CredentialNameAllowed also protects an installation-specific SFTP host
// key before either credential exists.
func CredentialNameAllowed(name string) bool {
	return name != "" && !serveraccess.CredentialReserved(name, "", nil, os.Getenv("GAMEPLANE_SFTP_HOST_KEY_SECRET"))
}

// DedicatedCredential verifies the credential returned by either management
// backend. A controller can supply an external Secret, but adding a second
// label to an infrastructure or workload credential cannot repurpose it.
func DedicatedCredential(s *corev1.Secret, ns, name, feature string) bool {
	if s == nil || ns == "" || s.Namespace != ns || s.Name != name || name == "" ||
		s.UID == "" || s.ResourceVersion == "" || s.DeletionTimestamp != nil ||
		s.Labels[feature] != "true" || serveraccess.HasRCONGrant(s.Annotations) {
		return false
	}
	for _, owner := range s.OwnerReferences {
		if owner.Kind == "GameServer" {
			return false
		}
	}
	labels := maps.Clone(s.Labels)
	delete(labels, feature)
	delete(labels, "gameplane.local/managed-by")
	return !serveraccess.CredentialReserved(name, string(s.Type), labels, os.Getenv("GAMEPLANE_SFTP_HOST_KEY_SECRET"))
}
