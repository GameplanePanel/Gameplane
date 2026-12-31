//go:build e2e

package e2e

import (
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"
)

type featureServersRoster struct {
	Online  int      `json:"online"`
	Max     int      `json:"max"`
	Players []string `json:"players"`
	Entries []struct {
		SteamID     string `json:"steamId"`
		DisplayName string `json:"displayName"`
	} `json:"entries"`
}

// featureServersPlayersGame starts the fake game with player moderation and
// returns a client pinned to it.
func featureServersPlayersGame(t *testing.T, admin *APIClient, listCommand string) (string, *APIClient) {
	t.Helper()
	name := featureServersStart(t, "players", featureServersFakeGame(t, "rest", 9000, map[string]any{
		"capabilities": map[string]any{"players": map[string]any{
			"list": map[string]any{"command": listCommand},
			"kick": "kick {{.Player}} {{.Reason}}", "ban": "ban {{.Player}} {{.Reason}}", "unban": "unban {{.Player}}",
			"banList": map[string]any{
				"command": "banlist", "entryRegex": `^(?P<name>\w+) was banned by (?P<source>\w+): (?P<reason>.*)$`,
			},
			"whitelist": map[string]any{
				"list": "wl list", "add": "wl add {{.Player}}", "remove": "wl remove {{.Player}}",
				"listRegex": `Whitelisted players: (?P<names>.*)`,
			},
		}},
	}), nil)
	selected := *admin
	selected.serverUID = string(featureServersCR(t, featureServersNS, name).GetUID())
	waitAgentReachableWithin(t, &selected, name, 2*time.Minute)
	return name, &selected
}

func TestFeatureServers_Players(t *testing.T) {
	t.Parallel()
	admin := featureAdmin(t)
	name, client := featureServersPlayersGame(t, admin, "list")
	base := "/servers/" + name + "/players"
	roster := func(t *testing.T, online ...string) {
		t.Helper()
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			var got featureServersRoster
			featureServersGet(t, client, base, &got)
			slices.Sort(got.Players)
			return got.Online == len(online) && got.Max == 20 && slices.Equal(got.Players, online), fmt.Sprintf("%+v", got)
		})
	}
	moderate := func(t *testing.T, action, player, reason string) {
		t.Helper()
		var result struct {
			OK bool `json:"ok"`
		}
		featureServersDecode(t, checkedWorkloadRequest(t, client, http.MethodPost, base+"/"+action,
			map[string]any{"name": player, "reason": reason}, http.StatusOK), &result)
		if !result.OK {
			t.Fatalf("%s %s was not confirmed", action, player)
		}
	}
	type banned struct{ Name, Reason, Source string }
	bans := func(t *testing.T, want ...banned) {
		t.Helper()
		var got []banned
		featureServersGet(t, client, base+"/banned", &got)
		if !slices.Equal(got, want) {
			t.Fatalf("banned list %+v, want %+v", got, want)
		}
	}
	whitelist := func(t *testing.T, want ...string) {
		t.Helper()
		var got []string
		featureServersGet(t, client, base+"/whitelist", &got)
		if !slices.Equal(got, want) {
			t.Fatalf("whitelist %v, want %v", got, want)
		}
	}

	if !t.Run("online players and capacity are listed", func(t *testing.T) { roster(t, "alpha", "bravo") }) {
		return
	}
	t.Run("kick removes the player", func(t *testing.T) {
		moderate(t, "kick", "alpha", "idle")
		roster(t, "bravo")
		bans(t)
	})
	t.Run("ban, banned list and unban", func(t *testing.T) {
		moderate(t, "ban", "bravo", "griefing")
		roster(t)
		bans(t, banned{Name: "bravo", Reason: "griefing", Source: "Rcon"})
		moderate(t, "unban", "bravo", "")
		bans(t)
	})
	t.Run("whitelist add, list and remove", func(t *testing.T) {
		whitelist(t, "carol")
		moderate(t, "whitelist/add", "delta", "")
		whitelist(t, "carol", "delta")
		moderate(t, "whitelist/remove", "carol", "")
		whitelist(t, "delta")
	})
}

func TestFeatureServers_SteamNames(t *testing.T) {
	t.Parallel()
	admin := featureAdmin(t)
	name, client := featureServersPlayersGame(t, admin, "steamlist")

	t.Run("without a Steam key players keep their Steam ID", func(t *testing.T) {
		const id = "76561197960287930"
		var got featureServersRoster
		featureServersGet(t, client, "/servers/"+name+"/players", &got)
		if len(got.Entries) != 1 || got.Entries[0].SteamID != id || got.Entries[0].DisplayName != id || !slices.Equal(got.Players, []string{id}) {
			t.Fatalf("roster without a Steam key: %+v", got)
		}
	})
}
