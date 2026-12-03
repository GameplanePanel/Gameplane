package rbac

import (
	"context"
	"net/http"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

type registrationPin struct{ name, uid string }
type registrationKey struct{}

// RegistrationMatches binds a subsequent CAS or removal to the exact generation
// authorized by the router, including when a connection credential is offline.
func RegistrationMatches(ctx context.Context, name, uid string) bool {
	p, ok := ctx.Value(registrationKey{}).(registrationPin)
	return !ok || (uid != "" && p.name == name && p.uid == uid)
}

func dispatchRegistration(w http.ResponseWriter, r *http.Request, next http.Handler, rt *access.Runtime, u *auth.User, key, name string) {
	p, err := ReadRegistrationPolicy(r.Context(), rt.Store.DB, u.ID)
	if err != nil {
		http.Error(w, "registration policy unavailable", http.StatusServiceUnavailable)
		return
	}
	if key == "cluster:register" {
		if !p.Allows(key, RegistrationCollection) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
		return
	}
	local := rt.Registry.DefaultID()
	if key == "cluster:joinNode" || key == "cluster:issueKubeconfig" {
		if scope.RequestedCluster(r) != local {
			httperr.WriteRemoteClusterNotImplemented(w)
			return
		}
		name = local
	}
	uid, err := rt.Registry.RegistrationUID(r.Context(), name)
	if err != nil || !p.Allows("cluster:registrations:read", uid) {
		http.NotFound(w, r)
		return
	}
	if !p.Allows(key, uid) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), registrationKey{}, registrationPin{name, uid})))
}
