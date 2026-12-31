package handlers

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
)

// MountShareLinks wires authenticated share link operations for the server owner.
// Must be mounted inside the protected group with auth + rbac middleware.
// Ownership is verified per-request; only the server owner can manage shares.
func MountShareLinks(r chi.Router, reg *kube.Registry, store *db.Store) {
	r.Route("/servers/{name}:shares", func(r chi.Router) {
		r.Post("/", createShareHandler(reg, store))
		r.Get("/", listSharesHandler(reg, store))
	})
	mutate := mutateShareHandler(reg, store)
	r.Patch("/servers/{name}/shares/{id}", mutate)
	r.Delete("/servers/{name}/shares/{id}", mutate)
}

type createShareReq struct {
	// ExpiresIn is deprecated as of the expiresAt/neverExpires fields below and
	// stays as long as v1 of this route (docs/api-versioning.md). It carries a Go
	// duration string (e.g. "24h", "168h"); an omitted or empty value defaults
	// to 7 days, but only on this deprecated path.
	ExpiresIn *string `json:"expiresIn"`
	// ExpiresAt is an RFC3339 absolute instant computed by the client (preset
	// or custom date). Mutually exclusive with NeverExpires.
	ExpiresAt *string `json:"expiresAt"`
	// NeverExpires, when true, creates a share link with no expiry (NULL).
	// Mutually exclusive with ExpiresAt.
	NeverExpires *bool `json:"neverExpires"`
	CanStart     bool  `json:"canStart"`
}

type shareResp struct {
	ID        string  `json:"id"`
	CreatedAt string  `json:"createdAt"`
	ExpiresAt *string `json:"expiresAt"` // RFC3339 string, or null when the link never expires
	RevokedAt *string `json:"revokedAt"` // RFC3339 string, or null when the link is active
	CanStart  bool    `json:"canStart"`
	Token     string  `json:"token,omitempty"` // only in create response
}

// formatExpiresAt renders a nullable expiry as an RFC3339 string pointer, or
// nil (which marshals as JSON null) when the link never expires.
func formatExpiresAt(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.UTC().Format(time.RFC3339)
	return &s
}

// formatRevokedAt renders a nullable revocation timestamp as an RFC3339 string pointer, or
// nil (which marshals as JSON null) when the link is active.
func formatRevokedAt(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.UTC().Format(time.RFC3339)
	return &s
}

// createShareHandler stamps a new share link for the server. Only the owner can
// do this. The token is returned *once* in the response; list operations never
// include it.
func createShareHandler(reg *kube.Registry, store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		target, ok := ownedShareTarget(w, req, reg, store)
		if !ok {
			return
		}

		var body createShareReq
		if !strictJSONBody(w, req, &body, 1<<16) {
			httperr.WriteMessage(w, req, messages.New("server.bad_request", nil))
			return
		}

		// Determine the expiry to persist. Exactly one of expiresAt or
		// neverExpires:true must be present; the deprecated expiresIn field is
		// honored only when neither of those new fields is present (OD-1/OD-5/OD-7).
		hasExpiresAt := body.ExpiresAt != nil && *body.ExpiresAt != ""
		hasNeverExpires := body.NeverExpires != nil && *body.NeverExpires

		var expiresAt *time.Time
		switch {
		case hasExpiresAt && hasNeverExpires:
			httperr.WriteMessage(w, req, messages.New("server.shares.expiry_mutually_exclusive", nil))
			return
		case hasExpiresAt:
			parsed, err := time.Parse(time.RFC3339, *body.ExpiresAt)
			if err != nil {
				httperr.WriteMessage(w, req, messages.New("server.shares.invalid_expires_at", nil))
				return
			}
			parsed = parsed.UTC()
			expiresAt = &parsed
		case hasNeverExpires:
			expiresAt = nil
		case body.ExpiresIn != nil:
			// Deprecated path (kept as part of API v1): an omitted or
			// empty value defaults to 7 days, only here.
			at := time.Now().UTC().AddDate(0, 0, 7)
			if *body.ExpiresIn != "" {
				d, err := time.ParseDuration(*body.ExpiresIn)
				if err != nil {
					httperr.WriteMessage(w, req, messages.New("server.shares.invalid_expires_in", nil))
					return
				}
				at = time.Now().UTC().Add(d)
			}
			expiresAt = &at
		default:
			httperr.WriteMessage(w, req, messages.New("server.shares.expiry_required", nil))
			return
		}

		var rawToken string
		var link db.ShareLink
		err := target.mutate(req.Context(), func(ctx context.Context, tx *sql.Tx) error {
			var createErr error
			rawToken, link, createErr = db.CreateShareLinkForServerIn(ctx, tx, target.cluster, target.ns, target.name, target.uid, target.owner, body.CanStart, expiresAt)
			return createErr
		})
		if err != nil {
			switch {
			case errors.Is(err, db.ErrShareLinkExpiryInvalid):
				httperr.WriteMessage(w, req, messages.New("server.shares.expires_at_in_past", nil))
			case errors.Is(err, db.ErrShareLinkNotFound):
				httperr.WriteMessage(w, req, messages.New("server.not_found", nil))
			default:
				httperr.Write(w, req, err)
			}
			return
		}

		resp := shareResp{
			ID:        link.ID,
			CreatedAt: link.CreatedAt.UTC().Format(time.RFC3339),
			ExpiresAt: formatExpiresAt(link.ExpiresAt),
			RevokedAt: formatRevokedAt(link.RevokedAt),
			CanStart:  link.CanStart,
			Token:     rawToken, // only in create response
		}
		writeOrErr(w, req, resp, nil)
	}
}

// listSharesHandler lists the current server incarnation's share links (owner-only).
// The returned list never includes the raw token, only ID + metadata.
func listSharesHandler(reg *kube.Registry, store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		target, ok := ownedShareTarget(w, req, reg, store)
		if !ok {
			return
		}

		links, err := store.ListShareLinks(req.Context(), target.cluster, target.ns, target.name)
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		if !target.current(req.Context()) {
			httperr.WriteMessage(w, req, messages.New("server.not_found", nil))
			return
		}

		// Convert to response format, excluding tokens.
		resps := make([]shareResp, 0, len(links))
		for _, link := range links {
			if link.CreatedBy != target.owner || serverReplacedSinceLink(target.server, link) {
				continue
			}
			resps = append(resps, shareResp{
				ID:        link.ID,
				CreatedAt: link.CreatedAt.UTC().Format(time.RFC3339),
				ExpiresAt: formatExpiresAt(link.ExpiresAt),
				RevokedAt: formatRevokedAt(link.RevokedAt),
				CanStart:  link.CanStart,
				// Token deliberately omitted in list response
			})
		}
		writeOrErr(w, req, resps, nil)
	}
}

// mutateShareHandler changes a link's wake permission or revokes the link.
// Both operations require the current owner of the server in the request.
func mutateShareHandler(reg *kube.Registry, store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		target, ok := ownedShareTarget(w, req, reg, store)
		if !ok {
			return
		}

		id := chi.URLParam(req, "id")
		var body struct {
			CanStart *bool `json:"canStart"`
		}
		if req.Method == http.MethodPatch && (!strictJSONBody(w, req, &body, 1<<16) || body.CanStart == nil) {
			httperr.WriteMessage(w, req, messages.New("server.bad_request", nil))
			return
		}
		err := target.mutate(req.Context(), func(ctx context.Context, tx *sql.Tx) error {
			if !target.issued(ctx, tx, id) {
				return db.ErrShareLinkNotFound
			}
			if req.Method == http.MethodPatch {
				return store.SetShareLinkCanStartIn(ctx, tx, target.cluster, target.ns, target.name, id, target.uid, target.created, *body.CanStart)
			}
			return store.RevokeServerShareIn(ctx, tx, target.cluster, target.ns, target.name, id, target.uid, target.created)
		})
		if err != nil {
			if errors.Is(err, db.ErrShareLinkNotFound) {
				httperr.WriteMessage(w, req, messages.New("server.not_found", nil))
				return
			}
			httperr.Write(w, req, err)
			return
		}

		w.WriteHeader(http.StatusNoContent)
	}
}

// isServerOwner checks if a user is the owner of a GameServer by examining the
// gameplane.local/owner-id annotation. This duplicates logic from rbac.ownershipRole
// to avoid circular imports; it only checks ownership, not collaborator status.
func isServerOwner(obj *unstructured.Unstructured, userID int64) bool {
	ann := obj.GetAnnotations()
	if ann == nil {
		return false
	}
	ownerIDStr := ann["gameplane.local/owner-id"]
	if ownerIDStr == "" {
		return false
	}
	ownerID, err := strconv.ParseInt(ownerIDStr, 10, 64)
	if err != nil {
		return false
	}
	return ownerID == userID
}
