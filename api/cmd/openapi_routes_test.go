package main

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"sigs.k8s.io/yaml"

	"github.com/GameplanePanel/gameplane/addon"
	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/handlers"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/notify"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/GameplanePanel/gameplane/api/internal/ws"
)

// openAPIControlNS is the control-plane namespace the mounts are given.
const openAPIControlNS = "gameplane-system"

// openAPIMountCalls lists every handlers.Mount* and ws.Mount* call that
// serve() makes in main.go. TestOpenAPIRouteMountsMatchMain checks the list
// against main.go in both directions, and mountOpenAPIRoutes makes the same
// calls.
var openAPIMountCalls = []string{
	"handlers.MountAccessBlocks",
	"handlers.MountAccessReview",
	"handlers.MountAddonsWithInstaller",
	"handlers.MountAddressPools",
	"handlers.MountAudit",
	"handlers.MountAuditedRoles",
	"handlers.MountAuthProviderSecrets",
	"handlers.MountBackupArchives",
	"handlers.MountCapture",
	"handlers.MountCluster",
	"handlers.MountClusterActions",
	"handlers.MountClustersWithSFTP",
	"handlers.MountConfigWithTelemetry",
	"handlers.MountDNS",
	"handlers.MountDestinations",
	"handlers.MountEvents",
	"handlers.MountFleet",
	"handlers.MountInstallation",
	"handlers.MountInstalledThemes",
	"handlers.MountLifecycleWithContent",
	"handlers.MountManagedNamespaces",
	"handlers.MountMemberOptions",
	"handlers.MountModIDsWithRegistry",
	"handlers.MountModUpdatesWithRegistry",
	"handlers.MountModulesWithRegistry",
	"handlers.MountNamespaces",
	"handlers.MountNotifications",
	"handlers.MountOwnership",
	"handlers.MountPodEvents",
	"handlers.MountPods",
	"handlers.MountPublicShares",
	"handlers.MountRegistrySecrets",
	"handlers.MountRegistryShareWithOptions",
	"handlers.MountRegistryWithOptions",
	"handlers.MountResourcesWithContent",
	"handlers.MountSFTPLogin",
	"handlers.MountSFTPServers",
	"handlers.MountSecuritySettings",
	"handlers.MountServerCapabilities",
	"handlers.MountServerMembers",
	"handlers.MountServerRoles",
	"handlers.MountServerSecrets",
	"handlers.MountServerSettingsWithContent",
	"handlers.MountShareLinks",
	"handlers.MountStorageClasses",
	"handlers.MountSystemLogs",
	"handlers.MountTelemetry",
	"handlers.MountTemplateReview",
	"handlers.MountThemes",
	"handlers.MountTunnelCredentials",
	"handlers.MountUsers",
	"ws.MountWithPlayerNames",
}

// mountOpenAPIRoutes mounts what serve() mounts, with every optional route
// turned on: a remote-cluster client (cluster create and delete), the SFTP
// endpoint, the capture gateway, the PostgreSQL-only readiness probe (in
// TestOpenAPIMatchesRoutes), and a registered default cluster (module routes
// without the catch-all). Constructors are real where they are pure. Other
// dependencies are nil, which the mount functions only capture in closures.
func mountOpenAPIRoutes(r chi.Router) {
	store := &db.Store{Driver: "postgres"}
	reg := kube.NewRegistry(scope.DefaultCluster)
	k8s := &kube.Client{}
	reg.Set(scope.DefaultCluster, k8s)
	sessions := auth.NewSessionStore(store)
	fileAccess := rbac.NewFileAccess(reg, reg)
	auditor := audit.New(store)
	notifier := notify.New(store, k8s, openAPIControlNS)
	serverRuntime := &access.Runtime{Registry: reg, Store: store, OperatorNamespace: openAPIControlNS}
	sftp := handlers.SFTPClusterMount{
		Sessions:      sessions,
		Kube:          k8s,
		HostKeySecret: "gameplane-sftp-host-key",
		Namespace:     openAPIControlNS,
		Enabled:       true,
		Port:          2222,
	}
	captureConfig := handlers.CaptureConfig{FeatureEnabled: true, GatewayNamespace: openAPIControlNS}

	handlers.MountPublicShares(r, serverRuntime, auth.ShareLimiter)
	handlers.MountSFTPLogin(r, sessions, store, fileAccess, auditor)
	r.Group(func(p chi.Router) {
		handlers.MountResourcesWithContent(p, reg, store, auditor, nil, openAPIControlNS)
		handlers.MountServerSettingsWithContent(p, reg, auditor, nil, handlers.RegistryOptions{Home: k8s, ControlNS: openAPIControlNS})
		handlers.MountFleet(p, reg, store)
		handlers.MountNamespaces(p, reg)
		handlers.MountAddressPools(p, reg)
		handlers.MountServerSecrets(p, reg)
		handlers.MountManagedNamespaces(p)
		handlers.MountPodEvents(p, reg)
		handlers.MountPods(p, reg, openAPIControlNS)
		handlers.MountStorageClasses(p, reg, "")
		handlers.MountLifecycleWithContent(p, reg, auditor, nil, openAPIControlNS)
		handlers.MountShareLinks(p, reg, store)
		handlers.MountOwnership(p, reg, store, auditor)
		handlers.MountUsers(p, store, sessions, reg, auditor)
		handlers.MountThemes(p, store, nil)
		handlers.MountInstalledThemes(p, store, nil)
		handlers.MountSFTPServers(p, fileAccess)
		handlers.MountAuditedRoles(p, store, nil, reg, auditor)
		handlers.MountServerRoles(p, store, auditor)
		handlers.MountServerMembers(p, store, auditor)
		handlers.MountMemberOptions(p, store)
		handlers.MountAccessBlocks(p, store, auditor)
		handlers.MountAccessReview(p, store, auditor, reg, openAPIControlNS)
		handlers.MountTemplateReview(p, store, auditor)
		handlers.MountAudit(p, auditor)
		handlers.MountConfigWithTelemetry(p, store, auditor, false, "", nil, handlers.TelemetrySettings{}, openAPIControlNS)
		handlers.MountTelemetry(p, store, handlers.TelemetrySettings{})
		handlers.MountSecuritySettings(p, reg, auditor)
		handlers.MountDNS(p, reg)
		handlers.MountNotifications(p, notifier, k8s, openAPIControlNS)
		handlers.MountAuthProviderSecrets(p, k8s, openAPIControlNS)
		handlers.MountCluster(p, reg, store, "test", true, "")
		handlers.MountClusterActions(p, k8s, true, "")
		handlers.MountClustersWithSFTP(p, reg, k8s, openAPIControlNS, true, sftp)
		handlers.MountInstallation(p, store, false, "test")
		handlers.MountAddonsWithInstaller(p, addon.NewReader("", "", nil), "", openAPIControlNS, &handlers.AddonInstaller{}, nil)
		handlers.MountEvents(p, reg)
		handlers.MountDestinations(p, reg)
		handlers.MountTunnelCredentials(p, reg)
		handlers.MountSystemLogs(p, k8s, openAPIControlNS)
		handlers.MountModulesWithRegistry(p, reg, openAPIControlNS)
		handlers.MountRegistrySecrets(p, k8s, openAPIControlNS)
		handlers.MountRegistryShareWithOptions(p, k8s, openAPIControlNS, handlers.RegistryShareOptions{StartupKeySet: true})
		handlers.MountRegistryWithOptions(p, reg, nil, handlers.RegistryOptions{Audit: auditor, Home: k8s, ControlNS: openAPIControlNS})
		handlers.MountModUpdatesWithRegistry(p, reg, nil, nil)
		handlers.MountModIDsWithRegistry(p, reg)
		handlers.MountServerCapabilities(p, reg, ws.NewCaptureGatewayClient(reg, openAPIControlNS), captureConfig)
		handlers.MountCapture(p, reg, auditor, captureConfig, "", "", "")
		handlers.MountBackupArchives(p, reg, auditor, handlers.BackupArchiveConfig{GatewayNamespace: openAPIControlNS})
		ws.MountWithPlayerNames(p, reg, "", "", "", nil, ws.AgentGatewayOptions{Namespace: openAPIControlNS, Files: fileAccess})
	})
}

// openAPIHTTPMethods are the operation keys of a path item in OpenAPI.
var openAPIHTTPMethods = map[string]bool{
	"get": true, "post": true, "put": true, "patch": true, "delete": true, "head": true, "options": true,
}

// chiParam matches a chi parameter, with or without a {name:regex} pattern.
var chiParam = regexp.MustCompile(`\{[^{}/]*\}`)

// openAPIKey is the comparison key for an operation: "METHOD /path". Parameter
// names and regexes are dropped, a trailing slash is removed, and HEAD and
// OPTIONS are not part of the contract. The second result is false for those.
func openAPIKey(method, path string) (string, bool) {
	method = strings.ToUpper(method)
	if method == http.MethodHead || method == http.MethodOptions {
		return "", false
	}
	if len(path) > 1 {
		path = strings.TrimSuffix(path, "/")
	}
	return method + " " + chiParam.ReplaceAllString(path, "{}"), true
}

// openAPIServedPath returns the route that serves a documented path. A route with
// its own later version is documented a second time as /api/v<n>/<route>, for n
// from 2 up to latest, and the same route serves it. v1 is documented without a
// prefix, so any other prefix stays and matches no route.
func openAPIServedPath(path string, latest int) string {
	if version, prefix := requestedVersion(path, latest); version >= 2 {
		return strings.TrimPrefix(path, prefix)
	}
	return path
}

func TestOpenAPIServedPath(t *testing.T) {
	for path, want := range map[string]string{
		"/servers":        "/servers",
		"/api/v2/servers": "/servers",
		"/api/v1/servers": "/api/v1/servers",
		"/api/v3/servers": "/api/v3/servers",
	} {
		if got := openAPIServedPath(path, 2); got != want {
			t.Errorf("openAPIServedPath(%q, 2) = %q, want %q", path, got, want)
		}
	}
}

// TestOpenAPIServersMatchVersions checks the documented addresses: a route is v1
// at /api/v1 and without a prefix, and a route without a versioned address, or
// one listed under its own later version, has only the address as written.
func TestOpenAPIServersMatchVersions(t *testing.T) {
	raw, err := os.ReadFile("../docs/openapi.yaml")
	if err != nil {
		t.Fatalf("read openapi.yaml: %v", err)
	}
	type server struct {
		URL string `json:"url"`
	}
	var doc struct {
		Servers []server `json:"servers"`
		Paths   map[string]struct {
			Servers []server `json:"servers"`
		} `json:"paths"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse openapi.yaml: %v", err)
	}
	if want := []server{{"/api/v1"}, {"/"}}; !slices.Equal(doc.Servers, want) {
		t.Errorf("servers = %v, want %v", doc.Servers, want)
	}
	for path, item := range doc.Paths {
		var want []server
		if versionless(path) {
			want = []server{{"/"}}
		}
		if !slices.Equal(item.Servers, want) {
			t.Errorf("%s: servers = %v, want %v", path, item.Servers, want)
		}
	}
}

// openAPIOperations returns the operation keys of an OpenAPI document, each
// mapped to its "METHOD /path" for messages.
func openAPIOperations(t *testing.T, file string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("read %s: %v", file, err)
	}
	var doc struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse %s: %v", file, err)
	}
	if len(doc.Paths) == 0 {
		t.Fatalf("%s has no paths", file)
	}
	ops := map[string]string{}
	for path, item := range doc.Paths {
		for method := range item {
			if !openAPIHTTPMethods[strings.ToLower(method)] {
				continue
			}
			key, ok := openAPIKey(method, openAPIServedPath(path, latestAPIVersion))
			if !ok {
				continue
			}
			ops[key] = key
		}
	}
	return ops
}

// mainStringLit returns the value of a string literal argument.
func mainStringLit(expr ast.Expr) (string, bool) {
	lit, ok := expr.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
}

// mainAuthOperations returns the routes main.go registers inline under
// r.Route("/auth", ...). They are not behind a Mount function, so chi.Walk
// cannot see them without running serve(). Calls such as r.With(...).Post(...)
// are included.
func mainAuthOperations(t *testing.T) map[string]string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatalf("parse main.go: %v", err)
	}
	methods := map[string]string{"Get": http.MethodGet, "Post": http.MethodPost, "Put": http.MethodPut, "Patch": http.MethodPatch, "Delete": http.MethodDelete}
	ops := map[string]string{}
	found := false
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Route" || len(call.Args) != 2 {
			return true
		}
		if prefix, ok := mainStringLit(call.Args[0]); !ok || prefix != "/auth" {
			return true
		}
		fn, ok := call.Args[1].(*ast.FuncLit)
		if !ok {
			t.Fatalf("main.go: r.Route(\"/auth\") must take a function literal")
		}
		found = true
		ast.Inspect(fn.Body, func(m ast.Node) bool {
			c, ok := m.(*ast.CallExpr)
			if !ok {
				return true
			}
			s, ok := c.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			method, ok := methods[s.Sel.Name]
			if !ok || len(c.Args) == 0 {
				return true
			}
			path, ok := mainStringLit(c.Args[0])
			if !ok {
				return true
			}
			key, _ := openAPIKey(method, "/auth"+path)
			ops[key] = key
			return true
		})
		return false
	})
	if !found {
		t.Fatalf("main.go has no r.Route(\"/auth\", ...) block")
	}
	return ops
}

// TestOpenAPIMatchesRoutes checks that every route the API serves is in
// api/docs/openapi.yaml, and that every operation in the file is served.
func TestOpenAPIMatchesRoutes(t *testing.T) {
	r := chi.NewRouter()
	mountHealthRoutes(r, &db.Store{Driver: "postgres"})
	mountOpenAPIRoutes(r)

	served := map[string]string{}
	err := chi.Walk(r, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if key, ok := openAPIKey(method, route); ok {
			served[key] = key
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk routes: %v", err)
	}
	for key := range mainAuthOperations(t) {
		served[key] = key
	}
	if len(served) == 0 {
		t.Fatal("no routes collected")
	}

	documented := openAPIOperations(t, "../docs/openapi.yaml")

	var missing, unserved []string
	for key := range served {
		if _, ok := documented[key]; !ok {
			missing = append(missing, key)
		}
	}
	for key := range documented {
		if _, ok := served[key]; !ok {
			unserved = append(unserved, key)
		}
	}
	sort.Strings(missing)
	sort.Strings(unserved)
	for _, key := range missing {
		t.Errorf("route %s is served but missing from api/docs/openapi.yaml: document it there", key)
	}
	for _, key := range unserved {
		t.Errorf("api/docs/openapi.yaml documents %s, but no route serves it: remove it or mount the route", key)
	}
}

// mainMountCalls returns the handlers.Mount* and ws.Mount* calls in main.go.
func mainMountCalls(t *testing.T) map[string]bool {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatalf("parse main.go: %v", err)
	}
	got := map[string]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || !strings.HasPrefix(sel.Sel.Name, "Mount") {
			return true
		}
		pkg, ok := sel.X.(*ast.Ident)
		if !ok || (pkg.Name != "handlers" && pkg.Name != "ws") {
			return true
		}
		got[pkg.Name+"."+sel.Sel.Name] = true
		return true
	})
	return got
}

// TestOpenAPIRouteMountsMatchMain fails when main.go gains or loses a
// handlers.Mount* or ws.Mount* call that mountOpenAPIRoutes does not make, so
// a new mount cannot skip the OpenAPI check above.
func TestOpenAPIRouteMountsMatchMain(t *testing.T) {
	got := mainMountCalls(t)
	want := map[string]bool{}
	for _, m := range openAPIMountCalls {
		want[m] = true
	}
	for m := range got {
		if !want[m] {
			t.Errorf("main.go calls %s, which is not in openAPIMountCalls: add it to openAPIMountCalls and mountOpenAPIRoutes in api/cmd/openapi_routes_test.go", m)
		}
	}
	for m := range want {
		if !got[m] {
			t.Errorf("openAPIMountCalls lists %s, but main.go no longer calls it: remove it from openAPIMountCalls and mountOpenAPIRoutes", m)
		}
	}
}
