package controller

import (
	"context"
	"errors"
	"fmt"
	"maps"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

var errCredentialPurpose = errors.New("secret is reserved for a different purpose")

func hostKeySecret() string {
	return sa.SFTPHostKeySecret()
}

func serviceSecret(sec *corev1.Secret) bool {
	return sa.CredentialReserved(sec.Name, string(sec.Type), sec.Labels, hostKeySecret()) || sa.HasRCONGrant(sec.Annotations)
}

// Generated Secrets have predictable names. Never adopt a namesake or
// repurpose a controller output that now has a second credential consumer.
// CreateOrUpdate calls this guard for a blank object on create and again
// with the observed version for any update. Cleanup uses the same predicate.
func (r *GameServerReconciler) generatedSecretAllowed(gs *gp.GameServer, sec *corev1.Secret) bool {
	if gs.UID == "" || gs.Name == "" || gs.Namespace == "" || gs.DeletionTimestamp != nil ||
		sec.Namespace != gs.Namespace || sec.DeletionTimestamp != nil ||
		sec.Namespace == r.AgentCASecretNamespace && sec.Name == r.AgentCASecretName || r.InstallCertificates.holds(sec) ||
		gs.Spec.BackupPolicy != nil && gs.Spec.BackupPolicy.RepoRef.Name == sec.Name ||
		credentialForTunnel(gs, sec.Name) || usedInEnv(gs.Spec.Env, sec.Name) || sa.HasRCONGrant(sec.Annotations) {
		return false
	}
	existing := sec.ResourceVersion != "" || sec.UID != "" || len(sec.OwnerReferences) != 0
	if existing && !hasSoleController(sec, gs, "GameServer") {
		return false
	}
	labels := sec.Labels
	kind := corev1.SecretTypeOpaque
	switch sec.Name {
	case agentTLSSecretName(gs), captureTLSSecretName(gs), tunnelTLSSecretName(gs):
		kind = corev1.SecretTypeTLS
	case curseforgeKeySecretName(gs):
		if existing && labels[curseforgeKeyCopyLabel] != "true" {
			return false
		}
		labels = maps.Clone(labels)
		delete(labels, curseforgeKeyCopyLabel)
	case configSecretName(gs), filesSecretName(gs), rconSecretName(gs):
	default:
		return false
	}
	return (sec.Type == "" || sec.Type == kind) && !sa.CredentialReserved(sec.Name, "", labels, hostKeySecret())
}

func credentialForTunnel(gs *gp.GameServer, name string) bool {
	t := gs.Spec.Networking.Tunnel
	return name == gs.Name+"-tunnel-auth" || t != nil && t.CredentialsSecretRef != nil && name == t.CredentialsSecretRef.Name
}

func usedInEnv(env []corev1.EnvVar, name string) bool {
	for _, v := range env {
		if src := v.ValueFrom; src != nil && src.SecretKeyRef != nil && src.SecretKeyRef.Name == name {
			return true
		}
	}
	return false
}

func templateCredential(tmpl *gp.GameTemplate, name string) bool {
	if tmpl == nil {
		return false
	}
	if rc := tmpl.Spec.RCON; rc != nil && rc.PasswordSecretRef != nil && rc.PasswordSecretRef.Name == name {
		return true
	}
	for _, secret := range resolveModCreds(tmpl).providers {
		if name == secret {
			return true
		}
	}
	return false
}

func eligibleTunnelSecret(sec *corev1.Secret, gs *gp.GameServer, tmpl *gp.GameTemplate) bool {
	return canMountServerSecret(sec, gs) && !sa.ServerCredentialReserved(gs.Name, sec.Name) &&
		!templateCredential(tmpl, sec.Name) && !usedInEnv(gs.Spec.Env, sec.Name)
}

func checkInputPurpose(gs *gp.GameServer, tmpl *gp.GameTemplate, env []corev1.EnvVar) error {
	for _, entry := range env {
		if entry.ValueFrom == nil || entry.ValueFrom.SecretKeyRef == nil {
			continue
		}
		name := entry.ValueFrom.SecretKeyRef.Name
		if sa.ServerCredentialReserved(gs.Name, name) || credentialForTunnel(gs, name) || templateCredential(tmpl, name) {
			return fmt.Errorf("environment variable %s: %w", entry.Name, errCredentialPurpose)
		}
	}
	return nil
}

// Validate the same credential recipients the pod will project. Recheck
// through the uncached reader on every reconcile, even for pinned templates.
// A missing optional provider input remains optional.
func (r *GameServerReconciler) validatePortalCredentials(ctx context.Context, gs *gp.GameServer, tmpl *gp.GameTemplate) error {
	caps := tmpl.Spec.Capabilities
	if caps == nil || caps.Mods == nil || caps.Mods.Registry == nil {
		return nil
	}
	seen := map[string]bool{}
	engines := map[string]bool{}
	for _, provider := range caps.Mods.Registry.Providers {
		if provider.CredentialsSecretRef == nil {
			continue
		}
		name := provider.CredentialsSecretRef.Name
		rc := tmpl.Spec.RCON
		if seen[name] || engines[provider.Provider] || len(validation.IsDNS1123Subdomain(name)) != 0 ||
			sa.ServerCredentialReserved(gs.Name, name) || credentialForTunnel(gs, name) ||
			gs.Spec.BackupPolicy != nil && gs.Spec.BackupPolicy.RepoRef.Name == name ||
			rc != nil && rc.PasswordSecretRef != nil && rc.PasswordSecretRef.Name == name ||
			usedInEnv(gs.Spec.Env, name) || sa.CredentialReserved(name, "", nil, hostKeySecret()) {
			return fmt.Errorf("mod provider %s: %w", provider.Provider, errCredentialPurpose)
		}
		seen[name], engines[provider.Provider] = true, true
		var sec corev1.Secret
		key := client.ObjectKey{Namespace: gs.Namespace, Name: name}
		err := r.wipeReader().Get(ctx, key, &sec)
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("read mod credential for %s: %w", provider.Provider, err)
		}
		if client.ObjectKeyFromObject(&sec) != key || sec.DeletionTimestamp != nil ||
			!sa.ProviderSecretAllowed(name, string(sec.Type), sec.Labels, sec.Annotations, len(sec.OwnerReferences), hostKeySecret()) {
			return fmt.Errorf("mod provider %s: %w", provider.Provider, errCredentialPurpose)
		}
	}
	return nil
}

// An input refusal must still let an owned workload stop or park. Keep
// these checks together with the external console grant in the stop path.
func (r *GameServerReconciler) workloadCredentials(ctx context.Context, gs *gp.GameServer, tmpl *gp.GameTemplate, ver *gp.GameVersion) error {
	if err := r.validateEnvSources(ctx, gs, tmpl, gs.Spec.Env); err != nil {
		return err
	}
	if err := r.validateTemplateEnvSources(ctx, gs, tmpl, ver); err != nil {
		return err
	}
	if err := r.validatePortalCredentials(ctx, gs, tmpl); err != nil {
		return err
	}
	return r.reconcileExternalRCON(ctx, gs, resolveRCON(gs, tmpl))
}

func rconPurposeAllowed(gs *gp.GameServer, name string, labels map[string]string) bool {
	return !sa.CredentialReserved(name, "", labels, hostKeySecret()) &&
		(name == rconSecretName(gs) || !sa.ServerCredentialReserved(gs.Name, name)) &&
		!credentialForTunnel(gs, name) && !usedInEnv(gs.Spec.Env, name) &&
		(gs.Spec.BackupPolicy == nil || gs.Spec.BackupPolicy.RepoRef.Name != name)
}
