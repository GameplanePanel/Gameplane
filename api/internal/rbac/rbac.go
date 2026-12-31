// Package rbac enforces permission-based access control on API routes.
//
// Roles are named sets of permissions (see catalog.go); users are bound
// to roles per namespace ("*" = cluster-wide). The rule table below maps
// each request to the single permission required to perform it, and the
// middleware checks the caller's resolved permission set — within the
// request's target namespace for namespaced permissions, cluster-wide
// for the rest. The built-in admin/operator/viewer roles are seeded so
// this reproduces the historical role matrix exactly.
//
// Ownership grants apply to the concrete live server. Retired collaborator
// annotations grant no permissions.
package rbac

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// ServerFetcher resolves the live owner of a GameServer and lists registered
// cluster IDs for the request's cluster selector. Without a fetcher, cluster
// validation uses scope.DefaultCluster and no owner grant is available.
// *kube.Registry satisfies this.
type ServerFetcher interface {
	GetServer(ctx context.Context, cluster, ns, name string) (*unstructured.Unstructured, error)
	IDs() []string
}

// Built-in role names. Custom roles may take any other (valid) name.
const (
	RoleAdmin    = "admin"
	RoleOperator = "operator"
	RoleViewer   = "viewer"
)

// Ownership role constants for server access fallback.
const (
	roleOwner = iota
	roleNone
)

// Middleware resolves the route, cluster and namespace before checking the
// caller's permissions. Without a policy runtime, the adapter also recognizes
// ownership on the concrete live server for eligible operations. Transfer,
// wipe and deletion require ownership or administrative authority at that
// target. An unmatched route or malformed server path is denied.
func Middleware(fetch ServerFetcher) func(http.Handler) http.Handler {
	return MiddlewareWithFiles(fetch, NewFileAccess(fetch, nil))
}

// MiddlewareWithFiles is Middleware with the server file routes authorized by files (see
// fileaccess.go). Every other route keeps the rule table. A nil files is replaced by
// NewFileAccess(fetch, nil).
func MiddlewareWithFiles(fetch ServerFetcher, files *FileChecker) func(http.Handler) http.Handler {
	if files == nil {
		files = NewFileAccess(fetch, nil)
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			u := auth.UserFromContext(req.Context())
			if u == nil {
				httperr.WriteMessage(w, req, messages.New("server.common.unauthenticated", nil))
				return
			}
			if !scope.ValidTargetQuery(req) {
				httperr.WriteMessage(w, req, messages.New("server.bad_request", nil))
				return
			}
			if workloadRouteCandidate(u, req.Method, req.URL.Path) || sftpDutyRoute(u, req.Method, req.URL.Path) {
				next.ServeHTTP(w, req)
				return
			}
			if action, server, isFile := FileActionForRoute(req.Method, req.URL.Path); isFile {
				serveFileRoute(w, req, next, fetch, files, u, action, server)
				return
			}
			r, ok := match(req.Method, req.URL.Path)
			if !ok {
				httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
				return
			}
			if r.perm == "" { // any authenticated user
				next.ServeHTTP(w, req)
				return
			}
			// The control-plane namespace is not a game namespace, so
			// scope.Resolve would refuse it. Pods and events there need the
			// admin wildcard on the local cluster instead.
			if isControlPlaneRead(req) {
				if scope.RequestedCluster(req) != scope.DefaultCluster || !u.Can("*", true, scope.DefaultCluster, scope.ControlPlaneNamespace) {
					httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
					return
				}
				next.ServeHTTP(w, req)
				return
			}
			ns := ""
			cl := scope.DefaultCluster
			if clusterInventoryRead(req.Method, req.URL.Path) || strings.HasPrefix(req.URL.Path, "/modules") || strings.HasPrefix(req.URL.Path, "/templates") {
				// Authorize before discovery, including registered clusters whose
				// credentials could not load. The handler validates registration.
				cl = scope.RequestedCluster(req)
			}
			if Namespaced(r.perm) {
				resolved, err := scope.Resolve(req)
				if err != nil {
					httperr.WriteMessage(w, req, messages.New("server.common.namespace_not_permitted", nil))
					return
				}
				ns = resolved
				// rbac.Middleware must be mounted with a non-nil fetcher: cluster gating
				// for namespaced perms depends on resolving cl here, so a nil fetcher
				// would leave cl at the default cluster while a handler could dispatch elsewhere.
				if fetch != nil {
					resolvedCluster, err := scope.ResolveCluster(req, fetch)
					if err != nil {
						httperr.WriteMessage(w, req, messages.New("server.cluster_forbidden", nil))
						return
					}
					cl = resolvedCluster
				}
			}
			if !allow(u, req.Method, req.URL.Path, cl, ns) {
				// Check the live owner for eligible namespaced server permissions.
				if Namespaced(r.perm) && fetch != nil &&
					(r.perm == "servers:read" || r.perm == "servers:write" || r.perm == "servers:console") {
					name, _, isExact, ok := parseServerPath(req.URL.Path)
					if ok {
						// Generic server mutations on the exact server object (e.g. PUT /servers/{name})
						// are denied on ownership fallback. Full-object server updates
						// require explicit servers:write permission. Only GET (read) and DELETE
						// (owner-only deletion) are permitted on the exact server path.
						// Sub-resource writes (files, players, mods) continue through ownership fallback.
						if isExact && req.Method != http.MethodGet && req.Method != http.MethodHead && req.Method != http.MethodDelete {
							httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
							return
						}
						if ctx, granted := bindServerGrant(req.Context(), fetch, cl, ns, name, u.ID); granted {
							next.ServeHTTP(w, req.WithContext(ctx))
							return
						}
					}
				}
				// FR-021 (spec 037): a token caller with no grant at all on the
				// cluster gets the same answer as for an unknown cluster ID.
				if _, isToken := auth.MCPTokenFromContext(req.Context()); isToken && !u.CanDiscoverCluster(cl) {
					httperr.WriteMessage(w, req, messages.New("server.cluster_forbidden", nil))
					return
				}
				httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
				return
			}
			if IsSystemLogRequest(req) || (req.URL.Path == "/admin/audit/export" && req.Method == http.MethodGet) {
				req = req.WithContext(auth.WithStreamPolicy(req.Context(), r.perm))
			}
			// Owner-only server operations need the server's owner or an
			// admin ("*" in the resolved cluster and namespace), even when
			// the caller holds the route's namespace permission.
			if Namespaced(r.perm) && !u.Can("*", true, cl, ns) {
				if name, verb, isExact, ok := parseServerPath(req.URL.Path); ok && ownerOnlyOperation(req.Method, verb, isExact) {
					ctx, granted := bindServerGrant(req.Context(), fetch, cl, ns, name, u.ID)
					if !granted {
						httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
						return
					}
					// This grant still depends on owning this exact object, even
					// though the namespace permission check already passed.
					req = req.WithContext(ctx)
				}
			}
			next.ServeHTTP(w, req)
		})
	}
}

// IsSystemLogRequest includes both a bounded tail and the follow stream.
// A slow tail can also outlive the session that opened it.
func IsSystemLogRequest(req *http.Request) bool {
	return req.Method == http.MethodGet && strings.HasPrefix(req.URL.Path, "/admin/system-logs/")
}

// serveFileRoute authorizes one /servers/{name}/files route through files. The refusal answers
// match the rule-table path: namespace and cluster first, then server.forbidden, except that an
// MCP token with no grant on the cluster gets server.cluster_forbidden.
func serveFileRoute(w http.ResponseWriter, req *http.Request, next http.Handler, fetch ServerFetcher, files *FileChecker, u *auth.User, action FileAction, server string) {
	ns, err := scope.Resolve(req)
	if err != nil {
		httperr.WriteMessage(w, req, messages.New("server.common.namespace_not_permitted", nil))
		return
	}
	cl := scope.DefaultCluster
	if fetch != nil {
		// rbac.Middleware must be mounted with a non-nil fetcher: the cluster gates the
		// permission check, so resolving it here keeps the check on the cluster that serves the request.
		cl, err = scope.ResolveCluster(req, fetch)
		if err != nil {
			httperr.WriteMessage(w, req, messages.New("server.cluster_forbidden", nil))
			return
		}
	}
	ctx := req.Context()
	if b, ok := access.ServerFrom(ctx); ok {
		ctx, err = bindFileRequest(ctx, req, b, action)
	} else {
		ctx, err = files.AllowBound(ctx, u, action, FileTarget{Cluster: cl, Namespace: ns, Server: server})
	}
	if err != nil {
		if _, isToken := auth.MCPTokenFromContext(req.Context()); isToken && !u.CanDiscoverCluster(cl) {
			httperr.WriteMessage(w, req, messages.New("server.cluster_forbidden", nil))
			return
		}
		httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
		return
	}
	if _, isSFTP := auth.SFTPCallerFromContext(req.Context()); isSFTP {
		// SFTP rows name the file target (spec 040 FR-020); the path is a query parameter on these routes.
		q := req.URL.Query()
		// Link routes name a second path, the link's target: record it too.
		t := cl + "/" + ns + "/" + server + " " + q.Get("path")
		if target := q.Get("target"); target != "" {
			t += " -> " + target
		}
		auth.SetAuditTarget(req.Context(), t)
		// The daemon already holds the metadata from a recent listing.
		// Only a full, UID-bound stat decision can authorize its reuse.
		// Operation probes still need the actual object at the agent.
		if action == FileStat && strings.HasSuffix(req.URL.Path, "/files/stat") &&
			q.Get("listed") == "1" && len(q["listed"]) == 1 && !q.Has("intent") && len(q["path"]) == 1 {
			if _, bound := BoundFilePolicy(ctx); bound {
				w.Header().Set("Cache-Control", "no-store")
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
	}
	next.ServeHTTP(w, req.WithContext(ctx))
}

// rule maps a request shape to the permission required to perform it.
// The first matching rule wins. method "" matches any method; segment ""
// matches any first path segment; prefix/suffix narrow further when a
// first segment isn't specific enough (e.g. /admin/audit vs /admin/config,
// or the write-capable WS /console vs the read-only logs tail).
type rule struct {
	method  string
	segment string
	prefix  string // strings.HasPrefix(path, prefix)
	suffix  string // strings.HasSuffix(path, suffix)
	// contains narrows a rule to paths with this substring in the middle
	// (e.g. /users/{id}/sftp/keys/{keyId}), where prefix and suffix cannot.
	contains string
	perm     string // required permission; "" = any authenticated user
}

var rules = []rule{
	// Each handler checks the protected primary identity in the current SQL snapshot.
	{method: "GET", segment: "access", prefix: "/access/roles", perm: "*"},
	{method: "GET", segment: "access", prefix: "/access/blocks", perm: "*"},
	{method: "GET", segment: "access", prefix: "/access/templates/", perm: "*"},
	{method: "POST", segment: "access", prefix: "/access/templates/", perm: "*"},
	{method: "PUT", segment: "access", prefix: "/access/templates/", perm: "*"},
	{method: "GET", segment: "access", prefix: "/access/people/", perm: "*"},
	{method: "GET", segment: "access", prefix: "/access/review", perm: "*"},
	{method: "POST", segment: "access", prefix: "/access/review/", perm: "*"},
	{method: "PUT", segment: "access", prefix: "/access/review/", perm: "*"},
	{method: "PUT", segment: "access", prefix: "/access/blocks/", perm: "*"},
	{method: "POST", segment: "access", prefix: "/access/blocks/", perm: "*"},
	{method: "PUT", segment: "access", prefix: "/access/roles/", perm: "*"},
	{method: "POST", segment: "access", prefix: "/access/roles/", perm: "*"},
	// Fleet handlers filter every scope and object themselves, including
	// individually assigned or owned servers. No collection-wide grant is inferred.
	{method: "GET", segment: "fleet", suffix: "/fleet/servers", perm: ""},
	{method: "GET", segment: "fleet", suffix: "/fleet/backups", perm: ""},
	{method: "GET", segment: "fleet", suffix: "/fleet/schedules", perm: ""},
	{method: "GET", segment: "fleet", suffix: "/fleet/restores", perm: ""},
	{method: "GET", segment: "fleet", suffix: "/fleet/inventory", perm: ""},
	{method: "GET", segment: "fleet", suffix: "/fleet/placements", perm: ""},
	// Own profile: every authenticated user reads /users/me and their own
	// servers (/users/me/servers), and reads/writes/resets their own theme
	// preferences (feature 016), and sets their own language (spec 019).
	// The rest of /users is gated; must precede
	// the segment-wide users rules.
	{method: "GET", segment: "users", suffix: "/users/me", perm: ""},
	{method: "GET", segment: "users", suffix: "/users/me/servers", perm: ""},
	{method: "GET", segment: "users", suffix: "/users/me/preferences", perm: ""},
	{method: "PUT", segment: "users", suffix: "/users/me/preferences", perm: ""},
	{method: "POST", segment: "users", suffix: "/users/me/preferences/reset", perm: ""},
	{method: "PUT", segment: "users", suffix: "/users/me/language", perm: ""},
	// Personal MCP tokens (spec 037): a user manages only their own
	// tokens. Admin reads and revokes of another user's tokens fall to
	// the users:read and users:manage rules below.
	{method: "GET", segment: "users", suffix: "/users/me/mcp-tokens", perm: ""},
	{method: "POST", segment: "users", suffix: "/users/me/mcp-tokens", perm: ""},
	{method: "DELETE", segment: "users", prefix: "/users/me/mcp-tokens/", perm: ""},
	// Personal SFTP credentials (spec 040): the same self-service split as MCP tokens.
	{method: "GET", segment: "users", suffix: "/users/me/sftp", perm: ""},
	{method: "PUT", segment: "users", suffix: "/users/me/sftp/login-name", perm: ""},
	{method: "POST", segment: "users", suffix: "/users/me/sftp/keys", perm: ""},
	{method: "DELETE", segment: "users", prefix: "/users/me/sftp/keys/", perm: ""},
	{method: "POST", segment: "users", suffix: "/users/me/sftp/password", perm: ""},
	{method: "DELETE", segment: "users", suffix: "/users/me/sftp/password", perm: ""},
	// Installed themes (spec 043): a user lists, installs, updates and removes
	// only their own installed theme copies. Every route filters by the caller's
	// user id, so another user's id returns 404 rather than reaching these rules.
	{method: "GET", segment: "users", suffix: "/users/me/themes", perm: ""},
	{method: "POST", segment: "users", suffix: "/users/me/themes", perm: ""},
	{method: "GET", segment: "users", prefix: "/users/me/themes/", perm: ""},
	{method: "POST", segment: "users", prefix: "/users/me/themes/", suffix: "/update", perm: ""},
	{method: "DELETE", segment: "users", prefix: "/users/me/themes/", perm: ""},
	// Admin SFTP view and revokes of another user's credentials (spec 040 US3): users:manage, not users:read.
	// These must precede the generic users rules below.
	{method: "GET", segment: "users", suffix: "/sftp", perm: "users:manage"},
	{method: "DELETE", segment: "users", contains: "/sftp/keys/", perm: "users:manage"},
	{method: "DELETE", segment: "users", suffix: "/sftp/password", perm: "users:manage"},
	{method: "GET", segment: "users", suffix: "/profile", perm: "users:profile:read"},
	{method: "POST", segment: "users", suffix: "/disable", perm: "users:disable"},
	{method: "POST", segment: "users", suffix: "/enable", perm: "users:enable"},
	{method: "GET", segment: "users", perm: "users:read"},
	{segment: "users", perm: "users:manage"},

	// Roles + the permission catalog.
	{method: "GET", segment: "roles", perm: "roles:read"},
	{segment: "roles", perm: "roles:manage"},

	// Admin area. Audit is a read; config splits read vs manage; anything
	// else under /admin defaults to the admin wildcard (fail-closed-ish).
	{method: "GET", segment: "admin", suffix: "/admin/installation", perm: ""},
	{method: "GET", segment: "admin", prefix: "/admin/audit", perm: "audit:read"},
	{method: "GET", segment: "admin", prefix: "/admin/config", perm: "config:read"},
	// Sign-in providers and their role mappings decide who becomes an
	// administrator, so changing them needs the admin wildcard, not
	// config:manage (reads stay on config:read above).
	{segment: "admin", prefix: "/admin/config/auth", perm: "*"},
	{segment: "admin", prefix: "/admin/config", perm: "config:manage"},
	// Notification sink test-sends pair with editing the notifications
	// config section, so they share its manage permission.
	{segment: "admin", prefix: "/admin/notifications", perm: "config:manage"},
	// Identity-provider secrets pair with editing the auth config section,
	// which needs the admin wildcard.
	{segment: "admin", prefix: "/admin/auth", perm: "*"},
	// Mod-registry provider key secrets pair with editing the
	// modRegistries config section.
	{segment: "admin", prefix: "/admin/registries", perm: "config:manage"},
	// Telemetry status and notice (spec 022): reads need config:read, writes
	// config:manage. The notice GET handler itself answers {"pending":false}
	// to callers without config:manage.
	{method: "GET", segment: "admin", prefix: "/admin/telemetry", perm: "config:read"},
	{segment: "admin", prefix: "/admin/telemetry", perm: "config:manage"},
	// Allow root overrides (spec 030) is a per-cluster switch next to the
	// config rules: reads need config:read, the flip needs config:manage.
	{method: "GET", segment: "security-settings", perm: "config:read"},
	{segment: "security-settings", perm: "config:manage"},
	// DNS record managers (spec 046 OD-3): admins only, no new permission.
	// Covers reads and writes under /dns/... (firstSegment matches "dns").
	{segment: "dns", perm: "*"},
	{segment: "admin", perm: "*"},

	// Network capture (feature 003-network-capture-sidecar): admin-only via
	// captures:manage. MUST precede the servers:read rule (below) and the
	// servers:write catch-all (line 184) — firstSegment makes every
	// /servers/{name}:verb path match segment "servers" same as ordinary
	// server CRUD, so an unordered insertion here falls through to
	// servers:write, which the operator role already holds. A reordering
	// that moves these rules after the servers catch-all silently grants
	// capture access to the operator role, defeating FR-005/SC-005.
	{method: "POST", segment: "servers", suffix: ":capture-enable", perm: "captures:manage"},
	{method: "POST", segment: "servers", suffix: ":capture-node-enable", perm: "captures:manage"},
	{method: "POST", segment: "servers", suffix: ":capture-node-disable", perm: "captures:manage"},
	{method: "POST", segment: "servers", suffix: ":capture-disable", perm: "captures:manage"},
	{method: "POST", segment: "servers", suffix: ":capture-start", perm: "captures:manage"},
	{method: "POST", segment: "servers", suffix: ":capture-stop", perm: "captures:manage"},
	{method: "GET", segment: "servers", suffix: ":captures", perm: "captures:manage"},
	{method: "GET", segment: "servers", suffix: ":capture-file", perm: "captures:manage"},
	{method: "GET", segment: "servers", suffix: ":capture", perm: "captures:manage"},
	{method: "DELETE", segment: "servers", suffix: ":capture", perm: "captures:manage"},

	// Namespaced game resources. Reads vs writes; the catch-all GET below
	// never fires for these because the explicit read rule matches first.
	{method: "GET", segment: "servers", perm: "servers:read"},
	{segment: "servers", perm: "servers:write"},
	// Checked by InfrastructureRoute with the permission of POST /servers. This
	// rule keeps the catch-all below from opening the route to every user.
	{method: "GET", segment: "address-pools", perm: "servers:write"},
	{method: "GET", segment: "templates", perm: "templates:read"},
	{segment: "templates", perm: "templates:write"},
	{method: "GET", segment: "backups", perm: "backups:read"},
	{segment: "backups", perm: "backups:write"},
	{method: "GET", segment: "schedules", perm: "schedules:read"},
	{segment: "schedules", perm: "schedules:write"},
	{method: "GET", segment: "restores", perm: "backups:read"},
	// POST /restores:upload is a verb on the collection; firstSegment keeps the
	// verb, so it needs its own rule (spec 041 archive upload).
	{method: "POST", segment: "restores:upload", perm: "backups:restore"},
	{segment: "restores", perm: "backups:restore"},

	// Backup destinations are restic-repo Secrets: reads expose only the
	// (already-public) URL + a hasPassword bool; writes touch credentials.
	{method: "GET", segment: "backup-destinations", perm: "destinations:read"},
	{segment: "backup-destinations", perm: "destinations:manage"},

	// Module install/upgrade/uninstall + source management are cluster-wide.
	{method: "GET", segment: "modules", perm: "modules:read"},
	{segment: "modules", perm: "modules:manage"},

	// Theme catalog (spec 043): any signed-in user browses the cached catalog.
	// Theme sources (URLs, credentials, refresh) are admin-only, and the
	// sources rule must precede the catch-all GET below, which would otherwise
	// let every user read them.
	{method: "GET", segment: "themes", prefix: "/themes/catalog", perm: ""},
	{segment: "themes", prefix: "/themes/sources", perm: "themes:manage"},

	// Cluster reads (nodes, version, storage) vs credential-minting ops.
	{method: "GET", segment: "cluster", perm: "cluster:read"},
	{segment: "cluster", perm: "cluster:manage"},

	// Read-only pod and Kubernetes event routes (spec 037). The
	// control-plane namespace has its own check in Middleware. Server pods
	// (/servers/{name}/pods, /servers/{name}/logs/pod/tail) are covered by
	// the servers read rule above.
	{method: "GET", segment: "pods", perm: "servers:read"},
	{method: "GET", segment: "kube-events", perm: "servers:read"},

	// Storage choices for a new server (spec 052). Only a full writer may name
	// a storage class, so provision-only callers do not get the list.
	{method: "GET", segment: "storage-classes", perm: "servers:write"},

	// Cluster registration (multi-cluster): list/create/delete remote clusters
	// (plural /clusters endpoint).
	// Discovery filters each registration by the caller's grants. Namespace
	// server readers may select their cluster without gaining node inventory.
	// The SFTP endpoint drawer (spec 040) lists addresses and tokens, so its
	// GET needs cluster:manage; it must come before the generic GET below.
	{method: "GET", segment: "clusters", suffix: "/sftp", perm: "cluster:manage"},
	{method: "GET", segment: "clusters", perm: ""},
	{segment: "clusters", perm: "cluster:manage"},

	// Events SSE is a namespaced, multiplexed read. The route needs
	// servers:read; the handler then streams each kind only to callers who
	// hold that kind's own read permission (see ReadPermission).
	{method: "GET", segment: "events", perm: "servers:read"},

	// WebSocket console runs RCON/PTY commands (write-capable, despite the
	// GET upgrade); the logs tail is read-only.
	{method: "GET", segment: "ws", suffix: "/console", perm: "servers:console"},
	{method: "GET", segment: "ws", suffix: "/console-pty", perm: "servers:console"},
	{method: "GET", segment: "ws", perm: "servers:read"},

	// Any other authenticated read of an unlisted path.
	{method: "GET", segment: "", perm: ""},
	{method: "HEAD", segment: "", perm: ""},
}

// firstSegment returns the first path segment, stripping any trailing
// verb suffix ("/servers/foo:start" → "servers").
func firstSegment(path string) string {
	trimmed := strings.TrimPrefix(path, "/")
	if i := strings.IndexByte(trimmed, '/'); i >= 0 {
		return trimmed[:i]
	}
	return trimmed
}

// isControlPlaneRead reports whether a pod or Kubernetes event read targets
// the operator's own namespace (scope.ControlPlaneNamespace).
func isControlPlaneRead(req *http.Request) bool {
	if scope.ControlPlaneNamespace == "" {
		return false
	}
	if seg := firstSegment(req.URL.Path); seg != "pods" && seg != "kube-events" {
		return false
	}
	return strings.TrimSpace(req.URL.Query().Get("namespace")) == scope.ControlPlaneNamespace
}

// match returns the first rule that applies to (method, path).
func match(method, path string) (rule, bool) {
	seg := firstSegment(path)
	for _, r := range rules {
		if r.method != "" && r.method != method {
			continue
		}
		if r.segment != "" && r.segment != seg {
			continue
		}
		if r.prefix != "" && !strings.HasPrefix(path, r.prefix) {
			continue
		}
		if r.suffix != "" && !strings.HasSuffix(path, r.suffix) {
			continue
		}
		if r.contains != "" && !strings.Contains(path, r.contains) {
			continue
		}
		return r, true
	}
	return rule{}, false
}

// serverNameFromPath extracts the GameServer name from a path like
// /servers/{name}, /servers/{name}:verb, /servers/{name}/..., or
// /ws/servers/{name}/... Empty name ⇒ false (list endpoints have no name).
func serverNameFromPath(path string) (string, bool) {
	name, _, _, ok := parseServerPath(path)
	return name, ok
}

// parseServerPath extracts the server name, verb, and whether the path targets
// the exact server object from a path like /servers/{name}, /servers/{name}:verb,
// /servers/{name}/..., or /ws/servers/{name}/...
// Returns (name, verb, isExact, ok) where:
//   - verb is "" if no verb is present
//   - isExact is true when the path is exactly /servers/{name} or /ws/servers/{name}
//   - ok is false if the path has unexpected trailing segments after a verb
func parseServerPath(path string) (string, string, bool, bool) {
	// Normalize to remove leading /
	trimmed := strings.TrimPrefix(path, "/")
	// Handle /ws/servers/... → servers/...
	trimmed = strings.TrimPrefix(trimmed, "ws/")
	// Must start with servers/
	if !strings.HasPrefix(trimmed, "servers/") {
		return "", "", false, false
	}
	rest := strings.TrimPrefix(trimmed, "servers/")
	// Empty rest means /servers (list endpoint)
	if rest == "" {
		return "", "", false, false
	}

	// Find the end of the server name (before / or :)
	nameEndIdx := strings.IndexAny(rest, "/:")
	if nameEndIdx < 0 {
		// No / or :, the rest is the name (exact server object path)
		return rest, "", true, true
	}

	name := rest[:nameEndIdx]
	if name == "" {
		return "", "", false, false
	}

	// Check what follows the name
	if rest[nameEndIdx] == ':' {
		// Extract the verb (everything between : and the next /)
		verbStart := nameEndIdx + 1
		verbEndIdx := strings.IndexByte(rest[verbStart:], '/')
		if verbEndIdx < 0 {
			// No trailing /, the rest is the verb
			verb := rest[verbStart:]
			if verb == "" {
				return "", "", false, false
			}
			return name, verb, false, true
		}
		// Trailing / after verb means trailing segments after verb (invalid, fail closed)
		return "", "", false, false
	}
	// rest[nameEndIdx] == '/', trailing segments without verb (sub-resource path, e.g. /servers/a/files)
	return name, "", false, true
}

// ownerOnlyOperation reports whether a server request is one of the
// owner-only operations: ownership transfer, collaborator edits, data
// wipe, or DELETE of the server object itself.
func ownerOnlyOperation(method, verb string, isExact bool) bool {
	return verb == "transfer" || verb == "collaborators" || verb == "wipe-data" ||
		(method == http.MethodDelete && isExact)
}

// ownershipRole resolves the independently preserved GameServer owner.
func ownershipRole(obj *unstructured.Unstructured, userID int64) int {
	if userID > 0 && obj != nil {
		if owner, ok := parseUserID(obj.GetAnnotations()["gameplane.local/owner-id"]); ok && owner == userID {
			return roleOwner
		}
	}
	return roleNone
}

// parseUserID parses a string as int64 for ownership checks.
func parseUserID(s string) (int64, bool) {
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil
}

// allow is the pure authorization check, factored out for testing. cluster
// is the resolved target cluster; ns is the already-resolved target namespace
// (ignored for cluster-scoped permissions).
func allow(u *auth.User, method, path, cluster, ns string) bool {
	r, ok := match(method, path)
	if !ok {
		return false
	}
	if r.perm == "" {
		return true
	}
	p := strings.TrimSuffix(path, "/")
	if method == http.MethodPost && p == "/roles/permissions/issuance-preview" {
		return u.Can("roles:read", false, "", "") && (u.Can("roles:manage", false, "", "") || u.Can("roles:create", false, "", "") || u.Can("roles:edit", false, "", ""))
	}
	if r.perm == "roles:manage" && (p == "/roles" || strings.HasPrefix(p, "/roles/")) {
		duty := map[string]string{http.MethodPost: "roles:create", http.MethodPatch: "roles:edit", http.MethodDelete: "roles:delete"}[method]
		return duty != "" && u.Can("roles:read", false, "", "") && (u.Can("roles:manage", false, "", "") || u.Can(duty, false, "", ""))
	}
	if method == http.MethodPost && (p == "/users/invitations" || p == "/users/invitations/preview") {
		// Combined account invitations require exact directory lookup as well as the handler’s per-server transfer checks.
		return u.Can("users:lookup", false, "", "") || u.Can("users:read", false, "", "")
	}
	if method == http.MethodGet && p == "/users/invitations/options" {
		return (u.Can("users:invite", false, "", "") || u.Can("users:manage", false, "", "")) &&
			(u.Can("users:lookup", false, "", "") || u.Can("users:read", false, "", ""))
	}
	if p == "/users" && method == http.MethodGet {
		return u.Can("users:list", false, "", "") || u.Can("users:read", false, "", "")
	}
	if p == "/users" && method == http.MethodPost {
		// The create handler distinguishes a pending invitation from an
		// account with a local credential and rechecks after locking.
		return u.Can("users:manage", false, "", "") || u.Can("users:create", false, "", "") || u.Can("users:invite", false, "", "")
	}
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	if len(parts) >= 3 && parts[0] == "users" && parts[1] != "me" {
		switch {
		case len(parts) == 3 && parts[2] == "invitation" && method == http.MethodPost:
			return (u.Can("users:invite", false, "", "") || u.Can("users:manage", false, "", "")) &&
				(u.Can("users:lookup", false, "", "") || u.Can("users:read", false, "", ""))
		case len(parts) == 3 && parts[2] == "reset-password" && method == http.MethodPost:
			return u.Can("users:manage", false, "", "") || u.Can("users:resetPassword", false, "", "")
		case len(parts) == 3 && parts[2] == "mcp-tokens" && method == http.MethodGet:
			return u.Can("users:read", false, "", "") || u.Can("userTokens:read", false, "", "")
		case len(parts) == 4 && parts[2] == "mcp-tokens" && method == http.MethodDelete:
			return u.Can("users:manage", false, "", "") || u.Can("userTokens:revoke", false, "", "")
		}
	}
	if method == http.MethodGet && (p == "/users/lookup" || r.perm == "users:profile:read") {
		return u.Can("users:read", false, "", "") || p == "/users/lookup" && u.Can("users:lookup", false, "", "") || r.perm == "users:profile:read" && u.Can(r.perm, false, "", "")
	}
	if strings.HasPrefix(p, "/users/") && !strings.Contains(strings.TrimPrefix(p, "/users/"), "/") {
		switch method {
		case http.MethodPatch:
			return u.Can("users:manage", false, "", "") || u.Can("users:assignRole", false, "", "") || u.Can("users:edit", false, "", "")
		case http.MethodDelete:
			return u.Can("users:manage", false, "", "") || u.Can("users:delete", false, "", "")
		}
	}
	if clusterInventoryRead(method, path) {
		// Empty namespace allows only cluster-wide grants on this cluster
		// or the wildcard cluster, never grants scoped to a game namespace.
		return u.InventoryOn(cluster).Allows(path)
	}
	return u.Can(r.perm, Namespaced(r.perm), cluster, ns)
}

func clusterInventoryRead(method, path string) bool {
	return method == http.MethodGet && (path == "/cluster" || path == "/cluster/info" || path == "/cluster/stats")
}

// ReadPermission returns the permission the rule table requires for a GET
// of /<segment> (for example "servers" → "servers:read", "restores" →
// "backups:read"). ok is false when no explicit rule covers the segment;
// the catch-all rules do not count. The events stream uses it to send each
// resource kind only to callers who may read that kind.
func ReadPermission(segment string) (perm string, ok bool) {
	r, ok := match(http.MethodGet, "/"+segment)
	if !ok || r.segment == "" {
		return "", false
	}
	return r.perm, true
}
