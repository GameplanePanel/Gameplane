package serveraccess

import "strings"

// Operation names a transport operation that consumes an action. Several
// actions may contribute to one endpoint: e.g. player projections, compound
// file operations and field-by-field updates. This index documents those
// consumers for preview; it is never a route-wide allowlist.
type Operation struct {
	Transport string `json:"transport"`
	Name      string `json:"name"`
}

func mapOperations(actions map[string]Action) {
	add := func(ids, transport string, names ...string) {
		for _, id := range strings.Fields(ids) {
			a, ok := actions[id]
			if !ok {
				panic("unregistered server action: " + id)
			}
			for _, name := range names {
				a.Operations = append(a.Operations, Operation{Transport: transport, Name: name})
			}
			actions[id] = a
		}
	}
	const server = "/servers/{name}"
	const read = "GET " + server
	const put = "PUT " + server
	const post = "POST " + server
	const remove = "DELETE " + server
	add("server.view", "HTTP", "GET /servers", read, "GET /fleet/servers", read+"/access", read+"/capabilities", read+"/pods", read+"/template")
	add("server.view", "MCP", "server discovery", "server detail")
	add("events.view", "HTTP", read+"/events")
	add("server.view events.view", "SSE", "GET /events")
	add("metrics.view", "HTTP", read+"/status")
	add("activity.view", "HTTP", read+"/activity")
	for _, verb := range []string{"start", "stop", "restart", "wake"} {
		add("power."+verb, "HTTP", post+":"+verb)
	}
	add("power.start power.stop", "HTTP", put)
	add("logs.live", "WebSocket", "/ws/servers/{name}/logs", "/ws/servers/{name}/logs/pod")
	add("logs.live console.send", "WebSocket", "/ws/servers/{name}/console", "/ws/servers/{name}/console-pty")
	add("logs.history", "HTTP", read+"/logs/history", read+"/logs/pod/history", read+"/logs/pod/tail")
	add("logs.history", "MCP", "pod log tail")
	add("logs.download", "HTTP", read+"/logs/download")
	add("players.count", "HTTP", read, read+"/players")
	add("players.roster players.identityDetails", "HTTP", read+"/players")
	add("players.bans players.banDetails players.identityDetails", "HTTP", read+"/players/banned")
	add("players.operators players.identityDetails", "HTTP", read+"/players/operators")
	for _, verb := range []string{"kick", "ban", "unban"} {
		add("players."+verb, "HTTP", post+"/players/"+verb, post+"/actions/run")
	}
	add("allowlist.view players.identityDetails", "HTTP", read+"/players/whitelist")
	add("allowlist.add", "HTTP", post+"/players/whitelist/add")
	add("allowlist.remove", "HTTP", post+"/players/whitelist/remove")
	add("actions.run", "HTTP", post+"/actions/run")
	for _, verb := range []string{"list", "stat", "read", "download"} {
		add("files."+verb, "HTTP", read+"/files/"+verb)
	}
	for _, verb := range []string{"create", "write", "upload", "mkdir", "rename"} {
		add("files."+verb, "HTTP", post+"/files/"+verb)
	}
	add("files.create", "HTTP", post+"/files/write")
	add("files.delete", "HTTP", remove+"/files/delete")
	add("files.archiveDownload", "HTTP", read+"/files/archive")
	add("files.archiveCreate", "HTTP", post+"/files/archive")
	add("files.upload files.write files.create", "HTTP", put+"/files/stream")
	add("files.stat", "HTTP", read+"/files/statfs", read+"/files/readlink")
	add("files.write files.read", "HTTP", post+"/files/setattr", post+"/files/chown")
	add("files.create files.list files.read files.download", "HTTP", post+"/files/link", post+"/files/symlink")
	add("files.upload files.write files.create", "HTTP",
		post+"/files/editopen", put+"/files/editwrite", read+"/files/editread", read+"/files/editstat",
		post+"/files/edittruncate", post+"/files/editsync", post+"/files/editcommit", remove+"/files/editabort")
	add("files.read files.download", "HTTP", read+"/files/editread")
	add("sftp.connect", "SFTP", "target login", "server discovery", "file operations")
	add("files.list", "SFTP", "directory listing")
	add("files.stat", "SFTP", "stat")
	add("files.read files.download", "SFTP", "open for read")
	add("files.upload files.write files.create", "SFTP", "open for write", "resume")
	add("files.rename", "SFTP", "rename")
	add("files.mkdir", "SFTP", "mkdir")
	add("files.delete", "SFTP", "remove")
	add("files.stat", "SFTP", "statvfs", "readlink")
	add("files.write files.read", "SFTP", "setstat", "chown")
	add("files.create files.list files.read files.download", "SFTP", "hardlink", "symlink")
	add("files.upload files.write files.create", "SFTP", "edit session")
	add("files.read files.download", "SFTP", "read while editing")
	add("content.view", "HTTP", read+"/mods", read+"/modpack", read+"/mods/ids")
	add("content.browse", "HTTP", read+"/mods/updates", read+"/mods/registry/providers", read+"/mods/registry/search", read+"/mods/registry/projects/{project}/versions", read+"/mods/registry/projects/{project}/modpack")
	add("content.install content.update content.installUrl", "HTTP", post+"/mods/install")
	add("content.install content.update content.remove", "HTTP", put+"/mods/ids", put)
	add("content.upload", "HTTP", post+"/mods/upload")
	add("content.remove", "HTTP", remove+"/mods")
	add("content.packInstall content.packReplace", "HTTP", post+"/modpack", put)
	add("content.packRemove", "HTTP", remove+"/modpack", put)
	for _, section := range settingsSections {
		add("settings."+section+".view", "HTTP", read, read+"/settings/"+section)
		add("settings."+section+".view", "SSE", "GET /events")
		add("settings."+section+".edit", "HTTP", put, put+"/settings/"+section)
	}
	add("settings.networking.view", "HTTP", read+":tunnel-credentials")
	add("tunnelCredentials.replace", "HTTP", put+":tunnel-credentials", put)
	add("tunnelCredentials.remove", "HTTP", remove+":tunnel-credentials", put)
	add("network.mappings.add network.mappings.edit network.mappings.remove", "HTTP", put, put+"/settings/networking")
	for _, collection := range []string{"backups", "restores", "schedules"} {
		add(collection+".view", "HTTP", "GET /"+collection, "GET /"+collection+"/{name}", "GET /fleet/"+collection)
		add(collection+".view", "SSE", "GET /events")
	}
	add("backups.create", "HTTP", "POST /backups")
	add("backups.delete", "HTTP", "DELETE /backups/{name}")
	add("backups.download", "HTTP", "GET /backups/{name}:download")
	add("restores.upload", "HTTP", "POST /restores:upload")
	add("restores.applyExisting", "HTTP", "POST /restores/{name}:confirm", "POST /restores", "PUT /restores/{name}")
	add("restores.createNew", "HTTP", "POST /restores")
	add("schedules.create", "HTTP", "POST /schedules")
	add("schedules.edit schedules.pause schedules.resume schedules.retention schedules.retarget", "HTTP", "PUT /schedules/{name}")
	add("schedules.delete", "HTTP", "DELETE /schedules/{name}")
	add("members.view", "HTTP", read+"/access/members")
	add("members.invite", "HTTP", post+"/access/members")
	add("members.edit", "HTTP", put+"/access/members/{user}")
	add("members.remove", "HTTP", remove+"/access/members/{user}")
}
