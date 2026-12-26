package reset

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// An older binary could commit the schema before enabling access. The legacy
// dry run cannot authorize any decisions written in the new tables. Check the
// exact initial state without deleting or reseeding evidence. An active retry
// is handled separately and must preserve later decisions.
func verifyInactivePolicy(ctx context.Context, q db.Reader) error {
	const initialized = `SELECT EXISTS(
		SELECT 1 FROM access_reset_state WHERE id=1 AND active=0 AND revision=1 AND recovery_point='' AND activated_at=''
	) AND EXISTS(SELECT 1 FROM roles WHERE name='@assigned-servers-only' AND builtin=1)
	AND NOT EXISTS(SELECT 1 FROM role_permissions WHERE role_name='@assigned-servers-only')
	AND NOT EXISTS(SELECT 1 FROM users WHERE suspended<>0 OR role='@assigned-servers-only')
	AND NOT EXISTS(
		SELECT 1 FROM user_role_bindings b LEFT JOIN users u ON u.id=b.user_id
		WHERE b.registration_uid<>'' OR b.namespace_uid<>'' OR b.binding_kind<>
			CASE WHEN b.cluster='local' AND b.namespace='*' AND u.role=b.role_name THEN 'primary' ELSE 'legacy' END
	)
	AND NOT EXISTS(SELECT 1 FROM sftp_service_tokens WHERE registration_uid<>'')
	AND NOT EXISTS(SELECT 1 FROM sftp_cluster_endpoints WHERE registration_uid<>'')
	AND NOT EXISTS(SELECT 1 FROM sftp_sessions WHERE registration_uid<>'')
	AND NOT EXISTS(SELECT 1 FROM deleted_server_role_ids)
	AND NOT EXISTS(SELECT 1 FROM workload_role_scopes)
	AND NOT EXISTS(SELECT 1 FROM workload_role_inheritance)
	AND NOT EXISTS(SELECT 1 FROM workload_permission_targets)
	AND NOT EXISTS(SELECT 1 FROM workload_preview_receipts)
	AND NOT EXISTS(SELECT 1 FROM server_access_memberships)
	AND NOT EXISTS(SELECT 1 FROM server_access_member_roles)
	AND NOT EXISTS(SELECT 1 FROM access_blocks)
	AND NOT EXISTS(SELECT 1 FROM access_reset_review)
	AND NOT EXISTS(SELECT 1 FROM access_template_reviews)
	AND NOT EXISTS(SELECT 1 FROM access_template_permissions)
	AND NOT EXISTS(SELECT 1 FROM access_template_contributions)
	AND NOT EXISTS(SELECT 1 FROM access_template_role_permissions)
	AND NOT EXISTS(SELECT 1 FROM access_template_suspensions)
	AND NOT EXISTS(SELECT 1 FROM access_template_observations)
	AND NOT EXISTS(SELECT 1 FROM access_owner_transfer_journal)
	AND NOT EXISTS(SELECT 1 FROM member_account_invitations)
	AND NOT EXISTS(SELECT 1 FROM audit_scope_targets)
	AND (SELECT COUNT(*) FROM server_access_roles)=?`
	seeds := serveraccess.BaseRoleSeeds()
	var clean bool
	if err := q.QueryRowContext(ctx, initialized, len(seeds)).Scan(&clean); err != nil {
		return fmt.Errorf("inspect initial access state: %w", err)
	}
	if !clean {
		return errors.New("inactive database contains unexpected access decisions; keep traffic fenced and reconcile against the trusted backup")
	}
	for _, role := range seeds {
		grants, err := json.Marshal(role.Grants)
		if err != nil {
			return fmt.Errorf("encode expected base role: %w", err)
		}
		if err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM server_access_roles
			WHERE id=? AND name=? AND grants=? AND retired=0 AND revision=1 AND template_identity=''
			AND target_registration_uid='' AND target_namespace_uid='' AND target_server_uid='')`,
			role.ID, role.Name, string(grants)).Scan(&clean); err != nil {
			return fmt.Errorf("check initial base role %s: %w", role.ID, err)
		}
		if !clean {
			return fmt.Errorf("inactive database differs from the initial %s role; keep traffic fenced and reconcile against the trusted backup", role.ID)
		}
	}
	return nil
}
