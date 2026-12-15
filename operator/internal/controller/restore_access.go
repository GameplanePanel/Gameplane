package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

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
		if !expected[dst] || cp.OrigName == "" || cp.CopyName != restoredRefName(gs.Name, cp.OrigName) ||
			aliasesDestination(gs, refItem{kind: cp.Kind, name: cp.OrigName}) {
			return fmt.Errorf("invalid planned snapshot reference: %w", errRefNotOwned)
		}
		delete(expected, dst)
	}
	return nil
}
