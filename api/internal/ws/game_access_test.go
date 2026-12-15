package ws

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/go-chi/chi/v5"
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

func TestPlayerReferenceRejectsExpiryAndNameReuse(t *testing.T) {
	ctx := t.Context()
	b := access.Binding{Server: access.Server{Target: access.Target{RegistrationUID: "cluster-1", NamespaceUID: "ns-1", UID: "uid-1"}}, Snapshot: access.Snapshot{UserID: 12}}
	const id = "players.kick"
	entry := rosterEntry{Name: "Alias", UUID: "49dd9e4f-ed89-4a4e-8aff-8de7200183fc"}
	row, raw := projectPlayer(ctx, b, entry, false, false, []string{id})
	key := playerReferenceIdentity(entry, raw)
	if !auth.MatchesPlayerReference(ctx, 12, gameTarget(b), id, key, row.Targets[id]) {
		t.Fatal("fresh identity rejected")
	}
	expired := auth.PlayerReference(ctx, 12, gameTarget(b), id, key, time.Now().Add(-time.Second).Unix())
	if auth.MatchesPlayerReference(ctx, 12, gameTarget(b), id, key, expired) {
		t.Fatal("expired identity accepted")
	}
	for _, display := range []string{"User (" + strings.ToUpper(entry.UUID) + ")", "  76561197960287930  "} {
		entry.DisplayName = display
		projected, _ := projectPlayer(ctx, b, entry, false, false, nil)
		if projected.DisplayName != "Player" {
			t.Fatalf("leaked %q", display)
		}
	}
	entry.UUID = "replacement"
	if auth.MatchesPlayerReference(ctx, 12, gameTarget(b), id, playerReferenceIdentity(entry, raw), row.Targets[id]) {
		t.Fatal("reused name inherited target")
	}
}

func TestBanCannotTreatUnverifiedOrHiddenLivePlayerAsOffline(t *testing.T) {
	for _, tc := range []struct {
		name, roster string
		want         bool
	}{
		{"Alex", `{"online":0,"players":[]}`, false},
		{"Alex", `{"online":0,"fresh":true}`, false},
		{"Alex", `{"online":0,"fresh":true,"players":null}`, false},
		{"Alex", `{"online":0,"fresh":true,"players":["Alex"]}`, false},
		{"Alex", `{"online":0,"fresh":true,"players":["Alex"],"entries":[{"name":"Alex"}]}`, false},
		{"Alex", `{"online":1,"fresh":true,"players":["Alex"],"entries":[{"name":"Different"}]}`, false},
		{"Alex", `{"online":0,"players":[],"fresh":true}`, true},
		{"Other", `{"online":1,"players":["Alex"],"fresh":true}`, true},
		{"Alex", `{"online":1,"players":[],"fresh":true}`, false},
		{"Alex", `{"online":-1,"players":[],"fresh":true}`, false},
		{"Alex", `{"online":1,"players":["Alex"],"fresh":true}`, false},
		{"alex", `{"online":1,"players":["Alex"],"fresh":true}`, false},
		{"Alex ", `{"online":1,"players":["Alex"],"fresh":true}`, false},
		{"Alex reason", `{"online":1,"players":["Alex"],"fresh":true}`, false},
		{"Alex", `{"online":2,"players":["Alex","Alex"],"fresh":true}`, false},
		{"Alex", "unsupported", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agent := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/targets/current/scoped/players" || r.Method != http.MethodGet {
					t.Errorf("unexpected legacy operation %s %s", r.Method, r.URL)
				}
				if tc.roster == "unsupported" {
					http.NotFound(w, r)
					return
				}
				_, _ = io.WriteString(w, tc.roster)
			}))
			defer agent.Close()
			p := &proxy{transport: testDirectTransport(agent), remoteUID: "current"}
			route := chi.NewRouteContext()
			route.URLParams.Add("name", "alpha")
			ctx := context.WithValue(t.Context(), chi.RouteCtxKey, route)
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/servers/alpha/actions/run", nil)
			if _, ok := p.currentTarget(req, access.Binding{}, "players.ban", moderationRequest{Name: tc.name}, false); ok != tc.want {
				t.Fatalf("accepted=%v for %s", ok, tc.roster)
			}
			if _, ok := p.currentTarget(req, access.Binding{}, "players.ban", moderationRequest{Name: tc.name}, true); ok {
				t.Fatal("missing native ban capability accepted")
			}
		})
	}
}
