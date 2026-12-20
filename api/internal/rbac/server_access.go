package rbac

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// RetiredCollaborators directs authorized clients to the same workload
// placement. An unqualified successor could select a local namesake.
func RetiredCollaborators(w http.ResponseWriter, cluster, namespace, name string) {
	query := url.Values{"cluster": {cluster}, "namespace": {namespace}}
	link := "/servers/" + url.PathEscape(name) + "/access/members?" + query.Encode()
	w.Header().Set("Link", "<"+link+">; rel=\"successor-version\"")
	http.Error(w, "Collaborator assignments have been retired. Use this server's access members endpoint.", http.StatusGone)
}

func serverRuntimeReady(rt *access.Runtime) bool {
	return rt != nil && rt.Registry != nil && rt.Store != nil && rt.Store.DB != nil
}

// A stream may outlive the initial middleware call. Only the original
// request's runtime, principal and credential may recheck its decision.
// Derived timeout and stream contexts keep these values.
func pinServerCaller(ctx context.Context, rt *access.Runtime, id int64) func(context.Context) bool {
	store, reg := rt.Store, rt.Registry
	user := auth.UserFromContext(ctx)
	mcp, isMCP := auth.MCPTokenFromContext(ctx)
	sftp, isSFTP := auth.SFTPCallerFromContext(ctx)
	return func(check context.Context) bool {
		activeMCP, hasMCP := auth.MCPTokenFromContext(check)
		activeSFTP, hasSFTP := auth.SFTPCallerFromContext(check)
		return check.Err() == nil && access.RuntimeFrom(check) == rt && serverRuntimeReady(rt) && rt.Store == store && rt.Registry == reg &&
			user != nil && user.ID == id && id > 0 && auth.UserFromContext(check) == user &&
			hasMCP == isMCP && activeMCP == mcp && hasSFTP == isSFTP && activeSFTP == sftp
	}
}

// MiddlewareWithServerAccess uses the live UID policy for server dispatch.
// Handlers for projected collections authorize each returned UID.
func MiddlewareWithServerAccess(rt *access.Runtime, files *FileChecker, auditors ...*audit.Auditor) func(http.Handler) http.Handler {
	if !serverRuntimeReady(rt) {
		return func(http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				httperr.WriteMessage(w, r, messages.New("server.forbidden", nil))
			})
		}
	}
	store, reg := rt.Store, rt.Registry
	var auditor *audit.Auditor
	if len(auditors) > 0 {
		auditor = auditors[0]
	} else {
		auditor = audit.New(store)
	}
	return func(next http.Handler) http.Handler {
		fleet := MiddlewareWithFiles(reg, files)(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := access.WithRuntime(r.Context(), rt)
			r = r.WithContext(ctx)
			u := auth.UserFromContext(ctx)
			if u == nil {
				httperr.WriteMessage(w, r, messages.New("server.common.unauthenticated", nil))
				return
			}
			if u.ID <= 0 || !serverRuntimeReady(rt) || rt.Store != store || rt.Registry != reg {
				httperr.WriteMessage(w, r, messages.New("server.forbidden", nil))
				return
			}
			if !scope.ValidTargetQuery(r) {
				httperr.WriteMessage(w, r, messages.New("server.bad_request", nil))
				return
			}
			if matched, allowed := settingsRoute(u, r); matched {
				if !allowed {
					if unknownConfigWrite(u, r) {
						httperr.WriteMessage(w, r, messages.New("server.config.unknown_section", nil))
					} else {
						httperr.WriteMessage(w, r, messages.New("server.forbidden", nil))
					}
					return
				}
				next.ServeHTTP(w, r)
				return
			}
			if cluster, required := sftpManagementRoute(r.Method, r.URL.Path); cluster != "" {
				dispatchSFTPManagement(w, r, next, rt, u, cluster, required)
				return
			}
			if key, registration := registrationRoute(r.Method, r.URL.Path); key != "" {
				dispatchRegistration(w, r, next, rt, u, key, registration)
				return
			}
			if matched, allowed := InfrastructureRoute(u, r); matched {
				if !allowed {
					httperr.WriteMessage(w, r, messages.New("server.forbidden", nil))
					return
				}
				attributeInfrastructure(r, rt)
				next.ServeHTTP(w, r)
				return
			}
			if r.Method == "GET" && r.URL.Path == "/events" {
				dispatchEvents(w, r, next, rt.Registry)
				return
			}
			if r.Method == "GET" && (r.URL.Path == "/servers" || r.URL.Path == "/servers/") {
				next.ServeHTTP(w, r)
				return
			}
			if recoveryRoute(r.Method, r.URL.Path) {
				if r.URL.Path == "/restores:upload" || strings.HasSuffix(r.URL.Path, ":download") {
					binding, err := archiveBinding(r, rt, u.ID)
					if err != nil {
						if errors.Is(err, errArchiveTarget) {
							httperr.WriteMessage(w, r, messages.New("server.bad_request", nil))
						} else if errors.Is(err, errArchiveForbidden) {
							http.Error(w, "forbidden", http.StatusForbidden)
						} else {
							http.NotFound(w, r)
						}
						return
					}
					r = r.WithContext(access.WithBinding(auth.WithStreamPolicy(ctx, ""), binding))
				}
				next.ServeHTTP(w, r)
				return
			}
			name, _, _, named := parseServerPath(r.URL.Path)
			if !named {
				fleet.ServeHTTP(w, r)
				return
			}
			ns, err := scope.Resolve(r)
			if err != nil {
				httperr.Write(w, r, err)
				return
			}
			cl := scope.RequestedCluster(r)
			duty, capture := captureDuty(r, u, name, cl, ns)
			captureFile := capture && r.Method == http.MethodGet && r.URL.Path == "/servers/"+name+":capture-file"
			// A revalidation may be using a previously opened transport.
			// Reusing object UIDs on a different client cannot keep it alive.
			var pin kube.WorkloadClientPin
			if rt.Registry != nil {
				pin = rt.Registry.PinWorkloadClient(cl)
			}
			recordDenial := func(reason string, status int) bool {
				return !capture || recordCaptureDenial(w, r, auditor, name, reason, status)
			}
			server, err := rt.Resolve(ctx, cl, ns, name)
			if err != nil || !pin.Current(rt.Registry, cl) {
				if recordDenial("server_not_found", http.StatusNotFound) {
					writeHidden(w, r, name)
				}
				return
			}
			snap, err := access.Load(ctx, rt.Store, u.ID, server.Target)
			if err != nil {
				httperr.WriteMessage(w, r, messages.New("server.generic.503", nil))
				return
			}
			view := access.Request{Action: "server.view", Operation: access.Projection("server.view")}
			gates := server.Gates(ctx)
			captureView := capture && (InfrastructureAllowed(u, cl, ns, "captures:server:read", "captures:manage") || InfrastructureAllowed(u, cl, ns, "captures:node:read", "captures:manage"))
			visible := func(s access.Snapshot, g access.Gates) bool {
				if captureView {
					return s.CaptureView(g)
				}
				return s.Decide(view, g).Status == access.Permitted
			}
			if !visible(snap, gates) {
				if recordDenial("server_unavailable", http.StatusNotFound) {
					writeHidden(w, r, name)
				}
				return
			}
			if expected := r.Header.Values("X-Gameplane-Server-UID"); len(expected) != 0 && (len(expected) != 1 || expected[0] != server.Target.UID) {
				http.Error(w, "server identity changed", http.StatusConflict)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/ws/servers/") {
				// Browser WebSocket upgrades cannot carry X-Gameplane-Server-UID.
				expected := r.URL.Query()["expectedUID"]
				if len(expected) != 0 && (len(expected) != 1 || expected[0] != server.Target.UID) {
					http.Error(w, "server identity changed", http.StatusConflict)
					return
				}
			}
			ops, dispatch := serverRoute(r, name)
			var install *contentIntent
			if dispatch == "typed" && r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/mods/install") {
				install = &contentIntent{}
				ctx = context.WithValue(ctx, contentIntentKey{}, install)
			}
			var replay bool
			setupLogs := r.Method == http.MethodGet && r.URL.Path == "/servers/"+name+"/logs/pod/history" && snap.FullBaselineRead()
			if len(ops) == 1 && ops[0].Action == "logs.live" {
				// Replay is optional, even when the client asks for it. Bind any
				// history or setup access we use to the same rechecks as live output.
				history := access.Request{Action: "logs.history", Operation: access.Projection("logs.history")}
				if snap.Decide(history, gates).Status == access.Permitted {
					setupLogs = strings.HasSuffix(ops[0].Operation.Name, "/logs/pod") &&
						r.URL.Query().Get("from") != "end" && snap.FullBaselineRead()
					ops = append(ops, history)
					replay = true
				}
			}
			permitted := func(s access.Snapshot, srv access.Server, check context.Context) bool {
				g := srv.Gates(check)
				if !visible(s, g) || setupLogs && !s.FullBaselineRead() {
					return false
				}
				switch dispatch {
				case "personal-share":
					if s.Target.OwnerID != s.UserID || !s.OwnerAuthority(g) {
						return false
					}
				case "owner", "retired":
					if !s.OwnerAuthority(g) {
						return false
					}
				case "full-write":
					if !s.HasFleet("servers:write") {
						return false
					}
				case "deny":
					return false
				}
				for _, op := range ops {
					if (op.Action == "content.upload" || op.Action == "content.remove" ||
						op.Operation.Name == "GET /servers/{name}/mods") && !server.SameContentPolicy(srv) {
						return false
					}
					if s.Decide(op, g).Status != access.Permitted {
						return false
					}
				}
				return true
			}
			if !permitted(snap, server, ctx) {
				if recordDenial("forbidden", http.StatusForbidden) {
					httperr.WriteMessage(w, r, messages.New("server.forbidden", nil))
				}
				return
			}
			if dispatch == "retired" {
				RetiredCollaborators(w, cl, ns, name)
				return
			}
			sameCaller := pinServerCaller(ctx, rt, snap.UserID)
			if r.Method == http.MethodGet && len(ops) > 0 && (ops[0].Action == "console.send" || strings.HasPrefix(ops[0].Action, "logs.")) {
				ctx = context.WithValue(ctx, logDispatchKey{}, logDispatch{
					path: r.URL.Path, query: r.URL.RawQuery, pin: pin, sameCaller: sameCaller, replay: replay, setup: setupLogs,
				})
			}
			fileRoute := dispatch == "fleet" && strings.HasPrefix(r.URL.Path, "/servers/"+name+"/files/")
			load := access.ReloadForCaller
			if caller, sftp := auth.SFTPCallerFromContext(ctx); fileRoute && sftp && caller.SessionID > 0 {
				// SFTP validates the original session separately at handoff and
				// on every stream tick. ReloadForCaller is for browsers and MCP.
				load = access.Load
			}
			reload := func(check context.Context) (access.Binding, bool) {
				if !sameCaller(check) || !pin.Current(reg, cl) {
					return access.Binding{}, false
				}
				var live access.Server
				var err error
				if auth.StreamTick(check) {
					live, err = rt.RefreshStream(check, pin, server)
				} else {
					live, err = rt.Resolve(check, cl, ns, name)
				}
				if err != nil || live.Target.UID != server.Target.UID || live.Target.NamespaceUID != server.Target.NamespaceUID || live.Target.RegistrationUID != server.Target.RegistrationUID {
					return access.Binding{}, false
				}
				current, err := load(check, rt.Store, snap.UserID, live.Target)
				if err != nil || !permitted(current, live, check) || !pin.Current(rt.Registry, cl) ||
					install != nil && !install.permits(check, server, live, current) || check.Err() != nil {
					return access.Binding{}, false
				}
				return access.Binding{Server: live, Snapshot: current}, true
			}
			binding := access.Binding{Server: server, Snapshot: snap, Revalidate: func(check context.Context, id int64) bool {
				if id != snap.UserID {
					return false
				}
				_, ok := reload(check)
				return ok
			}}
			if fileRoute || captureFile || dispatch == "owner" || dispatch == "personal-share" || r.URL.Path == "/servers/"+name ||
				r.URL.Path == "/servers/"+name+":tunnel-credentials" ||
				r.Method == http.MethodGet && (r.URL.Path == "/servers/"+name+"/template" || r.URL.Path == "/servers/"+name+"/access") {
				binding.ReadCurrent = reload
			}
			ctx = access.WithBinding(auth.WithStreamPolicy(ctx, ""), binding)
			r = r.WithContext(ctx)
			if capture {
				if !duty.Server && !duty.Node {
					if recordDenial("forbidden", http.StatusForbidden) {
						httperr.WriteMessage(w, r, messages.New("server.forbidden", nil))
					}
					return
				}
				if captureFile {
					pinned, ok := bindCaptureDownload(ctx, binding, rt, pin.Client(), &duty, r.URL.Query()["id"])
					if !ok {
						if recordDenial("not_found", http.StatusNotFound) {
							writeHidden(w, r, name)
						}
						return
					}
					ctx = access.WithBinding(ctx, pinned)
				}
				audit.Attribute(ctx, scope.WorkloadIdentity{Cluster: cl, Namespace: ns, RegistrationUID: server.Target.RegistrationUID, NamespaceUID: server.Target.NamespaceUID}, "capture"+strings.TrimPrefix(r.URL.Path, "/servers/"+name+":capture"), name)
				next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, captureKey{}, duty)))
				return
			}
			// These actions address only the resolved server. Indirect actions,
			// generic writes and membership changes may have other subjects.
			if len(ops) == 1 {
				switch ops[0].Action {
				case "power.start", "power.stop", "power.restart", "power.wake", "logs.download":
					audit.AttributeServer(ctx, scope.WorkloadIdentity{Cluster: cl, Namespace: ns, RegistrationUID: server.Target.RegistrationUID, NamespaceUID: server.Target.NamespaceUID}, ops[0].Action, name, server.Target.UID)
				}
			}
			if dispatch == "fleet" {
				fleet.ServeHTTP(w, r)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

type logDispatchKey struct{}

type logDispatch struct {
	path, query   string
	pin           kube.WorkloadClientPin
	replay, setup bool
	sameCaller    func(context.Context) bool
}

func admittedLog(ctx context.Context) logDispatch {
	d, ok := ctx.Value(logDispatchKey{}).(logDispatch)
	b, bound := access.ServerFrom(ctx)
	u := auth.UserFromContext(ctx)
	rt := access.RuntimeFrom(ctx)
	if !ok || !bound || b.Revalidate == nil || u == nil || u.ID != b.Snapshot.UserID ||
		rt == nil || d.sameCaller == nil || !d.sameCaller(ctx) || !d.pin.Current(rt.Registry, b.Server.Target.Cluster) {
		return logDispatch{}
	}
	return d
}

// LogClient returns the workload client pinned for this exact log or console
// request. A different operation's binding cannot authorize a stream.
func LogClient(r *http.Request) *kube.Client {
	d := admittedLog(r.Context())
	if r.Method != http.MethodGet || r.URL.Path != d.path || r.URL.RawQuery != d.query {
		return nil
	}
	return d.pin.Client()
}

// LogReplayAllowed reports whether a live stream also admitted log history.
func LogReplayAllowed(ctx context.Context) bool { return admittedLog(ctx).replay }

// SetupLogsAllowed requires a baseline read grant bound to the same rechecks.
func SetupLogsAllowed(ctx context.Context) bool { return admittedLog(ctx).setup }

// Body-dependent child mutations are checked after decoding. Limit this
// path to the exact resource handlers that perform UID authorization.
func recoveryRoute(method, path string) bool {
	path = strings.TrimSuffix(path, "/")
	if path == "/restores:upload" {
		return method == "POST"
	}
	kind, name, detail := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	if access.RecoveryKind(kind) != kind || kind == "" {
		return false
	}
	if !detail {
		return method == "GET" || method == "POST"
	}
	if name == "" || strings.Contains(name, "/") {
		return false
	}
	if strings.Contains(name, ":") {
		return kind == "backups" && method == "GET" && strings.HasSuffix(name, ":download") || kind == "restores" && method == "POST" && strings.HasSuffix(name, ":confirm")
	}
	return method == "GET" || method == "PUT" || method == "DELETE"
}

func writeHidden(w http.ResponseWriter, r *http.Request, name string) {
	httperr.Write(w, r, apierrors.NewNotFound(kube.GVRs["servers"].GroupResource(), name))
}

// The server and its child must be read through the same live client. A
// registration refresh must not splice two lookups into a single transfer.
func currentTransferClient(rt *access.Runtime, cluster string, pinned *kube.Client) bool {
	if !serverRuntimeReady(rt) {
		return false
	}
	current, ok := rt.Registry.Get(cluster)
	return ok && current == pinned && pinned != nil && pinned.Dynamic != nil
}

// serverRoute returns checks that can be made before reading the request
// body. Typed handlers check every selected field/action before dispatch.
func serverRoute(r *http.Request, name string) ([]access.Request, string) {
	path := r.URL.Path
	ws := strings.HasPrefix(path, "/ws/")
	path = strings.TrimPrefix(path, "/ws")
	tail := strings.TrimPrefix(path, "/servers/"+name)
	method := r.Method
	if tail == "" {
		switch method {
		case "GET", "HEAD":
			return nil, "dispatch"
		case "DELETE":
			return nil, "owner"
		case "PUT":
			return nil, "full-write"
		}
	}
	if method == "POST" && (tail == ":wipe-data" || tail == ":transfer") || method == "GET" && tail == "/access/transfer-options" {
		return nil, "owner"
	}
	if method == "PUT" && tail == ":collaborators" {
		return nil, "retired"
	}
	if method == "POST" && (tail == ":start" || tail == ":stop" || tail == ":restart" || tail == ":wake") {
		return []access.Request{{Action: "power." + tail[1:], Operation: sa.Operation{Transport: "HTTP", Name: "POST /servers/{name}" + tail}}}, "dispatch"
	}
	if tail == "/access/members" || strings.HasPrefix(tail, "/access/members/") {
		return []access.Request{{Action: "members.view", Operation: access.Projection("members.view")}}, "typed"
	}
	if (method == "GET" && tail == "/template") || tail == "/access" || strings.HasPrefix(tail, "/access/") || strings.HasPrefix(tail, "/settings/") {
		return nil, "typed"
	}
	op := sa.Operation{Transport: "HTTP", Name: method + " /servers/{name}" + tail}
	if ws {
		op = sa.Operation{Transport: "WebSocket", Name: "/ws/servers/{name}" + tail}
	}
	switch {
	case ws && (tail == "/console" || tail == "/console-pty"):
		return []access.Request{{Action: "console.send", Operation: op}}, "dispatch"
	case ws && (tail == "/logs" || tail == "/logs/pod"):
		return []access.Request{{Action: "logs.live", Operation: op}}, "dispatch"
	case method == "GET" && tail == "/logs/download":
		return []access.Request{{Action: "logs.download", Operation: op}}, "dispatch"
	case method == "GET" && (tail == "/logs/history" || tail == "/logs/pod/history" || tail == "/logs/pod/tail"):
		return []access.Request{{Action: "logs.history", Operation: op}}, "dispatch"
	case (method == "GET" && (tail == "/players" || tail == "/players/" || tail == "/players/banned" || tail == "/players/operators" || tail == "/players/whitelist" || tail == "/status")) ||
		(method == "POST" && (tail == "/actions/run" || tail == "/players/kick" || tail == "/players/ban" || tail == "/players/unban" || tail == "/players/whitelist/add" || tail == "/players/whitelist/remove")):
		return nil, "typed"
	case tail == ":tunnel-credentials":
		if method == "GET" {
			return []access.Request{{Action: "settings.networking.view", Selector: sa.Selector{Field: "tunnel.credentials"}, Operation: op}}, "dispatch"
		}
		if method == "PUT" {
			return []access.Request{{Action: "tunnelCredentials.replace", Operation: op}}, "dispatch"
		}
		if method == "DELETE" {
			return []access.Request{{Action: "tunnelCredentials.remove", Operation: op}}, "dispatch"
		}
	case method == "GET" && (tail == "/mods" || tail == "/mods/ids" || tail == "/modpack"):
		return []access.Request{{Action: "content.view", Operation: op}}, "dispatch"
	case method == "GET" && tail == "/mods/updates":
		return []access.Request{{Action: "content.view", Operation: access.Projection("content.view")}, {Action: "content.browse", Operation: op}}, "dispatch"
	case method == "GET" && (tail == "/mods/registry/providers" || tail == "/mods/registry/search"):
		return []access.Request{{Action: "content.browse", Operation: op}}, "dispatch"
	case method == "GET" && strings.HasPrefix(tail, "/mods/registry/projects/"):
		pieces := strings.Split(strings.TrimPrefix(tail, "/mods/registry/projects/"), "/")
		if len(pieces) == 2 && pieces[0] != "" && (pieces[1] == "versions" || pieces[1] == "modpack") {
			op.Name = "GET /servers/{name}/mods/registry/projects/{project}/" + pieces[1]
			return []access.Request{{Action: "content.browse", Operation: op}}, "dispatch"
		}
	case method == "POST" && tail == "/mods/upload":
		return []access.Request{{Action: "content.upload", Operation: op}}, "dispatch"
	case method == "DELETE" && tail == "/mods":
		return []access.Request{{Action: "content.remove", Operation: op}}, "dispatch"
	// Validate read duties before resolving provider availability, returning
	// an ID list revision or otherwise inspecting the requested mutation.
	// The handlers authorize the exact diff and its effects after decoding.
	case method == "POST" && tail == "/modpack":
		return []access.Request{
			{Action: "content.view", Operation: access.Projection("content.view")},
			{Action: "content.browse", Operation: access.Projection("content.browse")},
		}, "typed"
	case method == "DELETE" && tail == "/modpack" || method == "PUT" && tail == "/mods/ids":
		return []access.Request{{Action: "content.view", Operation: access.Projection("content.view")}}, "typed"
	case method == "POST" && tail == "/mods/install":
		return nil, "typed"
	case method == "GET" && tail == "/activity":
		return []access.Request{{Action: "activity.view", Operation: op}}, "dispatch"
	case method == "GET" && tail == "/pods":
		return []access.Request{{Action: "server.view", Operation: op}}, "dispatch"
	case method == "GET" && tail == "/events":
		return []access.Request{{Action: "events.view", Operation: op}}, "dispatch"
	case method == http.MethodPost && tail == ":clone":
		return nil, "typed"
	case (method == http.MethodGet || method == http.MethodPost) && (tail == ":shares" || tail == ":shares/"):
		return nil, "personal-share"
	case (method == http.MethodPatch || method == http.MethodDelete) && strings.HasPrefix(tail, "/shares/"):
		return nil, "personal-share"
	case strings.HasPrefix(tail, ":capture"):
		return nil, "fleet"
	case strings.HasPrefix(tail, "/files/"):
		return nil, "fleet"
	case method == "GET" && tail == "/capabilities":
		return nil, "typed"
	}
	return nil, "deny"
}
