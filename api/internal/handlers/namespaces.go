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
	type candidate struct {
		ns     string
		direct access.Target
	}
	var candidates []candidate
	for _, ns := range scope.AllowedNamespaces {
		if u.Can(perm, rbac.Namespaced(perm), cl, ns) {
			current, err := currentWorkloadActor(ctx, rt, k, cl, ns)
			if err == nil && current.Can(perm, rbac.Namespaced(perm), cl, ns) {
				candidates = append(candidates, candidate{ns: ns})
				continue
			}
		}
		if target := rt.DiscoveryTarget(ctx, u.ID, cl, ns); target.UID != "" {
			candidates = append(candidates, candidate{ns: ns, direct: target})
		}
	}
	for _, row := range candidates {
		if row.direct.UID != "" {
			live, ok := currentDiscoveryTarget(ctx, rt, row.direct)
			if !ok {
				continue
			}
			row.direct = live
		}
		check := workloadReadCheck{verify: func(id scope.WorkloadIdentity, q db.Reader) error {
			if row.direct.UID == "" {
				return nil
			}
			if targetScope(row.direct) != id {
				return errScopeChanged
			}
			s, err := access.LoadIn(ctx, q, u.ID, row.direct)
			view := access.Request{Action: "server.view", Operation: access.Projection("server.view")}
			if err != nil || s.Decide(view, access.Server{Target: row.direct}.Gates(ctx)).Status != access.Permitted {
				return errScopeDenied
			}
			return nil
		}}
		current, err := currentWorkloadRead(ctx, rt, k, cl, row.ns, check)
		if err == nil && (row.direct.UID != "" || current.Can(perm, rbac.Namespaced(perm), cl, row.ns)) {
			allowed = append(allowed, row.ns)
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
		cl, err := scope.ResolveCluster(req, reg)
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		u := auth.UserFromContext(req.Context())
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
