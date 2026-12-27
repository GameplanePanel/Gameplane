package controller

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"

	corev1 "k8s.io/api/core/v1"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

const restoreInputPlan = "restore.gameplane.local/input-plan"

// The copy plan maps each source object to its new name. Bind those
// objects to the reviewed keys, recipient and environment order as well.
// Never put literal environment values or Secret contents in annotations.
func snapshotInputDigest(gs *gp.GameServer, copies []refCopy) (string, error) {
	if len(copies) == 0 {
		return "", nil
	}
	type entry struct {
		Index  int
		Name   string
		Source *corev1.EnvVarSource
	}
	var inputs []entry
	for i, v := range gs.Spec.Env {
		if src := v.ValueFrom; src != nil && (src.SecretKeyRef != nil || src.ConfigMapKeyRef != nil) {
			if v.Value != "" || src.SecretKeyRef != nil && src.ConfigMapKeyRef != nil || src.FieldRef != nil || src.ResourceFieldRef != nil {
				return "", fmt.Errorf("ambiguous snapshot environment source: %w", errRefNotOwned)
			}
			inputs = append(inputs, entry{i, v.Name, src})
		}
	}
	var tunnel *gp.GameServerTunnel
	if t := gs.Spec.Networking.Tunnel; t != nil && t.CredentialsSecretRef != nil {
		tunnel = t
	}
	data, err := json.Marshal([]any{gs.Spec.TemplateRef.Name, gs.Spec.Version, gs.Spec.Image, inputs, tunnel, copies})
	if err != nil {
		return "", fmt.Errorf("encode snapshot input bindings: %w", err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func reviewedInputs(target *gp.GameServer) bool {
	_, snapshot := target.Annotations[accessSnapshotUID]
	_, backup := target.Annotations[accessBackupUID]
	return snapshot || backup
}

// A copy is a new link, even when the original assignment predates the
// panel cutover. Never let a service credential acquire an ordinary name.
func eligibleSnapshotSecret(sec *corev1.Secret, owner, target *gp.GameServer) bool {
	if !isServerOwnedSecret(sec, owner) {
		return false
	}
	if !reviewedInputs(target) {
		return true
	}
	if sec.UID == "" || serviceSecret(sec) || sa.ServerCredentialReserved(owner.Name, sec.Name) ||
		owner.Spec.BackupPolicy != nil && owner.Spec.BackupPolicy.RepoRef.Name == sec.Name {
		return false
	}
	// During planning the target still uses the original names. During
	// copying and retry it must use their deterministic replacements.
	dst := sec.Name
	if owner.UID != target.UID && target.UID != "" {
		dst = restoredRefName(target.Name, sec.Name)
	}
	if credentialForTunnel(owner, sec.Name) {
		src, next := owner.Spec.Networking.Tunnel, target.Spec.Networking.Tunnel
		return src != nil && src.CredentialsSecretRef != nil && src.CredentialsSecretRef.Name == sec.Name &&
			next != nil && next.CredentialsSecretRef != nil && next.CredentialsSecretRef.Name == dst &&
			next.Provider == src.Provider && !usedInEnv(owner.Spec.Env, sec.Name) && !usedInEnv(target.Spec.Env, dst)
	}
	return !credentialForTunnel(target, dst) && usedInEnv(owner.Spec.Env, sec.Name) && usedInEnv(target.Spec.Env, dst)
}

// Guard both names. A template can name a prospective destination even
// before the operator creates the corresponding server-owned Secret.
func checkSnapshotCredentials(gs *gp.GameServer, tmpl *gp.GameTemplate, initial bool) error {
	if err := checkInputPurpose(gs, tmpl, gs.Spec.Env); err != nil {
		return fmt.Errorf("snapshot environment uses a dedicated credential: %w", errLifecycleGenerationChanged)
	}
	spec := gs.Spec
	spec.BackupPolicy = nil
	for _, ref := range extractSpecRefs(&spec) {
		if ref.kind != secretRefKind {
			continue
		}
		if templateCredential(tmpl, ref.name) || sa.CredentialReserved(ref.name, "", nil, hostKeySecret()) ||
			sa.ServerCredentialReserved(gs.Name, ref.name) || initial && templateCredential(tmpl, restoredRefName(gs.Name, ref.name)) {
			return fmt.Errorf("snapshot credential already has another use: %w", errLifecycleGenerationChanged)
		}
	}
	return nil
}
