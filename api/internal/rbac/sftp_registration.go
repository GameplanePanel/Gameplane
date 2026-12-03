package rbac

import (
	"context"
	"net/http"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

type sftpDutyKey struct{}
type sftpRegistrationDuties struct {
	cluster string
	keys    map[string]bool
}

// SFTPRequestDuty checks the rights pinned to the registration generation for this request.
func SFTPRequestDuty(ctx context.Context, cluster, key string) bool {
	if bound, ok := ctx.Value(sftpDutyKey{}).(sftpRegistrationDuties); ok {
		return bound.cluster == cluster && bound.keys[key]
	}
	return SFTPClusterDuty(auth.UserFromContext(ctx), cluster, key)
}

func sftpManagementRoute(method, path string) (cluster string, anyRead bool, required []string) {
	p := strings.Split(strings.Trim(path, "/"), "/")
	if len(p) < 3 || p[0] != "clusters" || p[1] == "" {
		return
	}
	switch {
	case len(p) == 3 && p[2] == "sftp" && method == "GET":
		return p[1], true, nil
	case len(p) == 3 && p[2] == "sftp" && method == "PUT":
		return p[1], false, []string{"sftp:endpoint:read", "sftp:endpoint:edit"}
	case len(p) == 3 && p[2] == "sftp-token" && method == "POST":
		return p[1], false, []string{"sftp:tokens:read", "sftp:tokens:issue"}
	case len(p) == 4 && p[2] == "sftp-token" && p[3] != "" && method == "DELETE":
		return p[1], false, []string{"sftp:tokens:read", "sftp:tokens:revoke"}
	}
	return
}

func dispatchSFTPManagement(w http.ResponseWriter, r *http.Request, next http.Handler, rt *access.Runtime, u *auth.User, cluster string, anyRead bool, required []string) {
	uid, err := rt.Registry.RegistrationUID(r.Context(), cluster)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	id := scope.WorkloadIdentity{Cluster: cluster, Namespace: "*", RegistrationUID: uid}
	keys := map[string]bool{}
	rows, err := rt.Store.DB.QueryContext(r.Context(), `SELECT u.role,p.permission,r.builtin FROM users u JOIN user_role_bindings b ON b.user_id=u.id AND b.role_name=u.role AND b.binding_kind='primary' AND b.cluster='local' AND b.namespace='*' JOIN roles r ON r.name=u.role JOIN role_permissions p ON p.role_name=r.name WHERE u.id=? AND u.suspended=0`, u.ID)
	if err != nil {
		http.Error(w, "SFTP authority unavailable", http.StatusServiceUnavailable)
		return
	}
	for rows.Next() {
		var role, key string
		var builtin int
		if err = rows.Scan(&role, &key, &builtin); err != nil {
			break
		}
		if key == "cluster:manage" || (role == "admin" && builtin != 0 && key == "*") {
			for _, d := range []string{"sftp:endpoint:read", "sftp:endpoint:edit", "sftp:tokens:read", "sftp:tokens:issue", "sftp:tokens:revoke"} {
				keys[d] = true
			}
		} else if cluster == scope.DefaultCluster {
			keys[key] = true
		}
	}
	if err == nil {
		err = rows.Err()
	}
	_ = rows.Close()
	if err != nil {
		http.Error(w, "SFTP authority unavailable", http.StatusServiceUnavailable)
		return
	}
	assignments, err := auth.ReadWorkloadGrants(r.Context(), rt.Store.DB, u.ID)
	if err != nil {
		http.Error(w, "SFTP authority unavailable", http.StatusServiceUnavailable)
		return
	}
	for _, g := range assignments {
		if g.Scope.Covers(id) {
			for _, d := range g.Permissions {
				keys[d] = true
			}
		}
	}
	if anyRead && !keys["sftp:endpoint:read"] && !keys["sftp:tokens:read"] {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	for _, d := range required {
		if !keys[d] {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
	}
	ctx := context.WithValue(r.Context(), sftpDutyKey{}, sftpRegistrationDuties{cluster, keys})
	next.ServeHTTP(w, r.WithContext(auth.WithSFTPRegistration(ctx, cluster, uid)))
}
