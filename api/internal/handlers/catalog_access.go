package handlers

import (
	"context"
	"net/http"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// Template and module catalogs are cluster scoped. Bind the selected client
// and registration before reading a request body or any catalog object.
type catalogReadKey struct{}

type catalogBinding struct {
	read   *collectionRead
	store  *db.Store
	caller *auth.User
}

func catalogAccess(reg *kube.Registry, store *db.Store, selected *kube.Client) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			ctx := req.Context()
			rt := access.RuntimeFrom(ctx)
			if !scope.ValidTargetQuery(req) || !accessRuntimeReady(rt) || reg != nil && rt.Registry != reg ||
				store != nil && rt.Store != store || !templateCatalogPath(req) && selected == nil {
				accountDenied(w, req)
				return
			}
			if !collectionAuthorized(w, req, rt.Registry, rt.Store) {
				return
			}
			k := selected
			if k == nil {
				var ok bool
				k, ok = resolveAccessCluster(w, req, rt.Registry)
				if !ok {
					return
				}
			}
			cl := scope.RequestedCluster(req)
			if current, ok := rt.Registry.Get(cl); !ok || current != k {
				accountDenied(w, req)
				return
			}
			binding := catalogBinding{read: beginCollection(ctx, rt, k, cl, "*"), store: rt.Store, caller: auth.UserFromContext(ctx)}
			req = req.WithContext(context.WithValue(ctx, catalogReadKey{}, binding))
			if currentCatalogUser(req, k) == nil {
				accountDenied(w, req)
				return
			}
			next.ServeHTTP(w, req)
		})
	}
}

func templateCatalogPath(req *http.Request) bool {
	segment, _, _ := strings.Cut(strings.TrimPrefix(req.URL.Path, "/"), "/")
	return segment == "templates"
}

// Recheck the exact request after slow lookups. The actor is the intersection
// of the admitted and current grants. A replacement registration with the
// same cluster name cannot inherit the in-flight request.
func currentCatalogUser(req *http.Request, k *kube.Client) *auth.User {
	ctx := req.Context()
	binding, _ := ctx.Value(catalogReadKey{}).(catalogBinding)
	read, cl := binding.read, scope.RequestedCluster(req)
	if read == nil || read.k != k || read.rt != access.RuntimeFrom(ctx) || read.id.Cluster != cl ||
		binding.store != read.rt.Store || binding.caller != auth.UserFromContext(ctx) || !accessRuntimeReady(read.rt) {
		return nil
	}
	user, ok := read.current(ctx)
	if !ok || user == nil {
		return nil
	}
	if matched, allowed := rbac.InfrastructureRoute(user, req); matched {
		if allowed && (req.Method == http.MethodGet || isPanelSession(ctx)) {
			return user
		}
	} else if templateCatalogPath(req) && req.Method == http.MethodGet && user.Can("templates:read", true, cl, "") {
		return user
	}
	return nil
}

// Check permission before returning a resource or its lookup error.
func (h modulesHandler) moduleActor(w http.ResponseWriter, req *http.Request, err error) *auth.User {
	u := currentCatalogUser(req, h.k)
	if u == nil {
		accountDenied(w, req)
		return nil
	}
	if err != nil {
		httperr.Write(w, req, err)
		return nil
	}
	return u
}

func (h modulesHandler) canPublish(w http.ResponseWriter, req *http.Request) bool {
	u := h.moduleActor(w, req, nil)
	if u == nil {
		return false
	}
	return canPublishBundle(req, u) || accountDenied(w, req)
}

func canPublishBundle(req *http.Request, u *auth.User) bool {
	return rbac.InfrastructureAllowed(u, scope.RequestedCluster(req), "", "moduleSources:upload", "modules:manage")
}
