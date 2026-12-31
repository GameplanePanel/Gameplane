package rbac

import (
	"net/http"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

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
	case method == http.MethodGet && tail == "/module-notes":
		return []access.Request{{Action: "server.view", Operation: access.Projection("server.view")}}, "dispatch"
	// Dismissing a notice changes what every reader of this server sees, so it
	// needs the right to change the server's description.
	case method == http.MethodPost && tail == "/module-notes/dismiss":
		return []access.Request{{Action: "settings.general.edit", Selector: sa.Selector{Field: "description"}, Operation: access.Projection("settings.general.edit")}}, "dispatch"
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
