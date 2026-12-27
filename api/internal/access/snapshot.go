package access

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// Load reads fresh policy from one database snapshot. Resolve live Kubernetes
// identity before calling it; standalone registration may use the same DB.
func Load(ctx context.Context, store *db.Store, userID int64, target Target) (Snapshot, error) {
	return loadCurrent(ctx, store, userID, target, policyChange{})
}

// ReloadForCaller binds a dispatch check to the original browser or MCP
// credential in the same snapshot as the current grants. Policy previews
// and inventory may instead evaluate a different person. SFTP transfers
// have a separate file binding and SFTP session check.
func ReloadForCaller(ctx context.Context, store *db.Store, userID int64, target Target) (Snapshot, error) {
	user := auth.UserFromContext(ctx)
	if user == nil || user.ID != userID || userID <= 0 {
		return Snapshot{}, auth.ErrCredentialSessionChanged
	}
	return loadCurrent(ctx, store, userID, target, policyChange{checkCaller: true})
}

func loadCurrent(ctx context.Context, store *db.Store, userID int64, target Target, change policyChange) (Snapshot, error) {
	s, err := readPolicy(ctx, store, userID, target, change)
	if err == nil && len(s.Mismatches) > 0 {
		if err := s.PersistSuspensions(ctx, store.DB); err != nil {
			return Snapshot{}, err
		}
	}
	return s, err
}

// SameAuthority compares two live reads of an existing server before dispatch.
// Snapshot contains data only. The loaders order SQL rows and primary keys, so
// exact comparison includes selector and source changes without serializing or
// replaying the effects. Recheck the credential, workload selections and server
// resource version separately, as they are outside this server policy.
func (s Snapshot) SameAuthority(live Snapshot) bool {
	if !s.enabled || s.UserID <= 0 || s.provision || s.prospective || !s.validTarget() {
		return false
	}
	// Load persists this work list after excluding the mismatched permissions.
	// The next read has the same authority with an empty list.
	s.Mismatches, live.Mismatches = nil, nil
	return reflect.DeepEqual(s, live)
}

// Tentative inventory candidates must not persist suspensions from a stale page.
func readSnapshot(ctx context.Context, store *db.Store, userID int64, target Target) (Snapshot, error) {
	return readPolicy(ctx, store, userID, target, policyChange{})
}

func beginPolicyRead(ctx context.Context, store *db.Store) (*sql.Tx, error) {
	opts := sql.TxOptions{ReadOnly: true}
	if store.Driver == "postgres" {
		opts.Isolation = sql.LevelRepeatableRead
	}
	tx, err := store.DB.BeginTx(ctx, &opts)
	if err != nil {
		return nil, fmt.Errorf("begin access snapshot: %w", err)
	}
	return tx, nil
}

func readPolicy(ctx context.Context, store *db.Store, userID int64, target Target, change policyChange) (Snapshot, error) {
	tx, err := beginPolicyRead(ctx, store)
	if err != nil {
		return Snapshot{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, mcp := auth.MCPTokenFromContext(ctx); change.provision && mcp {
		return Snapshot{}, db.ErrAccessConflict
	}
	if change.provision || change.checkCaller {
		if _, err := auth.WorkloadCredentialRole(ctx, tx); err != nil {
			return Snapshot{}, fmt.Errorf("verify server credential: %w", err)
		}
	}
	s, err := loadPolicy(ctx, tx, userID, target, change)
	if err != nil {
		return Snapshot{}, err
	}
	if err := tx.Commit(); err != nil {
		return Snapshot{}, fmt.Errorf("close access snapshot: %w", err)
	}
	return s, nil
}

// LoadIn reads through the caller's repeatable-read or serialized management
// transaction. It performs no writes and never consults a legacy grant.
func LoadIn(ctx context.Context, q db.Reader, userID int64, target Target) (Snapshot, error) {
	return loadPolicy(ctx, q, userID, target, policyChange{})
}

// DirectAssignment is one explicit per-UID membership. An empty proposed
// assignment in LoadWithMembership models removal.
type DirectAssignment struct {
	RoleIDs []string   `json:"roleIds"`
	Grants  []sa.Grant `json:"grants"`
}

// LoadWithMembership previews a replacement without writing any policy. The
// inherited grants, template approvals and Blocks use the same snapshot as LoadIn.
func LoadWithMembership(ctx context.Context, q db.Reader, userID int64, target Target, proposed DirectAssignment) (Snapshot, error) {
	return loadPolicy(ctx, q, userID, target, policyChange{membership: &proposed})
}

// PreviewNewServerMembership evaluates the proposed primary role and direct
// membership for an account that doesn't exist yet. It cannot match ownership,
// scoped assignments or account-specific Blocks.
func PreviewNewServerMembership(ctx context.Context, q db.Reader, target Target, role string, proposed DirectAssignment, gates Gates) ([]Change, error) {
	before := Snapshot{Target: target, UserID: -1, enabled: true, prospective: true}
	if err := before.readProspectivePrimary(ctx, q, role); err != nil {
		return nil, err
	}
	if err := before.readTemplate(ctx, q); err != nil {
		return nil, err
	}
	after := before
	after.roles = map[string]bool{}
	if err := after.proposedMembership(ctx, q, proposed); err != nil {
		return nil, err
	}
	if err := after.readTemplate(ctx, q); err != nil {
		return nil, err
	}
	if err := after.readBlocks(ctx, q, nil); err != nil {
		return nil, err
	}
	return Preview(before, after, PreviewRequests(before, after, gates), gates), nil
}

func (s *Snapshot) readProspectivePrimary(ctx context.Context, q db.Reader, role string) error {
	rows, err := q.QueryContext(ctx, `SELECT r.builtin, p.permission FROM roles r JOIN role_permissions p ON p.role_name=r.name
		WHERE r.name=? ORDER BY p.permission`, role)
	if err != nil {
		return fmt.Errorf("read proposed primary role: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var builtin int
		var key string
		if err := rows.Scan(&builtin, &key); err != nil {
			return fmt.Errorf("read proposed primary permission: %w", err)
		}
		if role == "admin" && builtin == 1 && key == "*" {
			s.PrimaryAdmin = true
		}
		if s.Target.Cluster == scope.DefaultCluster {
			s.addPrimaryFleetGrant(role, key)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate proposed primary permissions: %w", err)
	}
	return nil
}

func (s *Snapshot) addPrimaryFleetGrant(role, key string) {
	if key != "*" {
		s.fleet = append(s.fleet, fleetGrant{key: key, source: Source{Kind: "primary-fleet", ID: key, Role: role, Scope: s.Target.Cluster}})
	}
}

type policyChange struct {
	checkCaller         bool
	provision           bool
	membership          *DirectAssignment
	role                *db.LiveServerRole
	previewReactivation bool
	batch               *policyBatch
}

// PreviewRole resolves all existing sources and their prerequisites with the
// prospective role grants, without changing assignments or writing to SQL.
func PreviewRole(ctx context.Context, q db.Reader, userID int64, target Target, role *db.LiveServerRole) (Snapshot, error) {
	return loadPolicy(ctx, q, userID, target, policyChange{role: role})
}

// LoadInventoryIn evaluates multiple UIDs for a single actor in one caller-
// supplied repeatable-read transaction. Fetch ordered inputs in bounded groups
// but resolve each UID's roles, template, history and Blocks independently.
func LoadInventoryIn(ctx context.Context, q db.Reader, userID int64, targets []Target) ([]Snapshot, error) {
	items := make([]Snapshot, len(targets))
	var actor *policyPrincipal
	var batch *policyBatch
	var end int
	for i, target := range targets {
		s := Snapshot{Target: target, UserID: userID, roles: map[string]bool{}}
		if !s.validTarget() || userID <= 0 {
			items[i] = s
			continue
		}
		if actor == nil {
			p, err := readPolicyPrincipal(ctx, q, userID, false)
			if err != nil {
				return nil, err
			}
			actor = &p
		}
		if i >= end && actor.user.ID == userID {
			end = i + policyBatchLength(targets[i:])
			batch = nil
			if end-i > 1 {
				var err error
				batch, err = readPolicyBatch(ctx, q, userID, targets[i:end])
				if err != nil {
					return nil, err
				}
			}
		}
		assignments, err := s.assignmentsFor(ctx, q, *actor, policyChange{batch: batch})
		if err != nil {
			return nil, err
		}
		live, err := assignments.qualify(ctx, q, batch)
		if err != nil {
			return nil, err
		}
		items[i] = live
	}
	return items, nil
}

func loadPolicy(ctx context.Context, q db.Reader, userID int64, target Target, change policyChange) (Snapshot, error) {
	s, err := loadAssignments(ctx, q, userID, target, change)
	if err != nil {
		return Snapshot{}, err
	}
	return s.qualify(ctx, q, change.batch)
}

// Unqualified assignments have no Decide method. Resolve their references
// against live policy or each side of a preview before evaluating a request.
type policyAssignments Snapshot

func loadAssignments(ctx context.Context, q db.Reader, userID int64, target Target, change policyChange) (policyAssignments, error) {
	s := Snapshot{Target: target, UserID: userID, roles: map[string]bool{}, provision: change.provision}
	if !s.validTarget() || userID <= 0 {
		return policyAssignments(s), nil
	}
	actor, err := readPolicyPrincipal(ctx, q, userID, change.previewReactivation)
	if err != nil {
		return policyAssignments{}, err
	}
	return s.assignmentsFor(ctx, q, actor, change)
}

type policyPrincipal struct {
	user auth.User
	work []auth.WorkloadGrants
}

func readPolicyPrincipal(ctx context.Context, q db.Reader, userID int64, previewReactivation bool) (policyPrincipal, error) {
	var primary sql.NullString
	var dormant bool
	var active int
	err := q.QueryRowContext(ctx, `SELECT u.role,
		u.suspended<>0 OR EXISTS(SELECT 1 FROM member_account_invitations i WHERE i.user_id=u.id),r.active
		FROM users u CROSS JOIN access_reset_state r WHERE u.id=? AND r.id=1`, userID).Scan(&primary, &dormant, &active)
	if errors.Is(err, sql.ErrNoRows) {
		return policyPrincipal{}, nil
	}
	if err != nil {
		return policyPrincipal{}, fmt.Errorf("read account and cutover state: %w", err)
	}
	if dormant && !previewReactivation || active != 1 {
		return policyPrincipal{}, nil
	}
	var perms map[string]map[string]map[string]struct{}
	var work []auth.WorkloadGrants
	if dormant {
		perms, work, err = auth.PreviewReactivationGrants(ctx, q, userID)
	} else {
		perms, err = auth.LoadPrimaryPerms(ctx, q, userID)
		if err == nil {
			work, err = auth.ReadWorkloadGrants(ctx, q, userID)
		}
	}
	if err != nil {
		return policyPrincipal{}, fmt.Errorf("load policy grants: %w", err)
	}
	return policyPrincipal{user: auth.User{ID: userID, Role: primary.String, Perms: perms}, work: work}, nil
}

func (s Snapshot) assignmentsFor(ctx context.Context, q db.Reader, actor policyPrincipal, change policyChange) (policyAssignments, error) {
	if actor.user.ID != s.UserID {
		return policyAssignments(s), nil
	}
	s.enabled = true
	target := s.Target
	s.PrimaryAdmin = actor.user.IsPrimaryAdmin()
	for _, key := range slices.Sorted(maps.Keys(actor.user.Perms[target.Cluster]["*"])) {
		s.addPrimaryFleetGrant(actor.user.Role, key)
	}
	identity := scope.WorkloadIdentity{Cluster: target.Cluster, RegistrationUID: target.RegistrationUID, Namespace: target.Namespace, NamespaceUID: target.NamespaceUID}
	for _, grant := range actor.work {
		if !grant.Scope.Covers(identity) {
			continue
		}
		scopeID := grant.Scope.RegistrationUID
		if grant.Scope.NamespaceUID != "" {
			scopeID += "/" + grant.Scope.NamespaceUID
		}
		for _, key := range grant.Permissions {
			if key != "*" {
				s.fleet = append(s.fleet, fleetGrant{key: key, namespaced: grant.Scope.Namespace != "*", source: Source{Kind: "scoped-fleet", ID: key, Role: grant.Role, Scope: scopeID}})
			}
		}
		if err := s.readRoles(ctx, q, Source{Kind: "inherited-role", ID: grant.Role, Scope: scopeID}, change.batch,
			`SELECT r.id,r.grants,r.template_identity FROM workload_role_inheritance i
			JOIN server_access_roles r ON r.id=i.server_role_id WHERE r.target_server_uid='' AND i.role_name=? ORDER BY r.id`, grant.Role); err != nil {
			return policyAssignments{}, err
		}
	}
	var err error
	if change.membership != nil {
		err = s.proposedMembership(ctx, q, *change.membership)
	} else if !change.provision {
		err = s.readMembership(ctx, q, change.batch)
	}
	if err != nil {
		return policyAssignments{}, err
	}
	if role := change.role; role != nil {
		for i, entry := range s.allows {
			if entry.source.Role == role.ID {
				s.allows[i].grants = role.Grants
			}
		}
	}
	if err := s.readBlocks(ctx, q, change.batch); err != nil {
		return policyAssignments{}, err
	}
	return policyAssignments(s), nil
}

func (a policyAssignments) qualify(ctx context.Context, q db.Reader, batch *policyBatch) (Snapshot, error) {
	s := Snapshot(a)
	if !s.enabled {
		return s, nil
	}
	var err error
	if batch != nil {
		err = s.applyTemplateBatch(batch.templates[s.Target.Template])
	} else {
		err = s.readTemplate(ctx, q)
	}
	if err != nil {
		return Snapshot{}, err
	}
	return s, nil
}

func (s *Snapshot) proposedMembership(ctx context.Context, q db.Reader, proposed DirectAssignment) error {
	source := Source{Kind: "direct-role", ID: strconv.FormatInt(s.UserID, 10), Scope: s.Target.UID}
	if len(proposed.Grants) > 0 {
		if len(proposed.RoleIDs) != 0 {
			return errors.New("choose named roles or custom permissions")
		}
		source.Kind = "direct-grant"
		for _, grant := range proposed.Grants {
			if err := sa.ValidateGrant(grant); err != nil {
				return err
			}
		}
		s.allows = append(s.allows, assignment{source, proposed.Grants})
	}
	for _, id := range proposed.RoleIDs {
		if err := s.readRoles(ctx, q, source, nil, "SELECT id,grants,template_identity FROM server_access_roles WHERE id=? AND "+db.ServerRoleOnTarget,
			id, s.Target.RegistrationUID, s.Target.NamespaceUID, s.Target.UID); err != nil {
			return err
		}
	}
	return nil
}

func decodeGrants(raw string) ([]sa.Grant, error) {
	var grants []sa.Grant
	if err := json.Unmarshal([]byte(raw), &grants); err != nil {
		return nil, fmt.Errorf("decode server grants: %w", err)
	}
	for _, g := range grants {
		if err := sa.ValidateGrant(g); err != nil {
			return nil, err
		}
	}
	return grants, nil
}
