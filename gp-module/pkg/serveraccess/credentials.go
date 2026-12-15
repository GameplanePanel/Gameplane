package serveraccess

import (
	"slices"
	"strings"
)

// CredentialReserved identifies infrastructure Secrets that cannot become
// ordinary workload inputs, even with matching owner metadata. Older labels
// can hold the consumer name. A basic-auth Secret can be an app's own login.
func CredentialReserved(name, secretType string, labels map[string]string, extraNames ...string) bool {
	switch name {
	case "gameplane-sftp-host-key", "gameplane-sftp-service-token", "gameplane-agent-ca", "gameplane-agent-client",
		"gameplane-tls", "gameplane-audit-syslog-bridge-token", "gameplane-dns-hub-tls":
		return true
	}
	if secretType != "kubernetes.io/basic-auth" && (strings.HasPrefix(secretType, "kubernetes.io/") || strings.HasPrefix(secretType, "bootstrap.kubernetes.io/")) {
		return true
	}
	for _, key := range []string{"cluster-kubeconfig", "notification-sink", "auth-provider", "mod-registry",
		"agent-gateway-credentials", "curseforge-key-copy", "backup-destination"} {
		if _, ok := labels["gameplane.local/"+key]; ok {
			return true
		}
	}
	return labels["gameplane.local/managed-by"] == "gameplane-api" || name != "" && slices.Contains(extraNames, name)
}

// ServerCredentialReserved identifies other dedicated controller outputs.
// The caller checks the tunnel separately because a tunnel may retain its
// own Secret but an environment entry must never acquire that reference.
func ServerCredentialReserved(serverName, name string) bool {
	for _, suffix := range []string{"-agent-tls", "-config", "-files", "-rcon", "-curseforge-key"} {
		if name == serverName+suffix {
			return true
		}
	}
	return false
}

// HasRCONGrant recognizes a Secret dedicated to console authentication.
// An empty, stale or malformed grant does not free it for another purpose.
func HasRCONGrant(annotations map[string]string) bool {
	for key := range annotations {
		if strings.HasPrefix(key, "gameplane.local/rcon-server-") {
			return true
		}
	}
	return false
}

// ProviderSecretAllowed limits optional mod portal inputs to independent
// namespace Secrets. Callers still validate identity, deletion and aliases
// on the workload before admitting the reference or projecting its keys.
func ProviderSecretAllowed(name, typ string, labels, annotations map[string]string, owners int, extraNames ...string) bool {
	return name != "" && owners == 0 && !HasRCONGrant(annotations) && !CredentialReserved(name, typ, labels, extraNames...)
}
