package handlers

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// namespacesResponse is the JSON body of GET /namespaces.
type namespacesResponse struct {
	Namespaces []string `json:"namespaces"`
}

// MountNamespaces lists namespaces where a caller may read GameServers.
// Fleet readers can list an empty namespace. Assigned-server and
// inventory-only readers need at least one visible server.
func MountNamespaces(r chi.Router, reg *kube.Registry) {
	r.Get("/namespaces", listNamespacesHandler(reg))
}

// Resolve every candidate before the final SQL checks. A slow scan of a
// second namespace must not preserve a withdrawn grant from the first.
func visibleNamespaces(ctx context.Context, rt *access.Runtime, u *auth.User, cl, perm string) []string {
	allowed := make([]string, 0, len(scope.AllowedNamespaces))
	pin := rt.Registry.PinWorkloadClient(cl)
	k := pin.Client()
	if !workloadClientReady(k) {
		return allowed
	}
	// Scope roles and visible servers both admit a namespace. Avoid a server
	// scan when the current fleet role already admits an empty collection.
	var reads []*collectionRead
	direct := make(map[*collectionRead]access.Target)
	for _, ns := range scope.AllowedNamespaces {
		read := beginCollection(ctx, rt, k, cl, ns)
		if read == nil {
			continue
		}
		if u.Can(perm, rbac.Namespaced(perm), cl, ns) {
			if current, ok := read.current(ctx); ok && current.Can(perm, rbac.Namespaced(perm), cl, ns) {
				reads = append(reads, read)
				continue
			}
		}
		target := rt.DiscoveryTarget(ctx, u.ID, cl, ns)
		if target.UID != "" && targetScope(target) == read.id {
			direct[read] = target
			reads = append(reads, read)
		}
	}
	for i, read := range reads {
		if target, ok := direct[read]; ok {
			live, current := currentDiscoveryTarget(ctx, rt, target)
			if !current {
				reads[i] = nil
				continue
			}
			read.allow = func(ctx context.Context, _ scopeActor, q db.Reader) bool {
				s, err := access.LoadIn(ctx, q, u.ID, live)
				view := access.Request{Action: "server.view", Operation: access.Projection("server.view")}
				return err == nil && s.Decide(view, access.Server{Target: live}.Gates(ctx)).Status == access.Permitted
			}
		}
	}
	actors := currentCollections(ctx, reads)
	for _, read := range reads {
		current := actors[read]
		if current != nil && (direct[read].UID != "" || current.Can(perm, rbac.Namespaced(perm), cl, read.id.Namespace)) {
			allowed = append(allowed, read.id.Namespace)
		}
	}
	if !pin.Current(rt.Registry, cl) {
		return []string{}
	}
	return allowed
}

func listNamespacesHandler(reg *kube.Registry) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		rt := access.RuntimeFrom(req.Context())
		if auth.UserFromContext(req.Context()) == nil {
			httperr.WriteMessage(w, req, messages.New("server.common.unauthenticated", nil))
			return
		}
		if !accessRuntimeReady(rt) {
			accountDenied(w, req)
			return
		}
		if !collectionAuthorized(w, req, reg, rt.Store) {
			return
		}
		cl := scope.RequestedCluster(req)
		if !dnsLabelRE.MatchString(cl) {
			httperr.Write(w, req, scope.ErrForbiddenCluster)
			return
		}
		u := auth.UserFromContext(req.Context())
		if _, found := reg.Get(cl); !found && u.CanDiscoverCluster(cl) {
			httperr.Write(w, req, scope.ErrForbiddenCluster)
			return
		}
		perm, ok := rbac.ReadPermission("servers")
		if !ok {
			// No rule covers GET /servers: nothing is readable anywhere.
			writeJSON(w, namespacesResponse{Namespaces: []string{}})
			return
		}
		allowed := visibleNamespaces(req.Context(), rt, u, cl, perm)
		if !collectionAuthorized(w, req, reg, rt.Store) {
			return
		}
		if _, isToken := auth.MCPTokenFromContext(req.Context()); isToken && len(allowed) == 0 && !u.CanDiscoverCluster(cl) {
			httperr.WriteMessage(w, req, messages.New("server.cluster_forbidden", nil))
			return
		}
		writeJSON(w, namespacesResponse{Namespaces: allowed})
	}
}
