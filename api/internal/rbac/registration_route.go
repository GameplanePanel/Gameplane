package rbac

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

type registrationPin struct {
	name, uid, key string
	actor          *auth.User
	store          *db.Store
	registry       *kube.Registry
	management     *kube.Client
}
type registrationKey struct{}

// RegistrationAdmitted checks the exact browser, installation and action
// before the handler may read configuration or credentials.
func RegistrationAdmitted(ctx context.Context, name, key string) bool {
	p, ok := ctx.Value(registrationKey{}).(registrationPin)
	return ok && RegistrationMatches(ctx, name, p.uid, key)
}

// RegistrationMatches binds a subsequent CAS or removal to the exact generation
// authorized by the router, including when a connection credential is offline.
// Refresh the original browser session and duty after slow reads or CSR approval.
func RegistrationMatches(ctx context.Context, name, uid, key string) bool {
	rt := access.RuntimeFrom(ctx)
	p, ok := ctx.Value(registrationKey{}).(registrationPin)
	u := auth.UserFromContext(ctx)
	if !ok || ctx.Err() != nil || uid == "" || p.name != name || p.uid != uid || p.key != key ||
		u == nil || u.ID <= 0 || u != p.actor || rt == nil || rt.Store != p.store || rt.Registry != p.registry ||
		p.store == nil || p.store.DB == nil || p.registry == nil || p.management == nil || p.registry.Management() != p.management {
		return false
	}
	policy, err := requestRegistrationPolicy(ctx, rt, u)
	return err == nil && policy.Allows(key, uid) && p.registry.Management() == p.management && ctx.Err() == nil
}

func requestRegistrationPolicy(ctx context.Context, rt *access.Runtime, u *auth.User) (RegistrationPolicy, error) {
	opts := &sql.TxOptions{ReadOnly: true}
	if rt.Store.Driver == "postgres" {
		opts.Isolation = sql.LevelRepeatableRead
	}
	tx, err := rt.Store.DB.BeginTx(ctx, opts)
	if err != nil {
		return RegistrationPolicy{}, fmt.Errorf("begin registration authorization: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := auth.WorkloadCredentialRole(ctx, tx); err != nil {
		if errors.Is(err, auth.ErrCredentialSessionChanged) {
			return RegistrationPolicy{}, nil
		}
		return RegistrationPolicy{}, err
	}
	p, err := ReadRegistrationPolicy(ctx, tx, u.ID)
	if err != nil {
		return RegistrationPolicy{}, err
	}
	if err := tx.Commit(); err != nil {
		return RegistrationPolicy{}, fmt.Errorf("finish registration authorization: %w", err)
	}
	return p, nil
}

func dispatchRegistration(w http.ResponseWriter, r *http.Request, next http.Handler, rt *access.Runtime, u *auth.User, key, name string) {
	if rt == nil || rt.Store == nil || rt.Store.DB == nil || rt.Registry == nil || rt.Registry.Management() == nil {
		http.Error(w, "registration policy unavailable", http.StatusServiceUnavailable)
		return
	}
	management := rt.Registry.Management()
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
		if err != nil || uid == "" || uid == RegistrationCollection {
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
	// A cluster name in an open dialog can be reused before a request
	// reaches us. Compare only after the registration and duty are visible.
	selected, valid := scope.OptionalVersion(r, "X-Gameplane-Registration-UID")
	if !valid || (selected != "" && key == "cluster:register") {
		httperr.WriteMessage(w, r, messages.New(httperr.IDBadRequest, nil))
		return
	}
	if selected != "" && selected != uid {
		httperr.WriteMessage(w, r, messages.New(httperr.IDConflictRetry, nil))
		return
	}
	if rt.Registry.Management() != management {
		http.NotFound(w, r)
		return
	}
	pin := registrationPin{name: name, uid: uid, key: key, actor: u, registry: rt.Registry, store: rt.Store, management: management}
	next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), registrationKey{}, pin)))
}
