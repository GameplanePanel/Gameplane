package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"

	corev1 "k8s.io/api/core/v1"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// A snapshot supplies game data. Packet capture and access decisions belong
// to a specific running server and must be made again for its replacement.
func prepareSnapshotCopy(rs *gp.Restore, created *gp.GameServer) error {
	if c := created.Spec.Capture; c != nil {
		c.Enabled, c.NodeDiagnostic = false, false
		if c.RetentionSeconds == nil {
			created.Spec.Capture = nil
		}
	}
	// A first launch on a new UID cannot replay a backup or retry
	// request admitted for the original server.
	if pack := created.Spec.Modpack; pack != nil {
		id := rs.Annotations[accessModpackRequestID]
		if _, reviewed := rs.Annotations[accessSourceServerUID]; !reviewed {
			id = ""
		} else if id == pack.RequestID {
			return fmt.Errorf("snapshot reused a source pack request: %w", errRefNotOwned)
		}
		pack.BackupFirst, pack.RequestID = false, id
	}
	if _, reviewed := rs.Annotations[accessSourceServerUID]; !reviewed {
		return nil
	}
	// A CSI restore creates a new server. Only the actor authenticated at
	// admission owns it. A source name or the original server's ACL cannot
	// supply a missing creator identity.
	raw := rs.Annotations[accessCreatorID]
	creator, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || creator <= 0 || strconv.FormatInt(creator, 10) != raw {
		return fmt.Errorf("snapshot restore has no valid creator: %w", errRefNotOwned)
	}
	uid, pinned := rs.Annotations[accessDestinationUID]
	if pinned != (created.Spec.BackupPolicy != nil) || pinned && uid == "" {
		return fmt.Errorf("snapshot backup policy does not match admission: %w", errRefNotOwned)
	}
	if created.Annotations == nil {
		created.Annotations = make(map[string]string)
	}
	for _, key := range []string{accessSnapshotUID, accessBackupUID} {
		if rs.Annotations[key] == "" {
			return fmt.Errorf("missing snapshot approval: %w", errRefNotOwned)
		}
		created.Annotations[key] = rs.Annotations[key]
	}
	created.Annotations["gameplane.local/owner-id"] = raw
	if name := rs.Annotations[accessCreatorName]; name != "" {
		created.Annotations["gameplane.local/owner"] = name
	}
	if pinned {
		created.Annotations[accessDestinationUID] = uid
	}
	return nil
}

const restoreContentPlan = "restore.gameplane.local/content-plan"

// The source generation and effective template pin the admission checks
// until creation. Persist the copied selection on the Restore as a digest
// so a retry can verify the target even after the source is gone.
func snapshotContentPlan(rs *gp.Restore, gs *gp.GameServer) (string, error) {
	if _, reviewed := rs.Annotations[accessSourceServerUID]; !reviewed {
		return "", nil
	}
	var ids []gp.ModRef
	if gs.Spec.Mods != nil && len(gs.Spec.Mods.IDs) != 0 {
		ids = gs.Spec.Mods.IDs
	}
	approved, hasIDs := rs.Annotations[accessModIDs]
	if hasIDs != (len(ids) > 0) || hasIDs && approved != "approved" {
		return "", fmt.Errorf("snapshot mod list does not match admission: %w", errRefNotOwned)
	}
	pack := gs.Spec.Modpack
	requestID, hasPack := rs.Annotations[accessModpackRequestID]
	if hasPack != (pack != nil) {
		return "", fmt.Errorf("snapshot modpack does not match admission: %w", errRefNotOwned)
	}
	if pack != nil {
		raw, err := hex.DecodeString(requestID)
		if err != nil || len(raw) != 16 || hex.EncodeToString(raw) != requestID || pack.RequestID != requestID || pack.BackupFirst {
			return "", fmt.Errorf("invalid snapshot pack request: %w", errRefNotOwned)
		}
	}
	if !hasIDs && !hasPack {
		return "", nil
	}
	mount := "/data"
	if gs.Spec.Storage != nil && gs.Spec.Storage.MountPath != "" {
		mount = gs.Spec.Storage.MountPath
	}
	data, err := json.Marshal([]any{gs.Spec.TemplateRef.Name, gs.Spec.Version, gs.Spec.Image, mount, ids, pack})
	if err != nil {
		return "", fmt.Errorf("encode snapshot content: %w", err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

// A copied env override must not replace a reviewed selection or bring
// its Secret along. Only the initial copy may discard regenerated values.
// On a retry the stored target must already satisfy the same rules.
func checkSnapshotEnvironment(gs *gp.GameServer, tmpl *gp.GameTemplate, initial bool) error {
	if err := checkSnapshotCredentials(gs, tmpl, initial); err != nil {
		return err
	}
	if len(gs.Spec.Env) == 0 && len(gs.Spec.Config) == 0 {
		return nil
	}
	spec, err := templateAccessSpec(tmpl)
	if err != nil {
		return err
	}
	aliases, ok := sa.ModEnvironmentAliases(spec)
	if !ok {
		return fmt.Errorf("invalid template content environment: %w", errLifecycleGenerationChanged)
	}
	fields, ok := sa.ModConfigurationAliases(spec)
	if !ok {
		return fmt.Errorf("invalid template content configuration: %w", errLifecycleGenerationChanged)
	}
	for key, value := range gs.Spec.Config {
		if !fields[key].Allows(value) {
			return fmt.Errorf("snapshot configuration overrides a content selection: %w", errLifecycleGenerationChanged)
		}
	}
	passwords, _, valid := sa.TemplatePasswords(spec)
	if !valid {
		return fmt.Errorf("invalid snapshot credential schema: %w", errLifecycleGenerationChanged)
	}
	for _, v := range gs.Spec.Env {
		if passwords[v.Name] {
			return fmt.Errorf("snapshot environment overrides a protected credential: %w", errLifecycleGenerationChanged)
		}
	}
	// Only the names are needed. Keep the typed values, including unrelated
	// SecretKeyRefs and their order, intact.
	names := make([]any, len(gs.Spec.Env))
	for i, v := range gs.Spec.Env {
		names[i] = map[string]any{"name": v.Name}
	}
	hasIDs := gs.Spec.Mods != nil && len(gs.Spec.Mods.IDs) != 0
	keep, ok := sa.FilterCopiedContentEnv(names, aliases, gs.Spec.Modpack != nil, hasIDs)
	if !ok || !initial && len(keep) != len(names) {
		return fmt.Errorf("snapshot environment overrides a content selection: %w", errLifecycleGenerationChanged)
	}
	if len(keep) != len(names) {
		gs.Spec.Env = slices.DeleteFunc(gs.Spec.Env, func(v corev1.EnvVar) bool { return aliases[v.Name] != 0 })
	}
	return nil
}

func aliasesDestination(gs *gp.GameServer, ref refItem) bool {
	return ref.kind == secretRefKind && gs.Annotations[accessDestinationUID] != "" &&
		gs.Spec.BackupPolicy != nil && ref.name == gs.Spec.BackupPolicy.RepoRef.Name
}

// A panel-approved repository stays in its original Secret. Exclude it only
// in the backup policy. A second use in env or a tunnel must still be denied.
// A value copy lets the caller keep the original policy untouched.
func (r *RestoreReconciler) snapshotCopyRefs(ctx context.Context, restored *gp.GameServer, spec gp.GameServerSpec) ([]refItem, error) {
	if _, pinned := restored.Annotations[accessDestinationUID]; !pinned {
		return extractSpecRefs(&spec), nil
	}
	if spec.BackupPolicy == nil || restored.Spec.BackupPolicy == nil || spec.BackupPolicy.RepoRef != restored.Spec.BackupPolicy.RepoRef {
		return nil, fmt.Errorf("snapshot destination reference changed: %w", errRefNotOwned)
	}
	ref := &spec.BackupPolicy.RepoRef
	ok, err := readApprovedDestination(ctx, r.apiReader(), restored.Namespace, ref, restored.Annotations)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("snapshot destination is no longer approved: %w", errRefNotOwned)
	}
	spec.BackupPolicy = nil
	refs := extractSpecRefs(&spec)
	for _, item := range refs {
		if aliasesDestination(restored, item) {
			return nil, fmt.Errorf("snapshot destination cannot supply game credentials: %w", errRefNotOwned)
		}
	}
	return refs, nil
}

// Before claiming initial startup, require the reviewed server to still
// reference exactly the copies planned for it, even if the source is gone.
func (r *RestoreReconciler) checkSnapshotPlan(ctx context.Context, rs *gp.Restore, gs *gp.GameServer) error {
	if _, reviewed := rs.Annotations[accessSourceServerUID]; !reviewed {
		return nil
	}
	for _, key := range []string{accessSnapshotUID, accessBackupUID} {
		if gs.Annotations[key] == "" || gs.Annotations[key] != rs.Annotations[key] {
			return fmt.Errorf("snapshot approval changed: %w", errRefNotOwned)
		}
	}
	content, err := snapshotContentPlan(rs, gs)
	if err != nil {
		return err
	}
	if content != rs.Annotations[restoreContentPlan] {
		return fmt.Errorf("snapshot content changed after creation: %w", errRefNotOwned)
	}
	uid, pinned := rs.Annotations[accessDestinationUID]
	actual, present := gs.Annotations[accessDestinationUID]
	if pinned != present || uid != actual || pinned != (gs.Spec.BackupPolicy != nil) {
		return fmt.Errorf("snapshot destination approval changed: %w", errRefNotOwned)
	}
	refs, err := r.snapshotCopyRefs(ctx, gs, gs.Spec)
	if err != nil {
		return err
	}
	var plan []refCopy
	if err := json.Unmarshal([]byte(rs.Annotations["restore.gameplane.local/copy-plan"]), &plan); err != nil || len(plan) != len(refs) {
		return fmt.Errorf("invalid snapshot reference plan: %w", errRefNotOwned)
	}
	expected := make(map[refItem]bool, len(refs))
	for _, ref := range refs {
		expected[ref] = true
	}
	for _, cp := range plan {
		dst := refItem{kind: cp.Kind, name: cp.CopyName}
		if !expected[dst] || cp.OrigName == "" || cp.OrigUID == "" || cp.CopyName != restoredRefName(gs.Name, cp.OrigName) ||
			aliasesDestination(gs, refItem{kind: cp.Kind, name: cp.OrigName}) {
			return fmt.Errorf("invalid planned snapshot reference: %w", errRefNotOwned)
		}
		delete(expected, dst)
	}
	digest, err := snapshotInputDigest(gs, plan)
	if err != nil {
		return err
	}
	if digest != rs.Annotations[restoreInputPlan] {
		return fmt.Errorf("snapshot input binding changed: %w", errRefNotOwned)
	}
	return nil
}
