package handlers

import (
	"database/sql"
	"fmt"
	"net/http"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/reset"
)

// policyReview keeps the server x subject comparison in a read-only snapshot.
// Confirmation reacquires current authority and checks every input before
// writing, without doing Kubernetes I/O under either SQL transaction.
type policyReview struct {
	reader    *sql.Tx
	user      *auth.User
	revision  int64
	version   string
	inventory string
}

func (h serverRolesHandler) beginPolicyReview(w http.ResponseWriter, r *http.Request, servers []access.Server) (*policyReview, bool) {
	ctx := r.Context()
	inventory, err := access.ReviewInventory(servers)
	if err != nil {
		writeAccessError(w, r, err)
		return nil, false
	}
	opts := &sql.TxOptions{ReadOnly: true}
	if h.store.Driver == "postgres" {
		opts.Isolation = sql.LevelRepeatableRead
	}
	reader, err := h.store.DB.BeginTx(ctx, opts)
	if err != nil {
		httperr.Write(w, r, fmt.Errorf("begin policy review snapshot: %w", err))
		return nil, false
	}
	review := &policyReview{reader: reader, inventory: inventory}
	user, ok := protectedAccessWriter(w, r, reader)
	if !ok {
		_ = reader.Rollback()
		return nil, false
	}
	review.user = user
	if err := reader.QueryRowContext(ctx, "SELECT revision FROM access_reset_state WHERE id=1 AND active=1").Scan(&review.revision); err != nil {
		_ = reader.Rollback()
		writeAccessError(w, r, fmt.Errorf("read policy review revision: %w", err))
		return nil, false
	}
	review.version, err = reset.AuthorizationVersion(ctx, reader)
	if err != nil {
		_ = reader.Rollback()
		httperr.Write(w, r, err)
		return nil, false
	}
	return review, true
}

func (p *policyReview) digest(impact ...any) (string, error) {
	return policyDigest([]any{p.user.ID, p.version, p.inventory, impact})
}

func (h serverRolesHandler) confirmPolicyReview(w http.ResponseWriter, r *http.Request, p *policyReview, refresh func() ([]access.Server, bool)) (*sql.Tx, bool) {
	if err := p.reader.Commit(); err != nil {
		httperr.Write(w, r, fmt.Errorf("finish policy review snapshot: %w", err))
		return nil, false
	}
	servers, ok := refresh()
	version, err := access.ReviewInventory(servers)
	if err != nil {
		writeAccessError(w, r, err)
		return nil, false
	}
	if !ok || version != p.inventory {
		writeAccessError(w, r, db.ErrAccessConflict)
		return nil, false
	}
	ctx := r.Context()
	tx, err := h.store.BeginUserManagement(ctx)
	if err != nil {
		httperr.Write(w, r, fmt.Errorf("begin policy confirmation: %w", err))
		return nil, false
	}
	if _, ok := protectedAccessWriter(w, r, tx); !ok {
		_ = tx.Rollback()
		return nil, false
	}
	current, err := reset.AuthorizationVersion(ctx, tx)
	if err != nil {
		_ = tx.Rollback()
		httperr.Write(w, r, err)
		return nil, false
	}
	if current != p.version {
		_ = tx.Rollback()
		writeAccessError(w, r, db.ErrAccessConflict)
		return nil, false
	}
	return tx, true
}
