package ws

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
)

func TestProjectedPlayerHidesRepeatedIDsAndBindsShortLivedTarget(t *testing.T) {
	b := access.Binding{Server: access.Server{Target: access.Target{RegistrationUID: "cluster-1", NamespaceUID: "ns-1", UID: "uid-1"}}, Snapshot: access.Snapshot{UserID: 12}}
	entry := rosterEntry{DisplayName: "76561197960287930", SteamID: "76561197960287930", Faction: "blue", Source: "author", Reason: "private"}
	row, raw := projectPlayer(t.Context(), b, entry, false, false, []string{"players.kick"})
	data, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{entry.SteamID, entry.Faction, entry.Source, entry.Reason} {
		if strings.Contains(string(data), value) {
			t.Fatalf("projection revealed %q", value)
		}
	}
	ref := row.Targets["players.kick"]
	if row.DisplayName != "Player" || !auth.MatchesPlayerReference(t.Context(), 12, gameTarget(b), "players.kick", raw, ref) {
		t.Fatal("current target not resolvable")
	}
	for _, bad := range []bool{
		auth.MatchesPlayerReference(t.Context(), 13, gameTarget(b), "players.kick", raw, ref),
		auth.MatchesPlayerReference(t.Context(), 12, gameTarget(b), "players.ban", raw, ref),
		auth.MatchesPlayerReference(t.Context(), 12, [3]string{"cluster-1", "ns-1", "replacement"}, "players.kick", raw, ref),
		auth.MatchesPlayerReference(t.Context(), 12, gameTarget(b), "players.kick", "another", ref),
	} {
		if bad {
			t.Fatal("reference crossed moderation boundary")
		}
	}
}
