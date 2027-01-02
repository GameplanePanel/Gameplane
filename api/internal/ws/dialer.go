// Package ws proxies WebSocket connections from the dashboard to the
// agent running in a game pod. Auth to the agent is via mTLS (the API
// loads its client cert from a Secret mounted by the Helm chart).
package ws

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/gatewayprotocol"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/GameplanePanel/gameplane/api/internal/strictjson"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// Mount attaches the WS/file proxy routes under /ws and /servers/:name/files.
func Mount(r chi.Router, reg *kube.Registry, caBundle, clientCert, clientKey string, gatewayOptions ...AgentGatewayOptions) {
	MountWithPlayerNames(r, reg, caBundle, clientCert, clientKey, nil, gatewayOptions...)
}

// MountWithPlayerNames is Mount plus an optional Steam display-name resolver
// for the player list. A nil names resolver leaves the list as raw Steam IDs.
func MountWithPlayerNames(r chi.Router, reg *kube.Registry, caBundle, clientCert, clientKey string, names PlayerNameResolver, gatewayOptions ...AgentGatewayOptions) {
	var k *kube.Client
	if reg != nil {
		k = reg.Default()
	}
	tlsCfg, err := agentTLSConfig(caBundle, clientCert, clientKey)
	if err != nil {
		// Allow startup without mTLS in dev — every request 503s until
		// the chart's mTLS hook populates the Secrets.
		tlsCfg = nil
	}
	var transport agentTransport
	if tlsCfg != nil {
		transport = newDirectAgentTransport(tlsCfg, 0)
	}

	p := &proxy{k: k, transport: transport, stdin: k, playerNames: names, maxUploadBytes: defaultMaxUploadBytes}
	if len(gatewayOptions) > 0 {
		opts := gatewayOptions[0]
		if opts.Caller != nil {
			transport = directTransport(opts.Caller.Transport(), 0)
			p.transport = transport
		}
		p.files = opts.Files
		p.resolveContent = opts.ResolveContent
		if opts.MaxUploadBytes > 0 {
			p.maxUploadBytes = opts.MaxUploadBytes
		}
		if d, ok := transport.(*directAgentTransport); ok && opts.AgentHost != nil {
			d.hostFn = opts.AgentHost
		}
		if opts.Namespace != "" && reg != nil {
			p.gateway = &agentGatewayResolver{registry: reg, namespace: opts.Namespace}
		}
	}
	r.Get("/ws/servers/{name}/console", p.agentWS("/console"))
	r.Get("/ws/servers/{name}/logs", p.agentWS("/logs/tail"))
	r.Get("/servers/{name}/logs/download", p.agentHTTP("/logs/download"))
	r.Get("/servers/{name}/logs/history", p.agentHTTP("/logs/history"))
	// PTY console attaches via the Kubernetes API (not the agent), so it
	// doesn't need agent mTLS material — it uses the selected cluster's
	// kubeconfig. Mounted unconditionally.
	mountAttach(r, reg)
	// Startup logs stream the game container's stdout via the pod-log API
	// (also no agent mTLS needed), so download/config output is visible
	// before the game's own log file exists. Mounted unconditionally.
	mountPodLogs(r, reg)
	r.Route("/servers/{name}/files", func(r chi.Router) {
		// File routes start a file-only pod for a stopped server first (ensure_files.go).
		r.Get("/list", p.filesRoute("/files/list", defaultBodyLimit))
		r.Get("/review", p.filesRoute("/files/review", defaultBodyLimit))
		r.Get("/stat", p.filesRoute("/files/stat", defaultBodyLimit))
		r.Get("/read", p.filesRoute("/files/read", defaultBodyLimit))
		r.Get("/download", p.filesRoute("/files/download", defaultBodyLimit))
		r.Get("/archive", p.filesRoute("/files/archive", defaultBodyLimit))
		r.Post("/archive", p.filesRoute("/files/archive", defaultBodyLimit))
		r.Post("/write", p.filesRoute("/files/write", defaultBodyLimit))
		r.Post("/create", p.filesRoute("/files/create", defaultBodyLimit))
		r.Post("/upload", p.filesRoute("/files/upload", defaultBodyLimit))
		r.Post("/mkdir", p.filesRoute("/files/mkdir", defaultBodyLimit))
		// Owner change (SFTP chown/chgrp): the agent allows only the game's
		// uid/gid and its own, and refuses it without the CHOWN capability.
		r.Post("/chown", p.filesRoute("/files/chown", defaultBodyLimit))
		// Mode, times and size of one path (SFTP setstat), and the volume's
		// free space (SFTP statvfs).
		r.Post("/setattr", p.filesRoute("/files/setattr", defaultBodyLimit))
		r.Get("/statfs", p.filesRoute("/files/statfs", defaultBodyLimit))
		// Symbolic and hard links (SFTP symlink, hardlink, readlink); the
		// agent resolves every link inside the server's folder.
		r.Post("/symlink", p.filesRoute("/files/symlink", defaultBodyLimit))
		r.Post("/link", p.filesRoute("/files/link", defaultBodyLimit))
		r.Get("/readlink", p.filesRoute("/files/readlink", defaultBodyLimit))
		// Edit sessions: SFTP writes at any offset on a temporary copy that
		// replaces the file at the commit.
		r.Post("/editopen", p.filesRoute("/files/editopen", defaultBodyLimit))
		r.Put("/editwrite", p.filesRoute("/files/editwrite", p.maxUploadBytes))
		r.Get("/editread", p.filesRoute("/files/editread", defaultBodyLimit))
		r.Get("/editstat", p.filesRoute("/files/editstat", defaultBodyLimit))
		r.Post("/edittruncate", p.filesRoute("/files/edittruncate", defaultBodyLimit))
		r.Post("/editsync", p.filesRoute("/files/editsync", defaultBodyLimit))
		r.Post("/editcommit", p.filesRoute("/files/editcommit", defaultBodyLimit))
		r.Delete("/editabort", p.filesRoute("/files/editabort", defaultBodyLimit))
		r.Post("/rename", p.filesRename())
		r.Put("/stream", p.filesRoute("/files/stream", p.maxUploadBytes))
		r.Delete("/delete", p.filesRoute("/files/delete", defaultBodyLimit))
	})
	r.Route("/servers/{name}/players", func(r chi.Router) {
		r.Get("/", p.gameHTTP("/players"))
		r.Get("/banned", p.gameHTTP("/players/banned"))
		r.Get("/operators", p.gameHTTP("/players/operators"))
		r.Post("/kick", p.gameHTTP("/players/kick"))
		r.Post("/ban", p.gameHTTP("/players/ban"))
		r.Post("/unban", p.gameHTTP("/players/unban"))
		r.Get("/whitelist", p.gameHTTP("/players/whitelist"))
		r.Post("/whitelist/add", p.gameHTTP("/players/whitelist/add"))
		r.Post("/whitelist/remove", p.gameHTTP("/players/whitelist/remove"))
	})
	// Module-declared operator actions and live status metrics. RBAC
	// (api/internal/rbac) gates these by the same method+segment rules as
	// the rest of /servers: the action run is a POST → operator+, while
	// the status read is a GET → viewer+. Unlike every other route here,
	// actions/run is not a pure proxy: it fetches the template, resolves
	// the action's transport, and either proxies to the agent (rcon) or
	// executes here via pods/attach (stdin) — see actions.go.
	r.Post("/servers/{name}/actions/run", p.agentAction())
	r.Get("/servers/{name}/status", p.gameHTTP("/status"))
	// Mod/plugin management. Listing is a GET → viewer+; install (POST)
	// and remove (DELETE) are mutations → operator+, by the same rbac
	// method+segment rules as the rest of /servers. Upload gets its own
	// body cap matching the largest module install policy (the agent still
	// enforces the module's real per-file limit).
	r.Get("/servers/{name}/mods", p.contentHTTP("/mods"))
	r.Post("/servers/{name}/mods/install", p.contentHTTP("/mods/install"))
	r.Post("/servers/{name}/mods/upload", p.contentHTTP("/mods/upload"))
	r.Delete("/servers/{name}/mods", p.contentHTTP("/mods"))
}

// isDNS1123Label reports whether name is a valid DNS-1123 label (valid
// Kubernetes resource name component). Namespace and pod names flow into a
// constructed proxy URL, so both are validated against this rule before use
// to prevent SSRF injection. A label must consist of lower-case alphanumerics
// and hyphens, start and end with an alphanumeric, and be at most 63
// characters long.
func isDNS1123Label(name string) bool {
	if len(name) == 0 || len(name) > 63 {
		return false
	}
	for i, r := range name {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
		if i == 0 || i == len(name)-1 {
			if r == '-' {
				return false
			}
		}
	}
	return true
}

// rejectRemoteCluster remains a fail-closed guard for consumers without an
// explicitly configured remote agent resolver. The central API's agentRoute
// replaces it only after binding a request to a registered remote gateway.
func rejectRemoteCluster(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		if c := strings.TrimSpace(req.URL.Query().Get("cluster")); c != "" && c != scope.DefaultCluster {
			httperr.WriteRemoteClusterNotImplemented(w)
			return
		}
		next(w, req)
	}
}

type proxy struct {
	resolveContent access.ContentResolver
	k              *kube.Client
	transport      agentTransport
	gateway        *agentGatewayResolver
	// remoteUID pins both local and remote operations to the resolved server.
	remoteUID string
	// stdin executes the stdin-transport branch of runAction. Defaults to
	// k (see Mount) but is a separate interface field so tests can inject
	// a fake that records writes instead of attaching to a real pod.
	stdin stdinWriter
	// playerNames, when non-nil, hydrates structured player lists with
	// display names. It never reaches a moderation route (kick/ban/unban).
	playerNames PlayerNameResolver
	// files authorizes both rename paths. maxUploadBytes caps files/stream.
	files          *rbac.FileChecker
	maxUploadBytes int64
}

// defaultMaxUploadBytes is the upload cap when no option sets one (Helm files.maxUploadSize default).
const defaultMaxUploadBytes int64 = 20 << 30

// renameBodyLimit caps the JSON body of files/rename; the body is small and is read in full to
// authorize both paths before it is proxied.
const renameBodyLimit int64 = 64 << 10

// transferRoute refuses unbound file and content operations before an agent
// lookup can expose the existence of a local or paired workload.
func (p *proxy) transferRoute(files bool, handler func(*proxy) http.HandlerFunc) http.HandlerFunc {
	next := p.agentRoute(handler)
	return func(w http.ResponseWriter, req *http.Request) {
		b, rt, ok := streamBinding(req.Context())
		t := b.Server.Target
		ns, err := scope.Resolve(req)
		if !ok || err != nil || ns != t.Namespace || scope.RequestedCluster(req) != t.Cluster || chi.URLParam(req, "name") != t.Name ||
			t.Cluster == scope.DefaultCluster && p.k != rt.Registry.Default() ||
			p.gateway != nil && p.gateway.registry != rt.Registry {
			http.Error(w, "transfer unavailable", http.StatusForbidden)
			return
		}
		if files {
			if policy, found := rbac.BoundFilePolicy(req.Context()); !found || policy.UID != t.UID {
				http.Error(w, "file policy unavailable", http.StatusForbidden)
				return
			}
		}
		next(w, req)
	}
}

// The middleware sees only the URL. Read and authorize both body paths before
// starting a stopped server's file agent or forwarding any rename.
func (p *proxy) filesRename() http.HandlerFunc {
	return p.transferRoute(true, func(selected *proxy) http.HandlerFunc {
		proxyRename := selected.httpProxyLimit("/files/rename", 1<<20)
		return func(w http.ResponseWriter, req *http.Request) {
			if selected.files == nil {
				httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
				return
			}
			raw, err := io.ReadAll(http.MaxBytesReader(w, req.Body, renameBodyLimit))
			if err != nil {
				httperr.WriteMessage(w, req, messages.New("server.bad_request", nil))
				return
			}
			var body struct {
				From      string `json:"from"`
				To        string `json:"to"`
				Overwrite bool   `json:"overwrite"`
			}
			if !strictjson.UniqueFields(json.NewDecoder(bytes.NewReader(raw))) || json.Unmarshal(raw, &body) != nil {
				httperr.WriteMessage(w, req, messages.New("server.bad_request", nil))
				return
			}
			u := auth.UserFromContext(req.Context())
			ns, err := scope.Resolve(req)
			if err != nil {
				httperr.Write(w, req, err)
				return
			}
			cl := scope.RequestedCluster(req)
			server := chi.URLParam(req, "name")
			ctx, err := selected.files.AllowBound(req.Context(), u, rbac.FileRename, rbac.FileTarget{
				Cluster:   cl,
				Namespace: ns,
				Server:    server,
				Paths:     []string{body.From, body.To},
			})
			if err != nil {
				httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
				return
			}
			// Audit rows name both paths of the rename (spec 040 FR-020).
			auth.SetAuditTarget(ctx, cl+"/"+ns+"/"+server+" "+body.From+" -> "+body.To)
			req = req.WithContext(ctx)
			req.Body = io.NopCloser(bytes.NewReader(raw))
			req.ContentLength = int64(len(raw))
			// Only an authorized rename may start a file-only pod.
			if !selected.ensureFiles(w, req) {
				return
			}
			proxyRename(w, req)
		}
	})
}

// A log request must use the same registered workload client and UID as
// dispatch, even if resolving the gateway or the agent took a long time.
func (p *proxy) logTarget(req *http.Request, target agentTarget) bool {
	return p.k != nil && p.k == rbac.LogClient(req) && target.uid != "" && p.matchesSelection(req) &&
		rbac.ValidateServerIdentity(req.Context(), scope.RequestedCluster(req), target.namespace, target.name, target.uid) == nil
}

func (p *proxy) wsProxy(agentPath string) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		if p.transport == nil {
			http.Error(w, "agent mTLS not configured", http.StatusServiceUnavailable)
			return
		}
		name := chi.URLParam(req, "name")
		ns, err := scope.Resolve(req)
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		target := agentTarget{name: name, namespace: ns, uid: p.remoteUID}
		// Validate before opening an upstream or upgrading the browser connection.
		if err := target.validate(); err != nil {
			httperr.WriteCode(w, req, http.StatusBadRequest, err)
			return
		}
		if !p.logTarget(req, target) || !StreamAuthorized(req.Context()) {
			http.Error(w, "stream access changed", http.StatusForbidden)
			return
		}
		downConn, err := websocket.Accept(w, req, nil)
		if err != nil {
			return
		}
		defer func() { _ = downConn.Close(websocket.StatusNormalClosure, "") }()

		ctx, cancel := context.WithCancel(req.Context())
		defer cancel()
		upstreamPath := agentPath
		logs := agentPath == "/logs/tail"
		if logs {
			// Log sockets are output-only. Observe disconnects while the
			// gateway is still opening the stream and never relay input.
			ctx = downConn.CloseRead(ctx)
			go keepWebSocketAlive(ctx, downConn, webSocketPingInterval)
			if !rbac.LogReplayAllowed(ctx) {
				// Older agents and gateways must reject the distinct live
				// endpoint. Their tail route can replay a rotated file.
				upstreamPath = "/logs/live"
			}
		}
		req = req.WithContext(ctx)
		upConn, upResp, err := p.transport.Dial(ctx, target, upstreamPath, streamQuery(upstreamPath, req.URL.RawQuery))
		if upResp != nil && upResp.Body != nil {
			_ = upResp.Body.Close()
		}
		if err != nil {
			// The browser upgrade already succeeded, so the close reason isn't
			// visible to it. Send a structured error frame first, matching
			// the agent's {kind,body} envelope, so the console shows a real
			// message instead of a bare disconnect.
			_ = downConn.Write(req.Context(), websocket.MessageText,
				[]byte(`{"kind":"err","body":"agent unreachable"}`))
			_ = downConn.Close(websocket.StatusBadGateway, "agent dial failed")
			return
		}
		defer func() { _ = upConn.Close(websocket.StatusNormalClosure, "") }()
		if !StreamAuthorized(req.Context()) {
			_ = downConn.Close(websocket.StatusPolicyViolation, "stream access changed")
			return
		}

		// Each socket handles its own control frames.
		go keepWebSocketAlive(ctx, upConn, webSocketPingInterval)
		if logs {
			_ = copyWS(req, upConn, downConn)
			return
		}
		go keepWebSocketAlive(ctx, downConn, webSocketPingInterval)
		errCh := make(chan error, 2)
		go func() { errCh <- copyWS(req, downConn, upConn) }()
		go func() { errCh <- copyWS(req, upConn, downConn) }()
		<-errCh
	}
}

func copyWS(req *http.Request, src, dst *websocket.Conn) error {
	for {
		typ, data, err := src.Read(req.Context())
		if err != nil {
			return err
		}
		if err := dst.Write(req.Context(), typ, data); err != nil {
			return err
		}
	}
}

// httpProxy forwards a request to the agent with the default 64 MiB body
// cap — enough for modest uploads through the file-browser proxy while
// blocking unbounded spam.
func (p *proxy) httpProxy(agentPath string) http.HandlerFunc {
	return p.httpProxyLimit(agentPath, defaultBodyLimit)
}

// defaultBodyLimit is the request-body cap of httpProxy.
const defaultBodyLimit int64 = 64 << 20

// Browser downloads cannot attach the UID header. Check both ways of
// pinning the selected server before starting a pod or forwarding a request.
func (p *proxy) matchesSelection(req *http.Request) bool {
	for _, ids := range [][]string{req.Header.Values("X-Gameplane-Server-UID"), req.URL.Query()["expectedUID"]} {
		if len(ids) != 0 && (len(ids) != 1 || p.remoteUID == "" || ids[0] != p.remoteUID) {
			return false
		}
	}
	return true
}

// httpProxyLimit is httpProxy with an explicit request-body cap, for the
// few routes that legitimately carry more (mod uploads).
func (p *proxy) httpProxyLimit(agentPath string, maxBody int64) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		if p.transport == nil {
			http.Error(w, "agent mTLS not configured", http.StatusServiceUnavailable)
			return
		}
		name := chi.URLParam(req, "name")
		ns, err := scope.Resolve(req)
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		target := agentTarget{name: name, namespace: ns, uid: p.remoteUID}
		if !p.matchesSelection(req) {
			httperr.WriteCode(w, req, http.StatusConflict, errors.New("server identity changed"))
			return
		}
		rawQuery := req.URL.RawQuery
		if query := req.URL.Query(); query.Has("expectedUID") {
			query.Del("expectedUID")
			rawQuery = query.Encode()
		}
		// Validate before opening an upstream or upgrading the browser connection.
		if err := target.validate(); err != nil {
			httperr.WriteCode(w, req, http.StatusBadRequest, err)
			return
		}
		// A declared length over the cap is refused before any upstream work.
		if req.ContentLength > maxBody {
			httperr.WriteCode(w, req, http.StatusRequestEntityTooLarge, errBodyTooLarge(maxBody))
			return
		}
		// Forward only headers the agent actually consumes. Never proxy
		// Cookie, Authorization, X-Gameplane-CSRF — those are the user's
		// session material and the agent doesn't need them (mTLS is what
		// it authenticates on). Leaking them to agent logs or a
		// compromised sidecar would hand over live session tokens.
		if agentPath == "/files/review" {
			if _, ok := rbac.BoundFilePolicy(req.Context()); !ok || target.uid == "" || target.uid != req.Header.Get("X-Gameplane-Server-UID") {
				http.Error(w, "file selection unavailable", http.StatusForbidden)
				return
			}
		}
		var filePolicy string
		upstreamPath := agentPath
		files := strings.HasPrefix(agentPath, "/files/")
		policy, bound := rbac.BoundFilePolicy(req.Context())
		if files && !bound || agentPath == "/mods" || strings.HasPrefix(agentPath, "/mods/") {
			http.Error(w, "file policy unavailable", http.StatusForbidden)
			return
		}
		if files {
			if target.uid == "" || target.uid != policy.UID {
				http.Error(w, "server identity changed", http.StatusConflict)
				return
			}
			filePolicy, err = policy.Encode()
			if err != nil {
				http.Error(w, "file policy unavailable", http.StatusServiceUnavailable)
				return
			}
			upstreamPath = "/scoped" + agentPath
		}
		// Provisioning the file-only pod can take up to a minute. Recheck
		// the bound permissions before sending a mutation or opening a read.
		logs := strings.HasPrefix(agentPath, "/logs/")
		if logs && !p.logTarget(req, target) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		transfer := files || logs ||
			agentPath == gatewayprotocol.ScopedMods || agentPath == gatewayprotocol.ScopedMods+"/install" ||
			agentPath == gatewayprotocol.ScopedMods+"/upload"
		if transfer && !StreamAuthorized(req.Context()) {
			http.Error(w, "stream access changed", http.StatusForbidden)
			return
		}
		resp, err := p.transport.Do(req.Context(), agentRequest{
			filePolicy: filePolicy,
			target:     target, method: req.Method, path: upstreamPath,
			rawQuery: rawQuery, header: req.Header,
			body:          http.MaxBytesReader(w, req.Body, maxBody),
			contentLength: req.ContentLength,
		})
		if err != nil {
			// The body cap trips mid-copy when no (or a false) Content-Length was sent.
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				httperr.WriteCode(w, req, http.StatusRequestEntityTooLarge, errBodyTooLarge(maxBody))
				return
			}
			writeUpstreamErr(w, req, err)
			return
		}
		defer func() { _ = resp.Body.Close() }()
		if transfer && req.Method == http.MethodGet && !StreamAuthorized(req.Context()) {
			http.Error(w, "stream access changed", http.StatusForbidden)
			return
		}
		copyResponseHeaders(w.Header(), resp.Header)
		if strings.HasSuffix(agentPath, "/download") || (agentPath == "/files/archive" && req.Method == http.MethodGet) {
			forceAttachment(w.Header())
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}
}

func (operation agentRequest) applyFilePolicy(header http.Header) {
	if operation.filePolicy != "" {
		header.Set(sa.FilePolicyHeader, operation.filePolicy)
	}
}

// errBodyTooLarge is the caller-safe 413 detail for a request body over maxBody bytes.
func errBodyTooLarge(maxBody int64) error {
	return fmt.Errorf("request body exceeds the %d byte limit", maxBody)
}

// writeUpstreamErr maps transport-level failures on the API→agent leg
// to gateway statuses so the dashboard can tell "agent down" (502/504)
// apart from API bugs (500). The dashboard's error handling and
// TestAPI_AgentUnreachable both rely on this distinction.
func writeUpstreamErr(w http.ResponseWriter, req *http.Request, err error) {
	status := http.StatusBadGateway
	var nerr net.Error
	if errors.As(err, &nerr) && nerr.Timeout() {
		status = http.StatusGatewayTimeout
	}
	slog.Error("agent proxy upstream error",
		"method", req.Method, "path", req.URL.Path, "status", status, "err", err)
	http.Error(w, "agent unreachable", status)
}

// proxyHeaderAllowlist is the set of request headers forwarded from the
// dashboard-facing API to the in-cluster agent. Anything not in this
// set is dropped — most importantly Cookie, Authorization, and the CSRF
// header, which are user-session material the agent doesn't need.
var proxyHeaderAllowlist = map[string]bool{
	"Accept":              true,
	"Accept-Encoding":     true,
	"Content-Type":        true,
	"Content-Length":      true,
	"Content-Encoding":    true,
	"Content-Disposition": true,
	"Range":               true,
	"If-None-Match":       true,
	"If-Modified-Since":   true,
}

// responseHeaderDenylist strips hop-by-hop and auth-adjacent response
// headers from the agent before passing the body through to the browser.
var responseHeaderDenylist = map[string]bool{
	"Set-Cookie":         true,
	"Www-Authenticate":   true,
	"Proxy-Authenticate": true,
	"Connection":         true,
	"Keep-Alive":         true,
	"Transfer-Encoding":  true,
	"Upgrade":            true,
	// The API's own browser security headers (secureHeaders in cmd/main.go)
	// must survive the proxy: a misbehaving agent may not relax the CSP,
	// framing or sniffing rules, open CORS, or redirect the browser.
	"Content-Security-Policy":             true,
	"Content-Security-Policy-Report-Only": true,
	"X-Frame-Options":                     true,
	"X-Content-Type-Options":              true,
	"Strict-Transport-Security":           true,
	"Referrer-Policy":                     true,
	"Permissions-Policy":                  true,
	"Access-Control-Allow-Origin":         true,
	"Access-Control-Allow-Credentials":    true,
	"Access-Control-Allow-Headers":        true,
	"Access-Control-Allow-Methods":        true,
	"Access-Control-Expose-Headers":       true,
	"Location":                            true,
	"Refresh":                             true,
}

func copyProxyHeaders(dst, src http.Header) {
	for k, v := range src {
		if !proxyHeaderAllowlist[http.CanonicalHeaderKey(k)] {
			continue
		}
		dst[http.CanonicalHeaderKey(k)] = v
	}
}

// forceAttachment keeps a proxied download a download: a misbehaving agent
// can't answer with an inline page (HTML with a meta refresh, say) that the
// browser would render under the API's origin.
func forceAttachment(h http.Header) {
	d := strings.ToLower(strings.TrimSpace(h.Get("Content-Disposition")))
	if strings.HasPrefix(d, "attachment") {
		return
	}
	h.Set("Content-Disposition", "attachment")
}

// CopyResponseHeaders copies an agent's response headers to a browser response
// without those in responseHeaderDenylist. Other packages that proxy an agent
// use it, so there is one list.
func CopyResponseHeaders(dst, src http.Header) {
	copyResponseHeaders(dst, src)
}

func copyResponseHeaders(dst, src http.Header) {
	for k, v := range src {
		if responseHeaderDenylist[http.CanonicalHeaderKey(k)] {
			continue
		}
		dst[http.CanonicalHeaderKey(k)] = v
	}
}

func agentTLSConfig(caFile, certFile, keyFile string) (*tls.Config, error) {
	if caFile == "" || certFile == "" || keyFile == "" {
		return nil, errors.New("mTLS material missing")
	}
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, err
	}
	// caFile is operator configuration (a CLI flag / mounted secret path),
	// not user input; filepath.Clean here normalises the path but does not
	// constrain it to a directory.
	ca, err := os.ReadFile(filepath.Clean(caFile))
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return nil, errors.New("empty CA bundle")
	}
	// ServerName is left unset on purpose: the dialer derives it from
	// the wss:// URL's host, which is the pod FQDN and the authority
	// that the agent's server cert is issued for.
	return &tls.Config{
		Certificates: []tls.Certificate{cert},
		RootCAs:      pool,
		MinVersion:   tls.VersionTLS12,
	}, nil
}
