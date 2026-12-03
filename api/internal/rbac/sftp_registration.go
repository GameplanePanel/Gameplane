package rbac

import (
	"context"
	"fmt"
	"net/http"
	"slices"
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

// ClusterSFTPPolicy holds the caller's current service-management duties.
// Workload bindings retain their registration identities for per-row checks.
type ClusterSFTPPolicy struct {
	broad    bool
	primary  map[string]bool
	workload []auth.WorkloadGrants
}

// ReadClusterSFTPPolicy loads the authority used by registration discovery and
// by each endpoint or credential-management request.
func ReadClusterSFTPPolicy(ctx context.Context, rt *access.Runtime, u *auth.User) (ClusterSFTPPolicy, error) {
	p := ClusterSFTPPolicy{primary: map[string]bool{}}
	if u == nil || rt == nil || rt.Store == nil {
		return p, nil
	}
	rows, err := rt.Store.DB.QueryContext(ctx, `SELECT u.role,p.permission,r.builtin FROM users u JOIN user_role_bindings b ON b.user_id=u.id AND b.role_name=u.role AND b.binding_kind='primary' AND b.cluster='local' AND b.namespace='*' JOIN roles r ON r.name=u.role JOIN role_permissions p ON p.role_name=r.name WHERE u.id=? AND u.suspended=0`, u.ID)
	if err != nil {
		return p, fmt.Errorf("read SFTP registration policy: %w", err)
	}
	for rows.Next() {
		var role, key string
		var builtin int
		if err = rows.Scan(&role, &key, &builtin); err != nil {
			break
		}
		if key == "cluster:manage" || (role == "admin" && builtin != 0 && key == "*") {
			p.broad = true
		}
		if strings.HasPrefix(key, "sftp:") {
			p.primary[key] = true
		}
	}
	if err == nil {
		err = rows.Err()
	}
	_ = rows.Close()
	if err != nil {
		return p, fmt.Errorf("read SFTP registration duties: %w", err)
	}
	p.workload, err = auth.ReadWorkloadGrants(ctx, rt.Store.DB, u.ID)
	if err != nil {
		return p, fmt.Errorf("read SFTP workload grants: %w", err)
	}
	return p, nil
}

func (p ClusterSFTPPolicy) allows(cluster, uid, key string) bool {
	if cluster == "" || uid == "" {
		return false
	}
	if p.broad || cluster == scope.DefaultCluster && p.primary[key] {
		return true
	}
	target := scope.WorkloadIdentity{Cluster: cluster, Namespace: "*", RegistrationUID: uid}
	for _, g := range p.workload {
		if g.Scope.Covers(target) && slices.Contains(g.Permissions, key) {
			return true
		}
	}
	return false
}

// CanRead reports whether the verified registration exposes either SFTP section.
func (p ClusterSFTPPolicy) CanRead(cluster, uid string) bool {
	return p.allows(cluster, uid, "sftp:endpoint:read") || p.allows(cluster, uid, "sftp:tokens:read")
}

func dispatchSFTPManagement(w http.ResponseWriter, r *http.Request, next http.Handler, rt *access.Runtime, u *auth.User, cluster string, anyRead bool, required []string) {
	uid, err := rt.Registry.RegistrationUID(r.Context(), cluster)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	policy, err := ReadClusterSFTPPolicy(r.Context(), rt, u)
	if err != nil {
		http.Error(w, "SFTP authority unavailable", http.StatusServiceUnavailable)
		return
	}
	keys := map[string]bool{}
	for _, key := range []string{"sftp:endpoint:read", "sftp:endpoint:edit", "sftp:tokens:read", "sftp:tokens:issue", "sftp:tokens:revoke"} {
		keys[key] = policy.allows(cluster, uid, key)
	}
	if anyRead && !policy.CanRead(cluster, uid) {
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
