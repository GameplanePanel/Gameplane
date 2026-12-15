package rbac

import (
	"context"
	"errors"
	"net/http"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

type registrationPin struct {
	name, uid, key string
	actor          int64
}
type registrationKey struct{}

// RegistrationMatches binds a subsequent CAS or removal to the exact generation
// authorized by the router, including when a connection credential is offline.
// Refresh the exact browser session and duty after slow reads or CSR approval.
func RegistrationMatches(ctx context.Context, name, uid string) bool {
	rt := access.RuntimeFrom(ctx)
	p, ok := ctx.Value(registrationKey{}).(registrationPin)
	if !ok {
		return rt == nil
	}
	u := auth.UserFromContext(ctx)
	if uid == "" || p.name != name || p.uid != uid || u == nil || u.ID != p.actor || rt == nil || rt.Store == nil {
		return false
	}
	policy, err := requestRegistrationPolicy(ctx, rt, u)
	return err == nil && policy.Allows(p.key, uid)
}

func requestRegistrationPolicy(ctx context.Context, rt *access.Runtime, u *auth.User) (RegistrationPolicy, error) {
	if _, err := auth.WorkloadCredentialRole(ctx, rt.Store.DB); err != nil {
		if errors.Is(err, auth.ErrCredentialSessionChanged) {
			return RegistrationPolicy{}, nil
		}
		return RegistrationPolicy{}, err
	}
	return ReadRegistrationPolicy(ctx, rt.Store.DB, u.ID)
}

func dispatchRegistration(w http.ResponseWriter, r *http.Request, next http.Handler, rt *access.Runtime, u *auth.User, key, name string) {
	if rt == nil || rt.Store == nil || rt.Registry == nil {
		http.Error(w, "registration policy unavailable", http.StatusServiceUnavailable)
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
	uid := RegistrationCollection
	if key != "cluster:register" {
		var err error
		uid, err = rt.Registry.RegistrationUID(r.Context(), name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
	}
	p, err := requestRegistrationPolicy(r.Context(), rt, u)
	if err != nil {
		http.Error(w, "registration policy unavailable", http.StatusServiceUnavailable)
		return
	}
	if key != "cluster:register" && !p.Allows("cluster:registrations:read", uid) {
		http.NotFound(w, r)
		return
	}
	if !p.Allows(key, uid) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), registrationKey{}, registrationPin{name, uid, key, u.ID})))
}
