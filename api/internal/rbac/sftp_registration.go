package rbac

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
)

type sftpDutyKey struct{}
type sftpRegistrationDuties struct {
	cluster string
	uid     string
	keys    map[string]bool
}

// SFTPRequestDuty checks the rights pinned to the registration generation for this request.
func SFTPRequestDuty(ctx context.Context, cluster, key string) bool {
	if bound, ok := ctx.Value(sftpDutyKey{}).(sftpRegistrationDuties); ok {
		return bound.cluster == cluster && bound.keys[key]
	}
	if access.RuntimeFrom(ctx) != nil {
		return false
	}
	return SFTPClusterDuty(auth.UserFromContext(ctx), cluster, key)
}

// CurrentSFTPDuties rechecks the browser and registration once after the
// fingerprint and service-token reads. A view can shrink during dispatch.
func CurrentSFTPDuties(ctx context.Context, cluster string) (func(string) bool, error) {
	admitted := func(key string) bool { return SFTPRequestDuty(ctx, cluster, key) }
	rt := access.RuntimeFrom(ctx)
	if rt == nil {
		return admitted, nil
	}
	deny := func(string) bool { return false }
	bound, ok := ctx.Value(sftpDutyKey{}).(sftpRegistrationDuties)
	if !ok || bound.cluster != cluster || rt.Registry == nil {
		return deny, nil
	}
	if uid, err := rt.Registry.RegistrationUID(ctx, cluster); err == nil && uid != "" && uid == bound.uid {
		policy, err := ReadClusterSFTPPolicy(ctx, rt, auth.UserFromContext(ctx))
		if err != nil {
			return deny, fmt.Errorf("recheck SFTP registration view: %w", err)
		}
		return func(key string) bool { return admitted(key) && policy.Allows(cluster, uid, key) }, nil
	}
	// An unavailable registration must remain indistinguishable from a missing one.
	return deny, nil
}

func sftpManagementRoute(method, path string) (cluster string, required []string) {
	p := strings.Split(strings.Trim(path, "/"), "/")
	if len(p) < 3 || p[0] != "clusters" || p[1] == "" {
		return
	}
	switch {
	case len(p) == 3 && p[2] == "sftp" && method == "GET":
		return p[1], nil
	case len(p) == 3 && p[2] == "sftp" && method == "PUT":
		return p[1], []string{"sftp:endpoint:read", "sftp:endpoint:edit"}
	case len(p) == 3 && p[2] == "sftp-token" && method == "POST":
		return p[1], []string{"sftp:tokens:read", "sftp:tokens:issue"}
	case len(p) == 4 && p[2] == "sftp-token" && p[3] != "" && method == "DELETE":
		return p[1], []string{"sftp:tokens:read", "sftp:tokens:revoke"}
	}
	return
}

// ReadClusterSFTPPolicy loads the current browser authority once for all
// registration rows. Check the exact registration UID on each row.
func ReadClusterSFTPPolicy(ctx context.Context, rt *access.Runtime, u *auth.User) (auth.ClusterSFTPPolicy, error) {
	var empty auth.ClusterSFTPPolicy
	if u == nil || rt == nil || rt.Store == nil {
		return empty, nil
	}
	opts := &sql.TxOptions{ReadOnly: true}
	if rt.Store.Driver == "postgres" {
		opts.Isolation = sql.LevelRepeatableRead
	}
	tx, err := rt.Store.DB.BeginTx(ctx, opts)
	if err != nil {
		return empty, fmt.Errorf("begin SFTP registration policy: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	p, err := auth.ReadClusterSFTPPolicy(ctx, tx, u.ID)
	if err != nil {
		return empty, err
	}
	if err := tx.Commit(); err != nil {
		return empty, fmt.Errorf("finish SFTP registration policy: %w", err)
	}
	return p, nil
}

func dispatchSFTPManagement(w http.ResponseWriter, r *http.Request, next http.Handler, rt *access.Runtime, u *auth.User, cluster string, required []string) {
	if rt == nil || rt.Store == nil || rt.Registry == nil {
		http.Error(w, "SFTP authority unavailable", http.StatusServiceUnavailable)
		return
	}
	uid, err := rt.Registry.RegistrationUID(r.Context(), cluster)
	if err != nil {
		httperr.WriteMessage(w, r, messages.New(httperr.IDNotFound, nil))
		return
	}
	policy, err := ReadClusterSFTPPolicy(r.Context(), rt, u)
	if err != nil {
		http.Error(w, "SFTP authority unavailable", http.StatusServiceUnavailable)
		return
	}
	if !policy.CanRead(cluster, uid) {
		httperr.WriteMessage(w, r, messages.New(httperr.IDNotFound, nil))
		return
	}
	keys := map[string]bool{}
	for _, key := range []string{"sftp:endpoint:read", "sftp:endpoint:edit", "sftp:tokens:read", "sftp:tokens:issue", "sftp:tokens:revoke"} {
		keys[key] = policy.Allows(cluster, uid, key)
	}
	for _, d := range required {
		if !keys[d] {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
	}
	ctx := context.WithValue(r.Context(), sftpDutyKey{}, sftpRegistrationDuties{cluster: cluster, uid: uid, keys: keys})
	next.ServeHTTP(w, r.WithContext(auth.WithSFTPRegistration(ctx, cluster, uid)))
}
