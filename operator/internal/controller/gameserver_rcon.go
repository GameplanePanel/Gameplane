package controller

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// rconAuthMountPath is where the resolved RCON password is mounted into
// the agent sidecar; the agent reads it via --rcon-password-file.
const rconAuthMountPath = "/etc/gameplane/rcon"

// rconSecretName is the operator-managed Secret holding a generated RCON
// password when the template doesn't reference an external one.
func rconSecretName(gs *gameplanev1alpha1.GameServer) string {
	return gs.Name + "-rcon"
}

// resolvedRCON describes where the RCON password lives for a GameServer:
// either an operator-generated Secret, the template's PasswordSecretRef, or
// a game-managed password file. enabled is false when the game exposes no RCON.
type resolvedRCON struct {
	enabled      bool
	secretName   string
	secretKey    string
	passwordFile string
	// passwordEnv is the game-container env var to inject the password
	// into, "" when the template doesn't declare one or when using passwordFile.
	passwordEnv string
	port        int32
	// external is true when the template names its own Secret through
	// PasswordSecretRef; the operator never adopts, writes or deletes it.
	external bool
}

// resolveRCON computes effective RCON configuration and credentials for a game server.
func resolveRCON(gs *gameplanev1alpha1.GameServer, tmpl *gameplanev1alpha1.GameTemplate) resolvedRCON {
	if !templateHasRCON(tmpl) {
		return resolvedRCON{}
	}
	r := resolvedRCON{enabled: true, passwordEnv: tmpl.Spec.RCON.PasswordEnv}
	// Port defaults to 25575 when the template doesn't specify one.
	if tmpl.Spec.RCON.Port != 0 {
		r.port = tmpl.Spec.RCON.Port
	} else {
		r.port = 25575
	}
	// Precedence: authentication=false > PasswordSecretRef > PasswordFile > operator-generated Secret
	if !tmpl.Spec.RCON.AuthenticationEnabled() {
		// The console has no authentication (e.g. Nuclear Option's loopback-only
		// remote-command port): no Secret is minted, nothing is mounted for the
		// agent, and no password env var is injected into the game container.
		r.secretName = ""
		r.secretKey = ""
		r.passwordEnv = ""
		return r
	}
	if ref := tmpl.Spec.RCON.PasswordSecretRef; ref != nil {
		r.secretName = ref.Name
		r.secretKey = ref.Key
		r.external = true
	} else if tmpl.Spec.RCON.PasswordFile != "" {
		r.passwordFile = tmpl.Spec.RCON.PasswordFile
		r.passwordEnv = ""
	} else if tmpl.Spec.RCON.Protocol == "cli" && tmpl.Spec.RCON.PasswordEnv == "" {
		// "cli" protocol without passwordEnv or passwordSecretRef does not require a generated secret.
		r.secretName = ""
		r.secretKey = ""
	} else {
		r.secretName = rconSecretName(gs)
		r.secretKey = "password"
	}
	return r
}

var errExternalRCONNotGranted = errors.New("external Secret owner has not authorized this RCON key for the GameServer")

// reconcileExternalRCON checks the Secret owner's grant before replacing a
// generated credential. Reject missing grants from metadata alone. Only
// then read the approved version to check its Kubernetes Secret type.
func (r *GameServerReconciler) reconcileExternalRCON(ctx context.Context, gs *gameplanev1alpha1.GameServer, rc resolvedRCON) error {
	if !rc.external {
		return nil
	}
	key := client.ObjectKey{Namespace: gs.Namespace, Name: rc.secretName}
	sec := &metav1.PartialObjectMetadata{}
	sec.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("Secret"))
	reader := r.APIReader
	if reader == nil {
		reader = r.Client
	}
	if err := reader.Get(ctx, key, sec); err != nil {
		return fmt.Errorf("read RCON Secret %s metadata: %w", key, err)
	}
	if gs.UID == "" || rc.secretKey == "" || !sec.DeletionTimestamp.IsZero() || client.ObjectKeyFromObject(sec) != key ||
		!rconPurposeAllowed(gs, rc.secretName, sec.Labels) ||
		len(sec.OwnerReferences) > 0 && (rc.secretName != rconSecretName(gs) || !ownedServerInput(sec, gs)) ||
		sec.Annotations["gameplane.local/rcon-server-"+string(gs.UID)] != rc.secretKey {
		return fmt.Errorf("RCON Secret %s for GameServer %s: %w", key, gs.Name, errExternalRCONNotGranted)
	}
	// PartialObjectMetadata omits type. A different version requires a
	// new pass, even if the replacement kept the same name and grant.
	var approved corev1.Secret
	if err := reader.Get(ctx, key, &approved); err != nil {
		return fmt.Errorf("check granted RCON Secret %s: %w", key, err)
	}
	if client.ObjectKeyFromObject(&approved) != key || approved.UID != sec.UID || approved.ResourceVersion != sec.ResourceVersion ||
		approved.DeletionTimestamp != nil || sa.CredentialReserved(approved.Name, string(approved.Type), approved.Labels, hostKeySecret()) {
		return fmt.Errorf("RCON Secret %s for GameServer %s: %w", key, gs.Name, errExternalRCONNotGranted)
	}
	if rc.secretName == rconSecretName(gs) {
		return nil
	}
	previous := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: rconSecretName(gs), Namespace: gs.Namespace}}
	return r.deleteIfControlledBy(ctx, gs, previous)
}

// rconPasswordSourceAnnotation marks a <gs>-rcon Secret whose password came
// from the GameServer's config rather than being generated, so clearing the
// config field later rotates it to a fresh generated password.
const (
	rconPasswordSourceAnnotation = "gameplane.local/rcon-password-source"
	rconPasswordSourceConfig     = "config"
)

// rconConfigPassword returns the password the user set in spec.config for the
// env-target configSchema field that exports the template's rcon.passwordEnv
// (for example FS25 ADMIN_PASSWORD), or "" when no such field exists or the
// user left it empty. Template defaults are ignored on purpose: a default is
// public in the template, so it never replaces a generated password.
func rconConfigPassword(gs *gameplanev1alpha1.GameServer, tmpl *gameplanev1alpha1.GameTemplate) string {
	if tmpl.Spec.RCON == nil || tmpl.Spec.RCON.PasswordEnv == "" {
		return ""
	}
	env := tmpl.Spec.RCON.PasswordEnv
	for _, f := range tmpl.Spec.ConfigSchema {
		if f.Target == "file" || configEnvName(f) != env {
			continue
		}
		return gs.Spec.Config[f.Name]
	}
	return ""
}

// errRCONSecretNotOwned reports that <gs>-rcon exists but is not controlled by
// the GameServer, so the operator refuses to use it as the RCON password.
var errRCONSecretNotOwned = errors.New("secret exists and is not controlled by this GameServer")

// recordRCONSecretForeign emits a Warning event on gs (no Secret contents). It
// is a no-op without an EventRecorder.
func (r *GameServerReconciler) recordRCONSecretForeign(gs *gameplanev1alpha1.GameServer, secretName string) {
	if r.EventRecorder == nil {
		return
	}
	reason := "RCONSecretNotOwned"
	message := fmt.Sprintf("Secret %q already exists and was not created by this GameServer; the operator will not use it as the RCON password. Delete or rename it so the operator can generate one", secretName)
	r.EventRecorder.Eventf(gs, nil, corev1.EventTypeWarning, reason, reason, "%s", message)
}

// reconcileRCONSecret ensures an RCON password exists for the GameServer.
// When the template declares RCON, doesn't reference an external Secret, and
// doesn't use a game-managed password file, the operator generates a random
// password into <gs>-rcon and preserves it across reconciles, unless the
// user set the config field that exports rcon.passwordEnv: then that value is
// stored instead (see rconConfigPassword). Templates that
// reference their own Secret, use a password file, or expose no RCON, get
// nothing (the <gs>-rcon Secret is removed when RCON is disabled, same
// lifecycle as the config Secret).
func (r *GameServerReconciler) reconcileRCONSecret(
	ctx context.Context, gs *gameplanev1alpha1.GameServer, tmpl *gameplanev1alpha1.GameTemplate,
) error {
	rc := resolveRCON(gs, tmpl)
	sec := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: rconSecretName(gs), Namespace: gs.Namespace},
	}
	// reconcileExternalRCON checks the Secret owner's grant before removing a
	// previous generated credential. It never mutates the external Secret.
	if rc.external {
		return nil
	}
	// Only manage <gs>-rcon ourselves when RCON is enabled, no external
	// PasswordSecretRef is set, and no game-managed password file is used.
	if !rc.enabled || rc.secretName != rconSecretName(gs) {
		return r.deleteIfControlledBy(ctx, gs, sec)
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, sec, func() error {
		// Never adopt a Secret this GameServer does not control: any user able
		// to create Secrets (e.g. a backup destination named "<gs>-rcon") could
		// otherwise choose the server's RCON password. Operator-created Secrets
		// always carry the controller reference, so they stay reusable.
		if sec.ResourceVersion != "" && !metav1.IsControlledBy(sec, gs) {
			return errRCONSecretNotOwned
		}
		sec.Type = corev1.SecretTypeOpaque
		if sec.Data == nil {
			sec.Data = map[string][]byte{}
		}
		if sec.Annotations == nil {
			sec.Annotations = map[string]string{}
		}
		if pw := rconConfigPassword(gs, tmpl); pw != "" {
			// The user typed the password into the template's config field
			// for passwordEnv: store it here so the game (which reads this
			// Secret through rconGameEnv) and the agent agree on it.
			sec.Data["password"] = []byte(pw)
			sec.Annotations[rconPasswordSourceAnnotation] = rconPasswordSourceConfig
			return controllerutil.SetControllerReference(gs, sec, r.Scheme)
		}
		if sec.Annotations[rconPasswordSourceAnnotation] == rconPasswordSourceConfig {
			// The user cleared the field: stop using their old password
			// and generate a fresh one below.
			delete(sec.Data, "password")
			delete(sec.Annotations, rconPasswordSourceAnnotation)
		}
		if len(sec.Data["password"]) == 0 {
			pw, gerr := generatePassword()
			if gerr != nil {
				return gerr
			}
			sec.Data["password"] = []byte(pw)
		}
		return controllerutil.SetControllerReference(gs, sec, r.Scheme)
	})
	if errors.Is(err, errRCONSecretNotOwned) {
		r.recordRCONSecretForeign(gs, sec.Name)
	}
	if err != nil {
		return fmt.Errorf("reconcile rcon Secret %s/%s: %w", gs.Namespace, sec.Name, err)
	}
	return nil
}

// agentVolumeMounts returns the agent sidecar's volume mounts, adding the
// RCON password mount when the game exposes RCON and doesn't use a game-
// managed password file, the per-(version+loader) mod volume when the active
// version selects one, and per-provider mod-portal credential mounts. The agent
// must see the same mounted mod dir the game reads so the Mods tab operates on it.
//
// Deliberately NOT mounted here: spec.storage.extra volumes (see
// gameserver_extravolumes.go). The agent's file browser (agent/internal/files)
// is rooted at exactly one path — --data-root, i.e. this same dataMount — and
// rejects any resolved path outside it; it has no notion of a second root. An
// extra volume's whole reason to exist is an absolute MountPath with no safe
// common parent with the data volume, so mounting it into the agent would add
// an unreachable mount with no Files-tab benefit. If a future change wants
// those directories visible in the Files tab, that requires teaching the agent
// to serve multiple roots, not just adding a VolumeMount here.
func agentVolumeMounts(gs *gameplanev1alpha1.GameServer, tmpl *gameplanev1alpha1.GameTemplate, ver *gameplanev1alpha1.GameVersion, dataMount string) []corev1.VolumeMount {
	mounts := []corev1.VolumeMount{
		{Name: "data", MountPath: dataMount},
		{Name: "agent-tls", MountPath: "/etc/gameplane/agent-tls", ReadOnly: true},
	}
	rc := resolveRCON(gs, tmpl)
	if rc.enabled && rc.passwordFile == "" && rc.secretName != "" {
		mounts = append(mounts, corev1.VolumeMount{
			Name: "rcon-password", MountPath: rconAuthMountPath, ReadOnly: true,
		})
	}
	if m := modVolumeMount(tmpl, ver); m != nil {
		mounts = append(mounts, *m)
	}
	mounts = append(mounts, modCredVolumeMounts(resolveModCreds(tmpl))...)
	return mounts
}

// rconGameEnv returns the env var that injects the resolved RCON password
// into the game container, or nil when the template declares no PasswordEnv
// or uses a game-managed password file. Appended last so it overrides the
// config field's own env entry; a password the user typed into that field
// still reaches the game, because reconcileRCONSecret copies it into this
// Secret. The game and agent therefore always agree on the password.
func rconGameEnv(gs *gameplanev1alpha1.GameServer, tmpl *gameplanev1alpha1.GameTemplate) *corev1.EnvVar {
	rc := resolveRCON(gs, tmpl)
	if !rc.enabled || rc.passwordEnv == "" || rc.passwordFile != "" {
		return nil
	}
	return &corev1.EnvVar{
		Name: rc.passwordEnv,
		ValueFrom: &corev1.EnvVarSource{
			SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: rc.secretName},
				Key:                  rc.secretKey,
			},
		},
	}
}

// generatePassword returns a 32-hex-char (128-bit) random password.
func generatePassword() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate rcon password: %w", err)
	}
	return hex.EncodeToString(b), nil
}
