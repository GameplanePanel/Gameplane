package rbac

import (
	_ "embed"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

//go:embed testdata/fleet_compat_routes.txt
var fleetCompatRoutes string

// Pin the policy as shipped at aa3b64f9 independently of the live registry and
// migrated role seeds. Security overrides are checked inside the CRUD handlers.
var fleetCompatKeys = map[string]struct {
	namespace bool
	viewer    bool
	operator  bool
}{
	"servers:read":        {true, true, true},
	"servers:write":       {true, false, true},
	"servers:console":     {true, false, true},
	"servers:security":    {true, false, false},
	"backups:read":        {true, true, true},
	"backups:write":       {true, false, true},
	"backups:restore":     {true, false, true},
	"schedules:read":      {true, true, true},
	"schedules:write":     {true, false, true},
	"templates:read":      {false, true, true},
	"templates:write":     {false, false, true},
	"modules:read":        {false, true, true},
	"modules:manage":      {},
	"destinations:read":   {true, true, true},
	"destinations:manage": {true, false, false},
	"cluster:read":        {false, true, true},
	"cluster:manage":      {},
	"users:read":          {},
	"users:manage":        {},
	"roles:read":          {false, true, true},
	"roles:manage":        {},
	"audit:read":          {},
	"config:read":         {},
	"config:manage":       {},
	"captures:manage":     {true, false, false},
}

type compatRoute struct {
	key, method, path, condition string
}

func loadCompatRoutes(t *testing.T) []compatRoute {
	t.Helper()
	var routes []compatRoute
	seen := map[string]bool{}
	conditions := map[string]int{}
	covered := map[string]bool{"servers:security": true}
	for _, line := range strings.Split(fleetCompatRoutes, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 || len(fields) > 4 {
			t.Fatalf("malformed compatibility fixture %q", line)
		}
		row := compatRoute{key: fields[0], method: fields[1], path: fields[2]}
		if len(fields) == 4 {
			row.condition = fields[3]
			switch row.condition {
			case "owner", "mcp", "sftp":
			default:
				t.Fatalf("unknown fixture condition %q", row.condition)
			}
		}
		if _, ok := fleetCompatKeys[row.key]; !ok {
			t.Fatalf("key outside the frozen baseline: %s", row.key)
		}
		routeID := row.method + " " + row.path
		if seen[routeID] {
			t.Fatalf("duplicate route %s", routeID)
		}
		seen[routeID] = true
		conditions[row.condition]++
		covered[row.key] = true
		routes = append(routes, row)
	}
	if len(fleetCompatKeys) != 25 {
		t.Fatalf("baseline keys = %d, want 25", len(fleetCompatKeys))
	}
	if len(routes) != 184 || !maps.Equal(conditions, map[string]int{"": 130, "mcp": 43, "sftp": 7, "owner": 4}) {
		t.Fatalf("historical route count or credential conditions changed: %d routes, %v", len(routes), conditions)
	}
	for key, want := range fleetCompatKeys {
		if !covered[key] || !ValidPermission(key) || Namespaced(key) != want.namespace {
			t.Errorf("missing fixture, registration or correct namespace scope for %s", key)
		}
	}
	return routes
}

func checkCompatRequest(t *testing.T, h http.Handler, row compatRoute, u *auth.User, credential string, want bool) {
	t.Helper()
	ctx := auth.WithUser(t.Context(), u)
	switch credential {
	case "mcp":
		ctx = auth.WithMCPToken(ctx, 1)
	case "sftp":
		ctx = auth.WithSFTPCaller(ctx, auth.SFTPCaller{SessionID: 1, Cluster: scope.DefaultCluster})
	}
	req := httptest.NewRequestWithContext(ctx, row.method, row.path, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	expected := http.StatusForbidden
	if want {
		expected = http.StatusNoContent
	}
	if rec.Code != expected {
		t.Errorf("%s %s with %s user %d (%s): HTTP %d, want %d", row.method, row.path, credential, u.ID, u.Role, rec.Code, expected)
	}
}

// Exercise the historical route adapter in isolation. TestFleetCompatibilityLiveServers
// checks the additional live policy and credential loading on named targets.
// A 204 marks handoff. Handlers check object-dependent effects separately.
func TestFleetCompatibilityDispatch(t *testing.T) {
	store := migratedStore(t)
	sessions := auth.NewSessionStore(store)
	sentinel := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	fetch := faFixture()
	h := sessions.MCPTokenGuard(sessions.SFTPSessionGuard(MiddlewareWithFiles(fetch, NewFileAccess(fetch, fetch))(sentinel)))
	viewer := userForRole(t, store, RoleViewer)
	operator := userForRole(t, store, RoleOperator)
	result, err := store.DB.ExecContext(t.Context(), `INSERT INTO users(username, role) VALUES (?, ?)`, "compat-admin", RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	adminID, err := result.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetClusterRoleBinding(t.Context(), nil, adminID, scope.DefaultCluster, RoleAdmin); err != nil {
		t.Fatal(err)
	}
	adminPerms, err := sessions.LoadPerms(t.Context(), adminID)
	if err != nil {
		t.Fatal(err)
	}
	admin := &auth.User{ID: adminID, Role: RoleAdmin, Perms: adminPerms}
	for _, row := range loadCompatRoutes(t) {
		t.Run(row.key+"/"+row.method+row.path, func(t *testing.T) {
			// User 9 has no independent owner or collaborator grant on srv.
			// Keep target read prerequisites present for compatibility writes.
			var prerequisites []string
			if row.method != http.MethodGet || row.key == "servers:console" {
				prerequisites = []string{
					"servers:read", "roles:read", "users:read", "config:read", "backups:read",
					"schedules:read", "templates:read", "modules:read", "destinations:read", "cluster:read",
				}
			}
			member := faUser(9, faLocal, "*", append(prerequisites, row.key)...)
			// A newly adjacent broad grant must not acquire the old route. Check
			// even their union without the required key, so an erroneous second
			// path to authorization cannot hide behind a passing positive case.
			var otherKeys []string
			for key := range fleetCompatKeys {
				if key != row.key {
					otherKeys = append(otherKeys, key)
				}
			}
			others := faUser(9, faLocal, "*", otherKeys...)
			needsOwner := row.condition == "owner"
			checkCompatRequest(t, h, row, member, "session", !needsOwner)
			checkCompatRequest(t, h, row, faBare(9), "session", false)
			checkCompatRequest(t, h, row, others, "session", false)
			if needsOwner {
				checkCompatRequest(t, h, row, faBare(7), "session", true)
			}
			checkCompatRequest(t, h, row, viewer, "session", fleetCompatKeys[row.key].viewer && !needsOwner)
			checkCompatRequest(t, h, row, operator, "session", fleetCompatKeys[row.key].operator && !needsOwner)
			checkCompatRequest(t, h, row, admin, "session", true)
			for _, credential := range []string{"mcp", "sftp"} {
				checkCompatRequest(t, h, row, member, credential, row.condition == credential)
			}
			if row.condition == "mcp" {
				// A token's read allowlist never supplies the user's fleet
				// permission, or turns a permitted GET into a write.
				checkCompatRequest(t, h, row, others, "mcp", false)
				write := row
				write.method = http.MethodPost
				checkCompatRequest(t, h, write, admin, "mcp", false)
			}
			if fleetCompatKeys[row.key].namespace {
				adjacent := faUser(9, faLocal, "sibling", append(prerequisites, row.key)...)
				checkCompatRequest(t, h, row, adjacent, "session", false)
				foreign := faUser(9, "remote", "*", append(prerequisites, row.key)...)
				checkCompatRequest(t, h, row, foreign, "session", false)
			}
		})
	}
}

func TestFleetCompatibilityOwnerSFTP(t *testing.T) {
	sessions := auth.NewSessionStore(nil)
	fetch := faFixture()
	h := sessions.SFTPSessionGuard(MiddlewareWithFiles(fetch, NewFileAccess(fetch, fetch))(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})))
	for _, row := range loadCompatRoutes(t) {
		if row.condition != "sftp" {
			continue
		}
		t.Run(row.method+row.path, func(t *testing.T) {
			checkCompatRequest(t, h, row, faBare(7), "sftp", true)
			checkCompatRequest(t, h, row, faBare(9), "sftp", false)
			row.path = strings.Replace(row.path, "/srv/", "/other/", 1)
			checkCompatRequest(t, h, row, faBare(7), "sftp", false)
		})
	}
}
