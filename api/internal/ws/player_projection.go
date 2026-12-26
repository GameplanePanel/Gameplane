package ws

import (
	"context"
	"net/http"
	"net/url"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

type playerPermissions struct {
	count, names, identity, operators, whitelist bool
	moderation                                   map[string]bool
}

func canReadPlayers(ctx context.Context, b access.Binding) playerPermissions {
	can := func(id string) bool { return gameOperation(ctx, b, id, "GET", "/players", sa.Selector{}) }
	p := playerPermissions{
		count: can("players.count"), names: can("players.roster"), identity: can("players.identityDetails"),
		operators:  gameOperation(ctx, b, "players.operators", "GET", "/players/operators", sa.Selector{}),
		whitelist:  gameOperation(ctx, b, "allowlist.view", "GET", "/players/whitelist", sa.Selector{}),
		moderation: map[string]bool{},
	}
	for _, verb := range []string{"kick", "ban", "unban"} {
		if gameOperation(ctx, b, "players."+verb, "POST", "/players/"+verb, sa.Selector{}) {
			p.moderation[verb] = true
		}
	}
	return p
}

// An offline Ban requires the bans view, but may be granted without a
// roster or a player count. Its runtime capability must be discoverable
// without projecting either value or resolving any player's display name.
func (p *proxy) projectRoster(w http.ResponseWriter, req *http.Request, b access.Binding) {
	q, err := url.ParseQuery(req.URL.RawQuery)
	mode, only := q["projection"]
	if err != nil || only && (len(mode) != 1 || mode[0] != "capabilities") {
		http.Error(w, "invalid player projection", http.StatusBadRequest)
		return
	}
	ctx := req.Context()
	old := canReadPlayers(ctx, b)
	deny := func() { http.Error(w, "operation unavailable", http.StatusForbidden) }
	if only && len(old.moderation) == 0 || !only && !old.count && !old.names {
		deny()
		return
	}
	fresh := old.moderation["kick"] || old.moderation["ban"]
	hydrate := !only && old.names
	data, ok := p.roster(req, fresh, hydrate)
	verified := fresh && ok && data.complete()
	if !ok && fresh && (!only || old.moderation["unban"]) {
		// Older agents can supply display data and the existing unban
		// capability. Never use that response as a fresh roster.
		data, ok = p.roster(req, false, hydrate)
	}
	if !ok {
		if !only {
			http.Error(w, "player query unavailable", http.StatusBadGateway)
			return
		}
		data = rosterSnapshot{}
	}
	live, current := refreshGameBinding(ctx, b, "")
	if !current {
		deny()
		return
	}
	now := canReadPlayers(ctx, live)
	out := rosterSnapshot{Players: []string{}, Capabilities: map[string]bool{}}
	var actions []string
	allowed := false
	for _, verb := range []string{"kick", "ban", "unban"} {
		id := "players." + verb
		authorized := old.moderation[verb] && now.moderation[verb]
		allowed = allowed || authorized
		ready := ok && authorized && (verb == "unban" || verified) && (data.Capabilities[verb] || live.Snapshot.MappedModeration(live.Server, id) != "")
		if ready || !only {
			out.Capabilities[verb] = ready
		}
		if ready && verb != "unban" {
			actions = append(actions, id)
		}
	}
	if only {
		if !allowed {
			deny()
			return
		}
		writeJSON(w, map[string]map[string]bool{"capabilities": out.Capabilities})
		return
	}
	count, names := old.count && now.count, old.names && now.names
	if !count && !names {
		deny()
		return
	}
	if count {
		out.Online, out.Max = data.Online, data.Max
	}
	out.Capabilities["operators"] = data.Capabilities["operators"] && old.operators && now.operators
	out.Capabilities["whitelist"] = data.Capabilities["whitelist"] && old.whitelist && now.whitelist
	if names {
		for _, entry := range data.Entries {
			row, _ := projectPlayer(ctx, live, entry, old.identity && now.identity, false, actions)
			out.Players = append(out.Players, row.DisplayName)
			out.Entries = append(out.Entries, row)
		}
	}
	writeJSON(w, out)
}
