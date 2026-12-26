package access

import (
	"strings"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// The baseline is independent of the action registry. Adding a route, action
// or response field to the catalog never extends a surviving broad grant.
var historical = historicalOperations()

type routeAction struct {
	operation sa.Operation
	action    string
}

func historicalOperations() map[routeAction]string {
	routes := map[routeAction]string{}
	record := func(key, transport, actions string, paths ...string) {
		for _, action := range strings.Fields(actions) {
			for _, p := range paths {
				routes[routeAction{sa.Operation{Transport: transport, Name: p}, action}] = key
			}
		}
	}
	const read = "servers:read"
	const write = "servers:write"
	const get = "GET /servers/{name}"
	const put = "PUT /servers/{name}"
	const post = "POST /servers/{name}"
	const del = "DELETE /servers/{name}"
	// /template is the server's redacted effective view. The raw catalog
	// remains a separate templates:read decision in the resource handler.
	record(read, "HTTP", "server.view", "GET /servers", get, "GET /fleet/servers", get+"/access", get+"/capabilities", get+"/pods", get+"/template")
	record(read, "MCP", "server.view", "server discovery", "server detail")
	record(read, "SSE", "server.view events.view", "GET /events")
	record(read, "HTTP", "events.view", get+"/events")
	record(read, "HTTP", "metrics.view", get+"/status")
	// Both interactive sockets require console.send. The log contribution
	// supplies their independent view prerequisite only.
	record(read, "WebSocket", "logs.live", "/ws/servers/{name}/logs", "/ws/servers/{name}/logs/pod", "/ws/servers/{name}/console", "/ws/servers/{name}/console-pty")
	record("servers:console", "WebSocket", "console.send", "/ws/servers/{name}/console", "/ws/servers/{name}/console-pty")
	record(read, "HTTP", "logs.history", get+"/logs/history", get+"/logs/pod/history", get+"/logs/pod/tail")
	record(read, "MCP", "logs.history", "pod log tail")
	record(read, "HTTP", "logs.download", get+"/logs/download")
	record(read, "HTTP", "players.count", get, get+"/players")
	record(read, "HTTP", "players.roster players.identityDetails", get+"/players")
	record(read, "HTTP", "players.bans players.banDetails players.identityDetails", get+"/players/banned")
	record(read, "HTTP", "players.operators players.identityDetails", get+"/players/operators")
	record(read, "HTTP", "allowlist.view players.identityDetails", get+"/players/whitelist")
	record(write, "HTTP", "allowlist.add", post+"/players/whitelist/add")
	record(write, "HTTP", "allowlist.remove", post+"/players/whitelist/remove")
	for _, v := range []string{"start", "stop", "restart", "wake"} {
		record(write, "HTTP", "power."+v, post+":"+v)
	}
	record(write, "HTTP", "power.start power.stop", put)
	for _, v := range []string{"kick", "ban", "unban"} {
		record(write, "HTTP", "players."+v, post+"/players/"+v, post+"/actions/run")
	}
	record(write, "HTTP", "actions.run", post+"/actions/run")
	for _, v := range []string{"list", "stat", "read", "download"} {
		record(read, "HTTP", "files."+v, get+"/files/"+v)
	}
	for _, v := range []string{"write", "create", "upload", "mkdir", "rename"} {
		record(write, "HTTP", "files."+v, post+"/files/"+v)
	}
	record(write, "HTTP", "files.create", post+"/files/write")
	record(write, "HTTP", "files.write files.upload files.create", put+"/files/stream")
	record(write, "HTTP", "files.delete", del+"/files/delete")
	record(write, "HTTP", "files.archiveCreate", post+"/files/archive")
	record(read, "HTTP", "files.archiveDownload", get+"/files/archive")
	record(read, "SFTP", "sftp.connect", "target login", "server discovery", "file operations")
	record(read, "SFTP", "files.list", "directory listing")
	record(read, "SFTP", "files.stat", "stat")
	record(read, "SFTP", "files.read files.download", "open for read")
	record(write, "SFTP", "files.write files.upload files.create", "open for write", "resume")
	record(write, "SFTP", "files.rename", "rename")
	record(write, "SFTP", "files.mkdir", "mkdir")
	record(write, "SFTP", "files.delete", "remove")
	// OpenSSH extensions shipped before the scoped cutover. Keep the
	// original key for each individual effect, including read prerequisites.
	record(read, "HTTP", "files.stat", get+"/files/statfs", get+"/files/readlink")
	record(write, "HTTP", "files.write", post+"/files/chown", post+"/files/setattr")
	record(read, "HTTP", "files.read", post+"/files/chown", post+"/files/setattr")
	record(write, "HTTP", "files.create", post+"/files/link", post+"/files/symlink")
	record(read, "HTTP", "files.list files.read files.download", post+"/files/link", post+"/files/symlink")
	record(write, "HTTP", "files.upload files.write files.create", post+"/files/editopen",
		put+"/files/editwrite", get+"/files/editread", get+"/files/editstat",
		post+"/files/edittruncate", post+"/files/editsync", post+"/files/editcommit", del+"/files/editabort")
	record(read, "HTTP", "files.read files.download", get+"/files/editread")
	record(read, "SFTP", "files.stat", "statvfs", "readlink")
	record(read, "SFTP", "files.read", "setstat", "chown")
	record(write, "SFTP", "files.write", "setstat", "chown")
	record(write, "SFTP", "files.create", "hardlink", "symlink")
	record(read, "SFTP", "files.list files.read files.download", "hardlink", "symlink")
	record(write, "SFTP", "files.upload files.write files.create", "edit session")
	record(read, "SFTP", "files.read files.download", "read while editing")
	record(read, "HTTP", "content.view", get+"/mods", get+"/modpack", get+"/mods/ids")
	record(read, "HTTP", "content.browse", get+"/mods/updates", get+"/mods/registry/providers", get+"/mods/registry/search", get+"/mods/registry/projects/{project}/versions", get+"/mods/registry/projects/{project}/modpack")
	record(write, "HTTP", "content.install content.update content.installUrl", post+"/mods/install")
	record(write, "HTTP", "content.install content.update content.remove", put+"/mods/ids", put)
	record(write, "HTTP", "content.upload", post+"/mods/upload")
	record(write, "HTTP", "content.remove", del+"/mods")
	record(write, "HTTP", "content.packInstall content.packReplace", post+"/modpack", put)
	record(write, "HTTP", "content.packRemove", del+"/modpack", put)
	for _, section := range strings.Fields("general version game resources networking environment lifecycle placement security") {
		record(read, "HTTP", "settings."+section+".view", get, get+"/settings/"+section)
		record(read, "SSE", "settings."+section+".view", "GET /events")
		record(write, "HTTP", "settings."+section+".edit", put, put+"/settings/"+section)
	}
	record(read, "HTTP", "settings.networking.view", get+":tunnel-credentials")
	record(write, "HTTP", "tunnelCredentials.replace", put+":tunnel-credentials", put)
	record(write, "HTTP", "tunnelCredentials.remove", del+":tunnel-credentials", put)
	record(write, "HTTP", "network.mappings.add network.mappings.edit network.mappings.remove", put, put+"/settings/networking")
	for _, k := range strings.Fields("backups restores schedules") {
		key := "backups:read"
		if k == "schedules" {
			key = "schedules:read"
		}
		record(key, "HTTP", k+".view", "GET /"+k, "GET /"+k+"/{name}", "GET /fleet/"+k)
		record(key, "SSE", k+".view", "GET /events")
	}
	record("backups:read", "HTTP", "backups.download", "GET /backups/{name}:download")
	record("backups:write", "HTTP", "backups.create", "POST /backups")
	record("backups:write", "HTTP", "backups.delete", "DELETE /backups/{name}")
	record("backups:restore", "HTTP", "restores.upload", "POST /restores:upload")
	record("backups:restore", "HTTP", "restores.applyExisting", "POST /restores/{name}:confirm", "POST /restores", "PUT /restores/{name}")
	record("backups:restore", "HTTP", "restores.createNew", "POST /restores")
	record("schedules:write", "HTTP", "schedules.create", "POST /schedules")
	record("schedules:write", "HTTP", "schedules.edit schedules.pause schedules.resume schedules.retention schedules.retarget", "PUT /schedules/{name}")
	record("schedules:write", "HTTP", "schedules.delete", "DELETE /schedules/{name}")
	return routes
}

func baselineKey(r Request) string {
	if r.Operation.Name == "GET /servers/{name}:tunnel-credentials" && r.Selector.Field != "tunnel.credentials" {
		return ""
	}
	// A public mapping points the server's DNS records at an address typed by
	// hand. Broad write access never covered it, so it needs its own grant.
	if r.Action == "settings.networking.edit" && r.Selector.Field == "dns.publicMappings" {
		return ""
	}
	return historical[routeAction{r.Operation, r.Action}]
}

// Store only the immutable catalog fields needed to construct a prerequisite.
// Each request still resolves its own credentials, target, grants and Blocks.
type actionProjection struct {
	operation sa.Operation
	selected  bool
}

var projections = func() map[string]actionProjection {
	catalog := sa.Catalog()
	out := make(map[string]actionProjection, len(catalog))
	for _, a := range catalog {
		if len(a.Operations) > 0 {
			out[a.ID] = actionProjection{projectionOperation(a), a.SelectorKind != sa.NoSelector}
		}
	}
	return out
}()

// Projection returns the per-resource operation for a prerequisite. The
// credential callback must authorize that operation at the current target.
func Projection(action string) sa.Operation {
	return projections[action].operation
}

func projectionOperation(a sa.Action) sa.Operation {
	switch a.ID {
	case "server.view":
		return sa.Operation{Transport: "HTTP", Name: "GET /servers/{name}"}
	case "backups.view":
		return sa.Operation{Transport: "HTTP", Name: "GET /backups/{name}"}
	case "restores.view":
		return sa.Operation{Transport: "HTTP", Name: "GET /restores/{name}"}
	case "schedules.view":
		return sa.Operation{Transport: "HTTP", Name: "GET /schedules/{name}"}
	}
	return a.Operations[0]
}
