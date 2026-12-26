package ws

import (
	"context"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// A roster or allowlist read can wait on the game and external player
// name resolution. Recheck the action and its views after that wait.
func refreshGameBinding(ctx context.Context, previous access.Binding, effect string) (access.Binding, bool) {
	rt := access.RuntimeFrom(ctx)
	if rt == nil {
		return previous, true
	}
	u := auth.UserFromContext(ctx)
	if u == nil || u.ID != previous.Snapshot.UserID {
		return access.Binding{}, false
	}
	t := previous.Server.Target
	server, err := rt.Resolve(ctx, t.Cluster, t.Namespace, t.Name)
	if err != nil || server.Target.Template != t.Template || server.Target.UID != t.UID ||
		server.Target.NamespaceUID != t.NamespaceUID || server.Target.RegistrationUID != t.RegistrationUID {
		return access.Binding{}, false
	}
	snapshot, err := access.ReloadForCaller(ctx, rt.Store, u.ID, server.Target)
	if err != nil {
		return access.Binding{}, false
	}
	now := access.Binding{Server: server, Snapshot: snapshot}
	if effect == "players.ban" && gameOperation(ctx, previous, "players.roster", "GET", "/players", sa.Selector{}) &&
		!gameOperation(ctx, now, "players.roster", "GET", "/players", sa.Selector{}) {
		return access.Binding{}, false
	}
	return now, true
}

func repeatsPlayerID(display string, entry rosterEntry) bool {
	display = strings.TrimSpace(display)
	if platformID.MatchString(display) {
		return true
	}
	for _, id := range []string{entry.UUID, entry.SteamID} {
		if id != "" && strings.Contains(strings.ToLower(display), strings.ToLower(id)) {
			return true
		}
	}
	return false
}

// A display name may outlive its owner. Bind the UUID as well whenever
// the game's command accepts a name or Steam ID instead of the UUID.
func playerReferenceIdentity(entry rosterEntry, target string) string {
	if entry.UUID != "" && entry.UUID != target {
		return target + "\x00" + entry.UUID
	}
	return target
}

// A missing row cannot prove that a manually entered ban target is offline.
func (r rosterSnapshot) complete() bool {
	if r.Online == nil || r.Players == nil || *r.Online != len(r.Entries) || len(r.Players) != len(r.Entries) {
		return false
	}
	for i, row := range r.Entries {
		id := r.Players[i]
		if strings.TrimSpace(id) == "" || id != row.SteamID && id != row.UUID && id != row.Name {
			return false
		}
	}
	return true
}

func (body moderationRequest) liveAlias(entry rosterEntry) bool {
	tokens := strings.Fields(body.Name)
	if len(tokens) == 0 {
		return false
	}
	for _, name := range []string{entry.Name, entry.DisplayName, entry.UUID, entry.SteamID} {
		name = strings.TrimSpace(name)
		if name != "" && (strings.EqualFold(name, strings.TrimSpace(body.Name)) || strings.EqualFold(name, tokens[0])) {
			return true
		}
	}
	return false
}
