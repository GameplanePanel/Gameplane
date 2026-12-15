package handlers

import (
	"context"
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
	PendingSetup    bool            `json:"pendingSetup,omitempty"`
	Decisions       []access.Change `json:"decisions"`
}

func (t policyTarget) activePermissionChange() bool {
	return !t.Suspended && !t.PendingSetup && slices.ContainsFunc(t.Decisions, func(c access.Change) bool {
		return (c.Before.Status == access.Permitted) != (c.After.Status == access.Permitted)
	})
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
	pending   bool
}

func policySubjects(ctx context.Context, q db.Reader) ([]policySubject, error) {
	rows, err := q.QueryContext(ctx, `SELECT u.id,u.username,u.suspended,
		EXISTS(SELECT 1 FROM member_account_invitations i WHERE i.user_id=u.id)
		FROM users u ORDER BY u.id`)
	if err != nil {
		return nil, fmt.Errorf("load policy subjects: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var users []policySubject
	for rows.Next() {
		var user policySubject
		if err := rows.Scan(&user.id, &user.username, &user.suspended, &user.pending); err != nil {
			return nil, fmt.Errorf("scan policy subject: %w", err)
		}
		users = append(users, user)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate policy subjects: %w", err)
	}
	return users, nil
}

func policySubjectsByID(ctx context.Context, q db.Reader) (map[int64]policySubject, error) {
	users, err := policySubjects(ctx, q)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]policySubject, len(users))
	for _, person := range users {
		out[person.id] = person
	}
	return out, nil
}

func (p policySubject) target(s access.Server, changes []access.Change) policyTarget {
	out := changedDecisions(s, p.id, changes)
	out.Suspended, out.PendingSetup = p.suspended != 0, p.pending
	return out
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
		review, ok := h.beginPolicyReview(w, r, servers)
		if !ok {
			return
		}
		defer func() { _ = review.reader.Rollback() }()
		before, err := access.ReadPublication(ctx, review.reader, candidate.Identity)
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		after, err := before.Propose(candidate, body.PublicationChange, review.revision+1)
		if err != nil {
			writeAccessError(w, r, err)
			return
		}
		users, err := policySubjects(ctx, review.reader)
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
			activeChange := false
			for _, person := range users {
				id := person.id
				all, err := access.PreviewPublicationImpact(ctx, review.reader, id, s.Target, after, s.Gates(ctx))
				if err != nil {
					httperr.Write(w, r, err)
					return
				}
				change := person.target(s, all)
				if len(change.Decisions) > 0 {
					targets = append(targets, change)
					usernames[id] = person.username
					activeChange = activeChange || change.activePermissionChange()
				}
			}
			if activeChange {
				affected++
			}
		}
		token, err := review.digest(candidate, before, after, installs, targets, partial, unknownInstalls, body.PublicationChange)
		if err != nil {
			httperr.Write(w, r, err)
			return
		}
		if mode == "preview" {
			writeJSON(w, map[string]any{"before": before, "after": after, "targets": targets, "partial": partial || unknownInstalls, "future": true, "preview": token,
				"installations": installs, "matchingServers": matching, "affectedServerCount": affected, "usernames": usernames})
			return
		}
		if token != body.Preview {
			writeAccessError(w, r, db.ErrAccessConflict)
			return
		}
		tx, ok := h.confirmPolicyReview(w, r, review, func() ([]access.Server, bool) {
			live, incomplete := policyInventory(ctx, rt, candidate.Identity)
			current, unknown := matchingInstallations(ctx, rt, candidate.Identity)
			selected, err := rt.ReviewCandidate(ctx, cl, ns, chi.URLParam(r, "template"), r.URL.Query().Get("server"))
			return live, err == nil && reflect.DeepEqual(selected, candidate) && slices.Equal(current, installs) &&
				incomplete == partial && unknown == unknownInstalls
		})
		if !ok {
			return
		}
		defer func() { _ = tx.Rollback() }()
		if err := access.SavePublication(ctx, tx, after); err != nil {
			writeAccessError(w, r, err)
			return
		}
		if err := access.SaveReviewedDepartures(ctx, tx, before, after, observed); err != nil {
			writeAccessError(w, r, err)
			return
		}
		if err := commitPolicyChange(r, tx, h.auditor, review.user, candidate.Identity, http.StatusNoContent, mode, token, map[string]any{
			"reviewerId": review.user.ID, "decision": body.PublicationChange, "before": before, "after": after,
			"installations": installs, "changes": targets, "partial": partial || unknownInstalls,
		}); err != nil {
			httperr.Write(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
