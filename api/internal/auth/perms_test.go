package auth

import (
	"context"
	"slices"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

type testWorkloadResolver struct{}

func (testWorkloadResolver) ResolveWorkloadScope(_ context.Context, cl, ns string) (scope.WorkloadIdentity, error) {
	target := scope.WorkloadIdentity{Cluster: cl, Namespace: ns, RegistrationUID: cl + "-uid"}
	if ns != "*" {
		target.NamespaceUID = ns + "-uid"
	}
	return target, nil
}

func seedPermissionBinding(t *testing.T, store *db.Store, role, cluster, ns string) {
	t.Helper()
	if role == "viewer" && cluster == "local" && ns == "*" {
		if err := store.SetClusterRoleBinding(t.Context(), nil, 1, cluster, role); err != nil {
			t.Fatal(err)
		}
		return
	}
	id, _ := (testWorkloadResolver{}).ResolveWorkloadScope(t.Context(), cluster, ns)
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO user_role_bindings
		(user_id,role_name,cluster,namespace,binding_kind,registration_uid,namespace_uid) VALUES (1,?,?,?,'workload',?,?)`,
		role, cluster, ns, id.RegistrationUID, id.NamespaceUID); err != nil {
		t.Fatal(err)
	}
}

func workloadTestStore(store *db.Store) *SessionStore {
	ss := NewSessionStore(store)
	ss.SetWorkloadPolicy(testWorkloadResolver{}, func(key string, _ bool) bool { return key == "servers:read" || key == "servers:write" })
	return ss
}

func TestLoadPerms_GroupsByNamespace(t *testing.T) {
	s := newAuthDB(t)
	seedUser(t, s, "alice", "pw", "viewer") // first user inserted → id 1
	// The migration backfill only binds users that exist at migrate time;
	// alice is inserted afterward, so create her bindings explicitly: a
	// cluster-wide viewer binding plus an operator binding scoped to one ns.
	for _, b := range []struct{ role, ns string }{
		{"viewer", "*"},
		{"operator", "team-a"},
	} {
		seedPermissionBinding(t, s, b.role, "local", b.ns)
	}

	ss := workloadTestStore(s)
	perms, err := ss.LoadPerms(context.Background(), 1)
	if err != nil {
		t.Fatalf("LoadPerms: %v", err)
	}

	// Cluster-wide viewer perms land under local/"*".
	if _, ok := perms["local"]["*"]["servers:read"]; !ok {
		t.Errorf("cluster-wide servers:read missing: %+v", perms["local"])
	}
	if _, ok := perms["local"]["*"]["servers:write"]; ok {
		t.Errorf("viewer must not hold servers:write cluster-wide")
	}
	// Operator perms land under local/team-a only.
	if _, ok := perms["local"]["team-a"]["servers:write"]; !ok {
		t.Errorf("team-a servers:write missing: %+v", perms["local"]["team-a"])
	}
	if _, ok := perms["local"]["team-a"]; ok {
		if _, leaked := perms["local"]["team-a"]["users:manage"]; leaked {
			t.Errorf("operator unexpectedly holds users:manage")
		}
	}
}

func TestLoadPerms_EmptyForUnboundUser(t *testing.T) {
	s := newAuthDB(t)
	ss := NewSessionStore(s)
	perms, err := ss.LoadPerms(context.Background(), 42)
	if err != nil {
		t.Fatalf("LoadPerms: %v", err)
	}
	if len(perms) != 0 {
		t.Fatalf("expected no perms for unbound user, got %+v", perms)
	}
}

func TestLoadPerms_QueryError(t *testing.T) {
	s := newAuthDB(t)
	ss := NewSessionStore(s)
	_ = s.Close() // query against a closed DB fails
	if _, err := ss.LoadPerms(context.Background(), 1); err == nil {
		t.Fatal("expected error querying a closed DB")
	}
}

func TestLoadPerms_MultipleClusterBuildsThreeLevelMap(t *testing.T) {
	s := newAuthDB(t)
	seedUser(t, s, "alice", "pw", "viewer")
	// Insert bindings on two clusters: local and prod.
	for _, b := range []struct{ cluster, role, ns string }{
		{"local", "viewer", "*"},
		{"local", "operator", "team-a"},
		{"prod", "operator", "*"},
	} {
		seedPermissionBinding(t, s, b.role, b.cluster, b.ns)
	}

	ss := workloadTestStore(s)
	perms, err := ss.LoadPerms(context.Background(), 1)
	if err != nil {
		t.Fatalf("LoadPerms: %v", err)
	}

	// Verify the three-level structure.
	if _, ok := perms["local"]["*"]["servers:read"]; !ok {
		t.Errorf("local cluster-wide servers:read missing")
	}
	if _, ok := perms["local"]["team-a"]["servers:write"]; !ok {
		t.Errorf("local/team-a servers:write missing")
	}
	if _, ok := perms["prod"]["*"]["servers:write"]; !ok {
		t.Errorf("prod cluster-wide servers:write missing (operator)")
	}
	// Cross-cluster shouldn't exist.
	if _, ok := perms["prod"]["team-a"]; ok {
		t.Errorf("prod/team-a should not exist, got %+v", perms["prod"]["team-a"])
	}
}

func TestUserCan_NamespacedGatedByCluster(t *testing.T) {
	// An admin bound only to local should not grant access on prod.
	localAdmin := &User{Perms: map[string]map[string]map[string]struct{}{"local": {"*": {"*": {}}}}}

	if got := localAdmin.Can("servers:write", true, "local", "team-a"); !got {
		t.Errorf("servers:write on local/team-a: want true, got %v", got)
	}
	if got := localAdmin.Can("servers:write", true, "prod", "team-a"); got {
		t.Errorf("servers:write on prod/team-a: want false, got %v", got)
	}
}

func TestUserCan_ClusterScopedNotGatedByCluster(t *testing.T) {
	// A viewer bound only to local should still grant users:read (cluster-scoped)
	// even when querying a different cluster.
	localReader := &User{Perms: map[string]map[string]map[string]struct{}{"local": {"*": {"users:read": {}}}}}

	if got := localReader.Can("users:read", false, "prod", ""); !got {
		t.Errorf("users:read on prod (cluster-scoped): want true, got %v", got)
	}
}

func TestUserCan_ModuleAndTemplatePermissionsAreTargetScoped(t *testing.T) {
	for _, permission := range []string{"modules:read", "modules:manage", "templates:read", "templates:write"} {
		for _, namespaced := range []bool{false, true} {
			t.Run(permission+map[bool]string{false: "/cluster-scoped", true: "/explicit-target"}[namespaced], func(t *testing.T) {
				remote := &User{Perms: map[string]map[string]map[string]struct{}{"remote": {"*": {permission: {}}}}}
				if !remote.Can(permission, namespaced, "remote", "") {
					t.Fatal("remote workload grant denied on selected cluster")
				}
				for _, other := range []string{"", "local", "other"} {
					if remote.Can(permission, namespaced, other, "") {
						t.Errorf("remote workload grant leaked to target %q", other)
					}
				}
				namespace := &User{Perms: map[string]map[string]map[string]struct{}{"remote": {"games": {permission: {}, "*": {}}}}}
				if namespace.Can(permission, namespaced, "remote", "games") {
					t.Fatal("namespace grant authorized cluster-wide catalog access")
				}
				wildcard := &User{Perms: map[string]map[string]map[string]struct{}{"*": {"*": {permission: {}}}}}
				for _, target := range []string{"", "local", "remote", "other"} {
					if !wildcard.Can(permission, namespaced, target, "") {
						t.Errorf("wildcard workload grant denied target %q", target)
					}
				}
				for _, central := range []string{"users:manage", "roles:manage", "config:manage", "cluster:manage"} {
					if remote.Can(central, false, "", "") {
						t.Errorf("workload grant conferred central %s", central)
					}
				}
			})
		}
	}
}

func TestScopedAdministrationDiscoversOnlyItsCluster(t *testing.T) {
	for _, row := range []struct{ ns, permission string }{{"*", "security:rootOverrides:read"}, {"team", "scopeRoles:read"}, {"team", "bindings:read"}} {
		u := &User{Perms: map[string]map[string]map[string]struct{}{"west": {row.ns: {row.permission: {}}}}}
		if !u.CanDiscoverCluster("west") || u.CanDiscoverCluster("east") || u.Can("cluster:read", true, "west", "") {
			t.Fatalf("%s on %s: unexpected discovery or inventory authority", row.permission, row.ns)
		}
	}
}

func TestUserCan_InventoryAlwaysTargetScoped(t *testing.T) {
	for _, tc := range []struct {
		name, bindingCluster, bindingNamespace, permission, target, namespace string
		namespaced, want                                                      bool
	}{
		{"remote denies omitted home", "remote", "*", "cluster:read", "", "", false, false},
		{"remote denies explicit home", "remote", "*", "cluster:read", "local", "", false, false},
		{"remote permits selected inventory", "remote", "*", "cluster:read", "remote", "", false, true},
		{"remote permits scoped caller", "remote", "*", "cluster:read", "remote", "", true, true},
		{"local permits omitted home", "local", "*", "cluster:read", "", "", false, true},
		{"local denies remote", "local", "*", "cluster:read", "remote", "", false, false},
		{"wildcard permits home", "*", "*", "cluster:read", "", "", false, true},
		{"wildcard permits remote", "*", "*", "cluster:read", "remote", "", true, true},
		{"namespace inventory cannot grant nodes", "remote", "games", "cluster:read", "remote", "games", true, false},
		{"namespace wildcard cannot grant nodes", "remote", "games", "*", "remote", "games", true, false},
		{"remote admin denies home inventory", "remote", "*", "*", "", "", false, false},
		{"local admin permits home", "local", "*", "*", "", "", false, true},
		{"wildcard admin permits remote", "*", "*", "*", "remote", "", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := &User{Perms: map[string]map[string]map[string]struct{}{
				tc.bindingCluster: {tc.bindingNamespace: {tc.permission: {}}},
			}}
			if got := u.Can("cluster:read", tc.namespaced, tc.target, tc.namespace); got != tc.want {
				t.Fatalf("inventory permission = %v, want %v", got, tc.want)
			}
		})
	}
	var missing *User
	if missing.Can("cluster:read", false, "", "") {
		t.Fatal("missing user granted inventory")
	}
}

func TestUserCan_WildcardClusterGrantsAll(t *testing.T) {
	// A binding on the "*" wildcard cluster should grant access on any cluster.
	wildcardBinding := &User{Perms: map[string]map[string]map[string]struct{}{"*": {"*": {"servers:write": {}}}}}

	if got := wildcardBinding.Can("servers:write", true, "prod", "team-a"); !got {
		t.Errorf("servers:write on prod/team-a with wildcard cluster: want true, got %v", got)
	}
	if got := wildcardBinding.Can("servers:write", true, "local", "team-b"); !got {
		t.Errorf("servers:write on local/team-b with wildcard cluster: want true, got %v", got)
	}
}

func TestUserCan_NamespacedBindingClusterRestricted(t *testing.T) {
	// A namespace-specific binding on local should not grant on prod.
	localNsOp := &User{Perms: map[string]map[string]map[string]struct{}{"local": {"team-a": {"servers:write": {}}}}}

	if got := localNsOp.Can("servers:write", true, "local", "team-a"); !got {
		t.Errorf("servers:write on local/team-a: want true, got %v", got)
	}
	if got := localNsOp.Can("servers:write", true, "prod", "team-a"); got {
		t.Errorf("servers:write on prod/team-a: want false, got %v", got)
	}
}

func TestUserCan(t *testing.T) {
	admin := &User{Perms: map[string]map[string]map[string]struct{}{"local": {"*": {"*": {}}}}}
	clusterReader := &User{Perms: map[string]map[string]map[string]struct{}{"local": {"*": {"users:read": {}}}}}
	nsOp := &User{Perms: map[string]map[string]map[string]struct{}{"local": {"team-a": {"servers:write": {}}}}}
	nsWild := &User{Perms: map[string]map[string]map[string]struct{}{"local": {"team-a": {"*": {}}}}}
	prodAdmin := &User{Perms: map[string]map[string]map[string]struct{}{"prod": {"*": {"*": {}}}}}

	cases := []struct {
		name       string
		u          *User
		perm       string
		namespaced bool
		cluster    string
		ns         string
		want       bool
	}{
		{"nil user denied", nil, "servers:read", true, "local", "team-a", false},
		{"admin wildcard grants namespaced on same cluster", admin, "servers:write", true, "local", "team-a", true},
		{"scoped wildcard cannot administer accounts", admin, "users:manage", false, "prod", "", false},
		{"admin on local denied on prod", admin, "servers:write", true, "prod", "team-a", false},
		{"prod admin grants on prod", prodAdmin, "servers:write", true, "prod", "team-a", true},
		{"prod admin denied on local", prodAdmin, "servers:write", true, "local", "team-a", false},
		{"wildcard cluster grants namespaced on any cluster", &User{Perms: map[string]map[string]map[string]struct{}{"*": {"*": {"servers:write": {}}}}}, "servers:write", true, "prod", "team-a", true},
		{"cluster perm granted on any binding", clusterReader, "users:read", false, "prod", "", true},
		{"cluster perm not held is denied", clusterReader, "users:manage", false, "local", "", false},
		{"ns binding grants in its ns", nsOp, "servers:write", true, "local", "team-a", true},
		{"ns binding denied in other ns", nsOp, "servers:write", true, "local", "team-b", false},
		{"ns binding never grants cluster-scoped", nsOp, "users:manage", false, "local", "", false},
		{"ns wildcard grants namespaced in its ns", nsWild, "servers:read", true, "local", "team-a", true},
		{"ns wildcard denied cluster-scoped", nsWild, "users:manage", false, "local", "", false},
		{"namespaced with empty ns denied", nsOp, "servers:write", true, "local", "", false},
		{"namespaced with star ns denied", nsOp, "servers:write", true, "local", "*", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.u.Can(tc.perm, tc.namespaced, tc.cluster, tc.ns); got != tc.want {
				t.Errorf("Can(%q, %v, %q, %q) = %v, want %v", tc.perm, tc.namespaced, tc.cluster, tc.ns, got, tc.want)
			}
		})
	}
}

func TestPermsByClusterToJSON_PreservesClusterDimension(t *testing.T) {
	// Two clusters, wildcard cluster, and wildcard namespace.
	perms := map[string]map[string]map[string]struct{}{
		"local": {
			"*":      {"servers:read": {}, "servers:write": {}},
			"team-a": {"servers:write": {}},
		},
		"prod": {
			"*": {"captures:manage": {}},
		},
		"*": {
			"*": {"users:manage": {}},
		},
	}

	result := PermsByClusterToJSON(perms)

	// Verify local cluster structure.
	if result["local"] == nil {
		t.Fatal("local cluster not in result")
	}
	if !slices.Equal(result["local"]["*"], []string{"servers:read", "servers:write"}) {
		t.Errorf("local/* got %v, want sorted perms", result["local"]["*"])
	}
	if !slices.Equal(result["local"]["team-a"], []string{"servers:write"}) {
		t.Errorf("local/team-a got %v, want servers:write", result["local"]["team-a"])
	}

	// Verify prod cluster structure.
	if result["prod"] == nil {
		t.Fatal("prod cluster not in result")
	}
	if !slices.Equal(result["prod"]["*"], []string{"captures:manage"}) {
		t.Errorf("prod/* got %v, want captures:manage", result["prod"]["*"])
	}

	// Verify wildcard cluster.
	if result["*"] == nil {
		t.Fatal("wildcard cluster not in result")
	}
	if !slices.Equal(result["*"]["*"], []string{"users:manage"}) {
		t.Errorf("*/* got %v, want users:manage", result["*"]["*"])
	}

	// Verify that prod does not have team-a binding.
	if _, ok := result["prod"]["team-a"]; ok {
		t.Errorf("prod should not have team-a binding, got %v", result["prod"])
	}
}

func TestPermsByClusterToJSON_EmptyReturnsNil(t *testing.T) {
	perms := map[string]map[string]map[string]struct{}{}
	result := PermsByClusterToJSON(perms)
	if result != nil {
		t.Errorf("empty perms should return nil, got %v", result)
	}
}
