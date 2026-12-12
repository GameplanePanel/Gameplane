package handlers

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// MountTemplateReview mounts administrator review of verified installed content.
func MountTemplateReview(r chi.Router, store *db.Store, auditor *audit.Auditor) {
	h := serverRolesHandler{store, auditor}
	const path = "/access/templates/{template}"
	r.Get(path, h.templateReview("read"))
	r.Post(path+"/preview", h.templateReview("preview"))
	r.Put(path, h.templateReview("save"))
}

type policyTarget struct {
	RegistrationUID string          `json:"registrationUid"`
	NamespaceUID    string          `json:"namespaceUid"`
	Cluster         string          `json:"cluster"`
	Namespace       string          `json:"namespace"`
	Server          string          `json:"server"`
	UID             string          `json:"uid"`
	UserID          int64           `json:"userId"`
	Suspended       bool            `json:"suspended,omitempty"`
	Decisions       []access.Change `json:"decisions"`
}

type templateInstallation struct {
	Cluster  string `json:"cluster"`
	Template string `json:"template"`
	UID      string `json:"uid"`
}

type templateMatch struct {
	Cluster   string `json:"cluster"`
	Namespace string `json:"namespace"`
	Server    string `json:"server"`
	UID       string `json:"uid"`
}

func matchingInstallations(ctx context.Context, rt *access.Runtime, identity string) ([]templateInstallation, bool) {
	out := []templateInstallation{}
	partial := false
	for _, cluster := range rt.Registry.IDs() {
		k, ok := rt.Registry.Get(cluster)
		if !ok || k.Dynamic == nil {
			partial = true
			continue
		}
		list, err := k.Dynamic.Resource(kube.GVRs["templates"]).List(ctx, metav1.ListOptions{})
		if err != nil {
			partial = true
			continue
		}
		for i := range list.Items {
			tmpl := &list.Items[i]
			// Use the same trusted source check as dispatch, even when no
			// server currently uses this installation.
			current, err := rt.InstalledTemplate(ctx, cluster, tmpl.GetName(), string(tmpl.GetUID()))
			if err != nil {
				partial = true
				continue
			}
			if current.Identity == identity {
				out = append(out, templateInstallation{cluster, tmpl.GetName(), string(tmpl.GetUID())})
			}
		}
	}
	slices.SortFunc(out, func(a, b templateInstallation) int {
		if n := strings.Compare(a.Cluster, b.Cluster); n != 0 {
			return n
		}
		return strings.Compare(a.Template, b.Template)
	})
	return out, partial
}

// policyInventory retains uncertainty for disconnected registrations and
// failed per-namespace reads, including when a role has zero current matches.
func policyInventory(ctx context.Context, rt *access.Runtime, identity string) ([]access.Server, bool) {
	partial := false
	ids := rt.Registry.IDs()
	home := rt.Registry.Management()
	if home == nil || home.Clusters() == nil {
		partial = true
	} else {
		list, err := home.Clusters().List(ctx, metav1.ListOptions{})
		if err != nil {
			partial = true
		} else {
			for _, c := range list.Items {
				if !slices.Contains(ids, c.GetName()) {
					partial = true
				}
			}
		}
	}
	var out []access.Server
	for _, cl := range ids {
		for _, ns := range scope.AllowedNamespaces {
			objs, err := rt.Registry.ListServers(ctx, cl, ns)
			if err != nil {
				partial = true
				continue
			}
			for i := range objs {
				s, err := rt.CurrentInventory(ctx, cl, ns, &objs[i])
				if err != nil {
					partial = true
					continue
				}
				if identity == "" || s.Target.Template == identity {
					out = append(out, s)
					if len(s.Target.Unverified) > 0 {
						partial = true
					}
				} else if s.Target.Template == "" {
					partial = true
				}
			}
		}
	}
	slices.SortFunc(out, func(a, b access.Server) int {
		if n := strings.Compare(a.Target.RegistrationUID, b.Target.RegistrationUID); n != 0 {
			return n
		}
		return strings.Compare(a.Target.UID, b.Target.UID)
	})
	return out, partial
}

type policySubject struct {
	id        int64
	username  string
	suspended int
}

func policySubjects(ctx context.Context, q db.Reader) ([]policySubject, error) {
	rows, err := q.QueryContext(ctx, "SELECT id,username,suspended FROM users ORDER BY id")
	if err != nil {
		return nil, fmt.Errorf("load publication subjects: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var users []policySubject
	for rows.Next() {
		var user policySubject
		if err := rows.Scan(&user.id, &user.username, &user.suspended); err != nil {
			return nil, fmt.Errorf("scan publication subject: %w", err)
		}
		users = append(users, user)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate publication subjects: %w", err)
	}
	return users, nil
}

func policyDelta(ctx context.Context, s access.Server, id int64, before, after access.Snapshot) policyTarget {
	all := access.Preview(before, after, access.PreviewRequests(before, after), s.Gates(ctx))
	return changedDecisions(s, id, all)
}

func changedDecisions(s access.Server, id int64, all []access.Change) policyTarget {
	changes := slices.DeleteFunc(all, func(c access.Change) bool { return reflect.DeepEqual(c.Before, c.After) })
	t := s.Target
	return policyTarget{RegistrationUID: t.RegistrationUID, NamespaceUID: t.NamespaceUID, Cluster: t.Cluster,
		Namespace: t.Namespace, Server: t.Name, UID: t.UID, UserID: id, Decisions: changes}
}

func (h serverRolesHandler) templateReview(mode string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if _, ok := protectedAccessWriter(w, r, h.store.DB); !ok {
			return
		}
		rt := access.RuntimeFrom(ctx)
		if rt == nil {
			http.NotFound(w, r)
			return
		}
		cl := scope.RequestedCluster(r)
		ns, err := scope.Resolve(r)
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		candidate, err := rt.ReviewCandidate(ctx, cl, ns, chi.URLParam(r, "template"), r.URL.Query().Get("server"))
		if err != nil {
			writeAccessError(w, r, err)
			return
		}
		if candidate.Identity == "" {
			writeAccessError(w, r, db.ErrAccessConflict)
			return
		}
		if mode == "read" {
			p, err := access.ReadPublication(ctx, h.store.DB, candidate.Identity)
			if err != nil {
				httperr.Write(w, r, err)
				return
			}
			writeJSON(w, map[string]any{"candidate": candidate, "policy": p})
			return
		}
		var body struct {
			access.PublicationChange
			Preview string `json:"preview,omitempty"`
		}
		if !decodeAccessRequest(w, r, &body) {
			return
		}
		servers, partial := policyInventory(ctx, rt, candidate.Identity)
		installs, unknownInstalls := matchingInstallations(ctx, rt, candidate.Identity)
		partial = partial || unknownInstalls
		// A preview only needs a stable read snapshot. Confirmation recomputes
		// the digest inside the management transaction before applying it.
		var tx *sql.Tx
		if mode == "preview" {
			opts := &sql.TxOptions{ReadOnly: true}
			if h.store.Driver == "postgres" {
				opts.Isolation = sql.LevelRepeatableRead
			}
			tx, err = h.store.DB.BeginTx(ctx, opts)
		} else {
			tx, err = h.store.BeginUserManagement(ctx)
		}
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		defer func() { _ = tx.Rollback() }()
		user, ok := protectedAccessWriter(w, r, tx)
		if !ok {
			return
		}
		var revision int64
		if err := tx.QueryRowContext(ctx, "SELECT revision FROM access_reset_state WHERE id=1 AND active=1").Scan(&revision); err != nil {
			writeAccessError(w, r, err)
			return
		}
		before, err := access.ReadPublication(ctx, tx, candidate.Identity)
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		after, err := before.Propose(candidate, body.PublicationChange, revision+1)
		if err != nil {
			writeAccessError(w, r, err)
			return
		}
		users, err := policySubjects(ctx, tx)
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		targets := []policyTarget{}
		usernames := map[int64]string{}
		observed := make([]access.Target, 0, len(servers))
		matching := make([]templateMatch, 0, len(servers))
		affected := 0
		for _, s := range servers {
			observed = append(observed, s.Target)
			matching = append(matching, templateMatch{s.Target.Cluster, s.Target.Namespace, s.Target.Name, s.Target.UID})
			beforeCount := len(targets)
			for _, person := range users {
				id := person.id
				all, err := access.PreviewPublicationImpact(ctx, tx, id, s.Target, after, s.Gates(ctx))
				if err != nil {
					httperr.Write(w, r, err)
					return
				}
				change := changedDecisions(s, id, all)
				change.Suspended = person.suspended != 0
				if len(change.Decisions) > 0 {
					targets = append(targets, change)
					usernames[id] = person.username
				}
			}
			if len(targets) != beforeCount {
				affected++
			}
		}
		token, err := policyDigest([]any{user.ID, candidate, revision, before, after, observed, installs, targets, partial, body.PublicationChange})
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		if mode == "preview" {
			writeJSON(w, map[string]any{"before": before, "after": after, "targets": targets, "partial": partial, "future": true, "preview": token,
				"installations": installs, "matchingServers": matching, "affectedServerCount": affected, "usernames": usernames})
			return
		}
		if token != body.Preview {
			writeAccessError(w, r, db.ErrAccessConflict)
			return
		}
		if err := access.SavePublication(ctx, tx, after); err != nil {
			writeAccessError(w, r, err)
			return
		}
		if err := access.SaveReviewedDepartures(ctx, tx, before, after, observed); err != nil {
			writeAccessError(w, r, err)
			return
		}
		if err := commitPolicyChange(r, tx, h.auditor, user, candidate.Identity, http.StatusNoContent, mode, token, map[string]any{
			"reviewerId": user.ID, "decision": body.PublicationChange, "before": before, "after": after,
			"installations": installs, "changes": targets, "partial": partial,
		}); err != nil {
			httperr.Write(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
