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
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// MountAccessBlocks mounts server and namespace exceptions and their recovery path.
func MountAccessBlocks(r chi.Router, store *db.Store, auditor *audit.Auditor) {
	h := serverRolesHandler{store, auditor}
	r.Get("/access/blocks", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := protectedAccessWriter(w, r, store.DB); !ok {
			return
		}
		rules, err := access.Blocks(r.Context(), store.DB)
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		writeJSON(w, rules)
	})
	r.Post("/access/blocks/{id}/preview", h.blockChange(true))
	r.Put("/access/blocks/{id}", h.blockChange(false))
}

type blockRequest struct {
	Operation string            `json:"operation"`
	Rule      *access.BlockRule `json:"rule,omitempty"`
	Preview   string            `json:"preview,omitempty"`
}
type blockImpact struct {
	Before  *access.BlockRule   `json:"before"`
	After   *access.BlockRule   `json:"after"`
	Targets []blockTargetImpact `json:"targets"`
	Partial bool                `json:"partial"`
	Future  bool                `json:"future"`
}
type blockTargetImpact struct {
	UID    string          `json:"uid"`
	UserID int64           `json:"userId"`
	Change []access.Change `json:"decisions"`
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
		impact := blockImpact{Before: before, After: body.Rule, Targets: []blockTargetImpact{}}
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
			if (b.SubjectUser > 0) == (b.SubjectRole != "") || b.SubjectUser < 0 || b.Namespace == "*" || b.Namespace == "" {
				writeAccessError(w, r, db.ErrAccessChange)
				return
			}
			if err := sa.ValidateGrant(sa.Grant{Action: b.Action, Selectors: b.Selectors}); err != nil {
				writeAccessError(w, r, db.ErrAccessChange)
				return
			}
			b.ID = id
		}
		servers, partial, err := blockInventory(ctx, rt, target, body.Rule != nil)
		if err != nil {
			writeAccessError(w, r, err)
			return
		}
		impact.Partial = partial
		impact.Future = target.Server == ""
		if before != nil && body.Rule != nil && body.Operation != "rebind" && (before.RegistrationUID != target.RegistrationUID || before.NamespaceUID != target.NamespaceUID || before.ServerUID != target.ServerUID) {
			writeAccessError(w, r, db.ErrAccessConflict)
			return
		}
		tx, err := h.store.BeginUserManagement(ctx)
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		defer func() { _ = tx.Rollback() }()
		user, ok := protectedAccessWriter(w, r, tx)
		if !ok {
			return
		}
		current, err := access.Blocks(ctx, tx)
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
				err = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM users WHERE id=?", target.SubjectUser).Scan(&n)
			} else {
				err = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM server_access_roles WHERE id=?", target.SubjectRole).Scan(&n)
			}
			if err != nil {
				httperr.Write(w, r, err)
				return
			}
			if n != 1 {
				writeAccessError(w, r, db.ErrAccessChange)
				return
			}
		}
		subjects, err := blockSubjects(ctx, tx, before, body.Rule)
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		for _, server := range servers {
			for _, subject := range subjects {
				old, err := access.LoadIn(ctx, tx, subject, server.Target)
				if err != nil {
					httperr.Write(w, r, err)
					return
				}
				next := old.WithBlock(id, body.Rule)
				requests := access.PreviewRequests(old, next)
				for _, b := range []*access.BlockRule{before, body.Rule} {
					if b != nil {
						for _, sel := range b.Selectors {
							if sel.Mode == "subtree" {
								sel.Mode = "exact"
							}
							requests = append(requests, access.Request{Action: b.Action, Selector: sel, Operation: access.Projection(b.Action)})
						}
					}
				}
				var affected []access.Change
				for _, change := range access.Preview(old, next, requests, server.Gates(ctx)) {
					if !reflect.DeepEqual(change.Before, change.After) {
						affected = append(affected, change)
					}
				}
				if len(affected) > 0 {
					impact.Targets = append(impact.Targets, blockTargetImpact{server.Target.UID, subject, affected})
				}
			}
		}
		var rev int64
		if err := tx.QueryRowContext(ctx, "SELECT revision FROM access_reset_state WHERE id=1 AND active=1").Scan(&rev); err != nil {
			writeAccessError(w, r, err)
			return
		}
		token, err := policyDigest([]any{user.ID, rev, body.Operation, impact})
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
		if err := saveBlock(ctx, tx, id, body.Rule); err != nil {
			httperr.Write(w, r, err)
			return
		}
		delta, err := json.Marshal([]*access.BlockRule{before, body.Rule})
		if err == nil {
			err = h.auditor.AppendChangeTx(ctx, tx, audit.Event{Actor: user.Username, Method: r.Method, Path: r.URL.Path, Target: id, Status: http.StatusNoContent, Reason: string(delta)})
		}
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		if err := tx.Commit(); err != nil {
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

func blockInventory(ctx context.Context, rt *access.Runtime, b *access.BlockRule, verify bool) ([]access.Server, bool, error) {
	if b.Server != "" {
		s, err := rt.Resolve(ctx, b.Cluster, b.Namespace, b.Server)
		if err != nil {
			if !verify {
				return nil, true, nil
			}
			return nil, false, db.ErrAccessConflict
		}
		if verify {
			b.RegistrationUID, b.NamespaceUID, b.ServerUID = s.Target.RegistrationUID, s.Target.NamespaceUID, s.Target.UID
		}
		return []access.Server{s}, false, nil
	}
	scope, err := rt.Registry.ResolveWorkloadScope(ctx, b.Cluster, b.Namespace)
	if err != nil {
		if !verify {
			return nil, true, nil
		}
		return nil, false, db.ErrAccessConflict
	}
	if verify {
		b.RegistrationUID, b.NamespaceUID, b.ServerUID = scope.RegistrationUID, scope.NamespaceUID, ""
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
		s, err := rt.Inspect(ctx, b.Cluster, b.Namespace, &items[i])
		if err != nil {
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
			return nil, err
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return nil, err
			}
			ids = append(ids, id)
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return nil, err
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
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO access_blocks(id,subject_user,subject_role,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
			VALUES (?,NULLIF(?,0),NULLIF(?,''),?,?,?,?,?,?,?,?)`, id, b.SubjectUser, b.SubjectRole, b.Cluster, b.RegistrationUID, b.Namespace, b.NamespaceUID, b.Server, b.ServerUID, b.Action, string(selectors)); err != nil {
			return fmt.Errorf("store access Block: %w", err)
		}
	}
	_, err := tx.ExecContext(ctx, "UPDATE access_reset_state SET revision=revision+1 WHERE id=1")
	return err
}
