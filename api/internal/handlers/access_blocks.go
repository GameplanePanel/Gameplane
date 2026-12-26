package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// MountAccessBlocks mounts server and namespace exceptions and their recovery path.
func MountAccessBlocks(r chi.Router, store *db.Store, auditor *audit.Auditor) {
	h := serverRolesHandler{store, auditor}
	r.Get("/access/blocks", h.listBlocks)
	r.Post("/access/blocks/{id}/preview", h.blockChange(true))
	r.Put("/access/blocks/{id}", h.blockChange(false))
}

type blockProjection struct {
	access.BlockRule
	Editable   bool `json:"editable"`
	Rebindable bool `json:"rebindable"`
}

type blockGeneration struct{ registration, namespace, server string }

func generationOf(b *access.BlockRule) blockGeneration {
	return blockGeneration{b.RegistrationUID, b.NamespaceUID, b.ServerUID}
}

func (g blockGeneration) matchesProvided(live blockGeneration) bool {
	return (g.registration == "" || g.registration == live.registration) &&
		(g.namespace == "" || g.namespace == live.namespace) && (g.server == "" || g.server == live.server)
}

// Verify a target once per list. Failure to reach the workload leaves both
// actions disabled, while a primary administrator can still remove the rule.
func (h serverRolesHandler) listBlocks(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if _, ok := protectedAccessWriter(w, r, h.store.DB); !ok {
		return
	}
	rules, err := access.Blocks(ctx, h.store.DB)
	if err != nil {
		httperr.Write(w, r, err)
		return
	}
	rt := access.RuntimeFrom(ctx)
	type targetName struct{ cluster, namespace, server string }
	verified := make(map[targetName]blockGeneration)
	out := make([]blockProjection, 0, len(rules))
	for _, b := range rules {
		key := targetName{b.Cluster, b.Namespace, b.Server}
		current, seen := verified[key]
		if !seen {
			identity, server, err := resolveBlockTarget(ctx, rt, &b)
			if err == nil {
				current = blockGeneration{identity.RegistrationUID, identity.NamespaceUID, server.Target.UID}
			}
			verified[key] = current
		}
		row := blockProjection{BlockRule: b}
		if current.registration != "" && current.namespace != "" && (b.Server == "" || current.server != "") {
			row.Editable = current == generationOf(&b)
			row.Rebindable = !row.Editable
		}
		out = append(out, row)
	}
	if _, ok := protectedAccessWriter(w, r, h.store.DB); !ok {
		return
	}
	writeJSON(w, out)
}

type blockRequest struct {
	Operation string            `json:"operation"`
	Rule      *access.BlockRule `json:"rule,omitempty"`
	Preview   string            `json:"preview,omitempty"`
}
type blockImpact struct {
	Before  *access.BlockRule `json:"before"`
	After   *access.BlockRule `json:"after"`
	Targets []policyTarget    `json:"targets"`
	Partial bool              `json:"partial"`
	Future  bool              `json:"future"`
}

func (h serverRolesHandler) blockChange(previewOnly bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if _, ok := protectedAccessWriter(w, r, h.store.DB); !ok {
			return
		}
		var body blockRequest
		if !decodeAccessRequest(w, r, &body) {
			return
		}
		rt := access.RuntimeFrom(ctx)
		if rt == nil {
			http.NotFound(w, r)
			return
		}
		id := chi.URLParam(r, "id")
		if id == "" || len(id) > 128 || (body.Operation == "remove") != (body.Rule == nil) {
			writeAccessError(w, r, db.ErrAccessChange)
			return
		}
		rules, err := access.Blocks(ctx, h.store.DB)
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		before := findBlock(rules, id)
		switch body.Operation {
		case "create":
			if before != nil {
				writeAccessError(w, r, db.ErrAccessConflict)
				return
			}
		case "edit", "remove", "rebind":
			if before == nil {
				http.NotFound(w, r)
				return
			}
		default:
			writeAccessError(w, r, db.ErrAccessChange)
			return
		}
		impact := blockImpact{Before: before, After: body.Rule, Targets: []policyTarget{}}
		target := body.Rule
		if target == nil {
			target = before
		}
		if before != nil && body.Rule != nil && (before.Cluster != target.Cluster || before.Namespace != target.Namespace || before.Server != target.Server) {
			writeAccessError(w, r, db.ErrAccessChange)
			return
		}
		if body.Rule != nil {
			b := body.Rule
			if b.ID != "" && b.ID != id || (b.SubjectUser > 0) == (b.SubjectRole != "") || b.SubjectUser < 0 || b.Namespace == "*" || b.Namespace == "" {
				writeAccessError(w, r, db.ErrAccessChange)
				return
			}
			if err := sa.ValidateGrant(sa.Grant{Action: b.Action, Selectors: b.Selectors}); err != nil {
				writeAccessError(w, r, db.ErrAccessChange)
				return
			}
			b.ID = id
		}
		expected := generationOf(target)
		servers, partial, err := blockInventory(ctx, rt, target, body.Rule != nil)
		if err != nil {
			writeAccessError(w, r, err)
			return
		}
		impact.Partial = partial
		impact.Future = target.Server == ""
		live := generationOf(target)
		// An older client may return the original identity on rebind. Do not
		// accept a mixture of fields from different generations.
		if !expected.matchesProvided(live) && (body.Operation != "rebind" || !expected.matchesProvided(generationOf(before))) ||
			body.Operation == "edit" && generationOf(before) != live {
			writeAccessError(w, r, db.ErrAccessConflict)
			return
		}
		review, ok := h.beginPolicyReview(w, r, servers)
		if !ok {
			return
		}
		defer func() { _ = review.reader.Rollback() }()
		current, err := access.Blocks(ctx, review.reader)
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		if !reflect.DeepEqual(before, findBlock(current, id)) {
			writeAccessError(w, r, db.ErrAccessConflict)
			return
		}
		if body.Rule != nil {
			var n int
			if target.SubjectUser > 0 {
				err = review.reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM users WHERE id=?", target.SubjectUser).Scan(&n)
			} else {
				err = review.reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM server_access_roles WHERE id=? AND "+db.ServerRoleOnTarget,
					target.SubjectRole, target.RegistrationUID, target.NamespaceUID, target.ServerUID).Scan(&n)
			}
			if err != nil {
				httperr.Write(w, r, fmt.Errorf("check Block subject: %w", err))
				return
			}
			if n != 1 {
				writeAccessError(w, r, db.ErrAccessChange)
				return
			}
		}
		subjects, err := blockSubjects(ctx, review.reader, before, body.Rule)
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		people, err := policySubjectsByID(ctx, review.reader)
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		for _, server := range servers {
			for _, subject := range subjects {
				person, ok := people[subject]
				if !ok {
					continue
				}
				all, err := access.PreviewBlockImpact(ctx, review.reader, subject, server.Target, id, body.Rule, server.Gates(ctx))
				if err != nil {
					httperr.Write(w, r, err)
					return
				}
				if affected := person.target(server, all); len(affected.Decisions) > 0 {
					impact.Targets = append(impact.Targets, affected)
				}
			}
		}
		token, err := review.digest(body.Operation, impact)
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		if previewOnly {
			writeJSON(w, map[string]any{"impact": impact, "preview": token})
			return
		}
		if token != body.Preview {
			writeAccessError(w, r, db.ErrAccessConflict)
			return
		}
		tx, ok := h.confirmPolicyReview(w, r, review, func() ([]access.Server, bool) {
			current := *target
			live, incomplete, err := blockInventory(ctx, rt, &current, body.Rule != nil)
			return live, err == nil && incomplete == partial && reflect.DeepEqual(current, *target)
		})
		if !ok {
			return
		}
		defer func() { _ = tx.Rollback() }()
		if err := saveBlock(ctx, tx, id, body.Rule); err != nil {
			httperr.Write(w, r, err)
			return
		}
		if err := commitPolicyChange(r, tx, h.auditor, review.user, id, http.StatusNoContent, body.Operation, token,
			map[string]any{"impact": impact}); err != nil {
			httperr.Write(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func findBlock(rules []access.BlockRule, id string) *access.BlockRule {
	for i := range rules {
		if rules[i].ID == id {
			return &rules[i]
		}
	}
	return nil
}

func resolveBlockTarget(ctx context.Context, rt *access.Runtime, b *access.BlockRule) (scope.WorkloadIdentity, access.Server, error) {
	if rt == nil || rt.Registry == nil || b.Namespace == "*" || b.Namespace == "" {
		return scope.WorkloadIdentity{}, access.Server{}, db.ErrAccessConflict
	}
	if b.Server != "" {
		s, err := rt.Resolve(ctx, b.Cluster, b.Namespace, b.Server)
		if err != nil {
			return scope.WorkloadIdentity{}, access.Server{}, db.ErrAccessConflict
		}
		return scope.WorkloadIdentity{Cluster: b.Cluster, Namespace: b.Namespace,
			RegistrationUID: s.Target.RegistrationUID, NamespaceUID: s.Target.NamespaceUID}, s, nil
	}
	id, err := rt.Registry.ResolveWorkloadScope(ctx, b.Cluster, b.Namespace)
	return id, access.Server{}, err
}

func blockInventory(ctx context.Context, rt *access.Runtime, b *access.BlockRule, verify bool) ([]access.Server, bool, error) {
	id, server, err := resolveBlockTarget(ctx, rt, b)
	if err != nil {
		if !verify {
			return nil, true, nil
		}
		return nil, false, db.ErrAccessConflict
	}
	if verify {
		b.RegistrationUID, b.NamespaceUID, b.ServerUID = id.RegistrationUID, id.NamespaceUID, server.Target.UID
	}
	if b.Server != "" {
		return []access.Server{server}, false, nil
	}
	items, err := rt.Registry.ListServers(ctx, b.Cluster, b.Namespace)
	if err != nil {
		// The scope identity was verified above. An offline workload leaves
		// the preview explicitly partial and cannot contribute target counts.
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
	}
	out := []access.Server{}
	partial := err != nil
	for i := range items {
		s, err := rt.CurrentInventory(ctx, b.Cluster, b.Namespace, &items[i])
		if err != nil || s.Target.RegistrationUID != id.RegistrationUID || s.Target.NamespaceUID != id.NamespaceUID {
			partial = true
			continue
		}
		out = append(out, s)
	}
	slices.SortFunc(out, func(x, y access.Server) int { return strings.Compare(x.Target.UID, y.Target.UID) })
	return out, partial, nil
}

func blockSubjects(ctx context.Context, tx *sql.Tx, rules ...*access.BlockRule) ([]int64, error) {
	var ids []int64
	for _, b := range rules {
		if b == nil {
			continue
		}
		if b.SubjectUser > 0 {
			ids = append(ids, b.SubjectUser)
			continue
		}
		rows, err := tx.QueryContext(ctx, `SELECT user_id FROM server_access_member_roles WHERE role_id=?
			UNION SELECT b.user_id FROM user_role_bindings b JOIN workload_role_inheritance i ON b.role_name=i.role_name
			WHERE i.server_role_id=? AND b.binding_kind='workload'`, b.SubjectRole, b.SubjectRole)
		if err != nil {
			return nil, fmt.Errorf("load Block subjects: %w", err)
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("scan Block subject: %w", err)
			}
			ids = append(ids, id)
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return nil, fmt.Errorf("iterate Block subjects: %w", err)
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids), nil
}

func saveBlock(ctx context.Context, tx *sql.Tx, id string, b *access.BlockRule) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM access_blocks WHERE id=?", id); err != nil {
		return fmt.Errorf("replace access Block: %w", err)
	}
	if b != nil {
		selectors, err := json.Marshal(b.Selectors)
		if err != nil {
			return fmt.Errorf("encode Block selectors: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO access_blocks(id,subject_user,subject_role,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
			VALUES (?,NULLIF(?,0),NULLIF(?,''),?,?,?,?,?,?,?,?)`, id, b.SubjectUser, b.SubjectRole, b.Cluster, b.RegistrationUID, b.Namespace, b.NamespaceUID, b.Server, b.ServerUID, b.Action, string(selectors)); err != nil {
			return fmt.Errorf("store access Block: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE access_reset_state SET revision=revision+1 WHERE id=1"); err != nil {
		return fmt.Errorf("advance Block revision: %w", err)
	}
	return nil
}
