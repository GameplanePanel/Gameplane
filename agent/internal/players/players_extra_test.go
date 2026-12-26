package players

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/agent/internal/caps"
	"github.com/GameplanePanel/gameplane/agent/internal/rcon"
	"github.com/GameplanePanel/gameplane/agent/internal/target"
)

func newSrv(t *testing.T, game string, rc Rcon) *httptest.Server {
	t.Helper()
	r := chi.NewRouter()
	Mount(r, rc, game, minecraftActions())
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return srv
}

func testGet(t *testing.T, url string) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	return http.DefaultClient.Do(req)
}

func testPost(t *testing.T, url, contentType string, body io.Reader) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, body)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", contentType)
	return http.DefaultClient.Do(req)
}

func TestBanHappyPath(t *testing.T) {
	rc := &fakeRcon{respond: func(string) (string, error) { return "Banned alice", nil }}
	srv := newSrv(t, "minecraft-java", rc)
	body, _ := json.Marshal(modReq{Name: "alice", Reason: "x"})
	resp, err := testPost(t, srv.URL+"/players/ban", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("status=%d body=%s", resp.StatusCode, b)
	}
	if rc.last != "ban alice x" {
		t.Fatalf("rcon=%q", rc.last)
	}
}

func TestUnbanHappyPath_IgnoresReason(t *testing.T) {
	rc := &fakeRcon{respond: func(string) (string, error) { return "Pardoned alice", nil }}
	srv := newSrv(t, "minecraft-java", rc)
	body, _ := json.Marshal(modReq{Name: "alice", Reason: "ignored"})
	resp, err := testPost(t, srv.URL+"/players/unban", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	if rc.last != "pardon alice" {
		t.Fatalf("rcon=%q", rc.last)
	}
}

func TestRunMod_InvalidJSON(t *testing.T) {
	rc := &fakeRcon{}
	srv := newSrv(t, "minecraft-java", rc)
	resp, err := testPost(t, srv.URL+"/players/kick", "application/json", strings.NewReader("not json"))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status=%d", resp.StatusCode)
	}
}

func TestServe_RconError(t *testing.T) {
	rc := &fakeRcon{respond: func(string) (string, error) {
		return "", errors.New("upstream broken: 127.0.0.1:25575")
	}}
	srv := newSrv(t, "minecraft-java", rc)
	resp, err := testGet(t, srv.URL+"/players")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	b, _ := io.ReadAll(resp.Body)
	if strings.Contains(string(b), "127.0.0.1") {
		t.Fatal("upstream detail leaked")
	}
}

func TestServe_CacheReturnsLastResult(t *testing.T) {
	count := 0
	rc := &fakeRcon{respond: func(string) (string, error) {
		count++
		return "There are 1 of a max of 20 players online: alice", nil
	}}
	srv := newSrv(t, "minecraft-java", rc)
	for i := 0; i < 3; i++ {
		resp, err := testGet(t, srv.URL+"/players")
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		_ = resp.Body.Close()
	}
	if count != 1 {
		t.Fatalf("rcon called %d times, want 1 (cache should hold)", count)
	}
}

func TestScopedPlayersAlwaysRefreshesOnBoundRoute(t *testing.T) {
	rows := []string{"Alice", "Bob", "Carol"}
	calls := 0
	rc := &fakeRcon{respond: func(string) (string, error) {
		if calls >= len(rows) {
			t.Fatal("unexpected roster lookup")
		}
		calls++
		return "There are 1 of a max of 20 players online: " + rows[calls-1], nil
	}}
	r := chi.NewRouter()
	r.Route("/v1/targets/{uid}", func(sub chi.Router) {
		sub.Use(target.Guard("current"))
		Mount(sub, rc, "minecraft-java", minecraftActions())
	})
	for _, tc := range []struct {
		path, player string
		fresh        bool
	}{
		{"/players", "Alice", false}, {"/players", "Alice", false}, {"/scoped/players", "Bob", true}, {"/scoped/players", "Carol", true}, {"/players", "Carol", false},
	} {
		rr := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/targets/current"+tc.path, nil)
		r.ServeHTTP(rr, req)
		var snap Snapshot
		if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &snap) != nil || snap.Fresh != tc.fresh || len(snap.Players) != 1 || snap.Players[0] != tc.player {
			t.Fatalf("%s returned %d: %s", tc.path, rr.Code, rr.Body)
		}
	}
}

func TestScopedPlayersReportsFreshOnlyForKnownResults(t *testing.T) {
	for _, tc := range []struct {
		reply           string
		disabled, fresh bool
	}{
		{"", true, false},
		{"unrecognized list response", false, false},
		{`{"Players":[{"faction":"red"}]}`, false, false},
		{"There are 1 of a max of 20 players online:", false, false},
		{"There are 0 of a max of 20 players online:", false, true},
	} {
		rc := &fakeRcon{respond: func(string) (string, error) {
			if tc.disabled {
				return "", rcon.ErrDisabled
			}
			return tc.reply, nil
		}}
		r := newTestRouter(t, "minecraft-java", rc)
		rr := httptest.NewRecorder()
		r.ServeHTTP(rr, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/scoped/players", nil))
		var snapshot Snapshot
		if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &snapshot) != nil || snapshot.Fresh != tc.fresh || snapshot.Players == nil {
			t.Fatalf("%s: %d %s", tc.reply, rr.Code, rr.Body)
		}
	}
}

func TestScopedRegexRosterNeedsEveryMatch(t *testing.T) {
	for _, tc := range []struct {
		reply string
		count int
		fresh bool
	}{
		{"unknown result", 0, false}, {"user: ", 0, false}, {"user:Alice\nuser: ", 1, false}, {"user:Alice", 1, true},
	} {
		rc := &fakeRcon{respond: func(string) (string, error) { return tc.reply, nil }}
		r := chi.NewRouter()
		Mount(r, rc, "game", &caps.PlayerActions{List: &caps.PlayerList{Command: "players", EntryRegex: `^user:(.*)$`}})
		for _, path := range []string{"/scoped/players", "/players"} {
			rr := httptest.NewRecorder()
			r.ServeHTTP(rr, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
			var snapshot Snapshot
			if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &snapshot) != nil || snapshot.Fresh != (tc.fresh && path == "/scoped/players") || snapshot.Online != tc.count || len(snapshot.Players) != tc.count {
				t.Fatalf("%s %q: %d %s", path, tc.reply, rr.Code, rr.Body)
			}
		}
	}
}

func TestBanned_SupportedGameSuccess(t *testing.T) {
	rc := &fakeRcon{respond: func(string) (string, error) {
		return strings.Join([]string{
			"There are 1 bans:",
			"griefer was banned by Server: rule violation",
		}, "\n"), nil
	}}
	srv := newSrv(t, "minecraft-java", rc)
	resp, err := testGet(t, srv.URL+"/players/banned")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	var got []BannedPlayer
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got) != 1 || got[0].Name != "griefer" {
		t.Fatalf("got %+v", got)
	}
	if rc.last != "banlist players" {
		t.Fatalf("rcon=%q", rc.last)
	}
}

func TestBanned_RconError(t *testing.T) {
	rc := &fakeRcon{respond: func(string) (string, error) { return "", errors.New("rcon down") }}
	srv := newSrv(t, "minecraft-java", rc)
	resp, err := testGet(t, srv.URL+"/players/banned")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status=%d", resp.StatusCode)
	}
}

func TestUnsupportedCommander_ParseBanList(t *testing.T) {
	got := unsupportedCommander{}.ParseBanList("anything")
	if got != nil {
		t.Fatalf("got %+v", got)
	}
}

// TestPlayers_UnknownRepresentationIsConsistent locks in F-106: a game with
// RCON disabled entirely and a game with RCON enabled but no recognized
// player-list format (no capabilities.players declared) must report the
// same "unknown" sentinel — online=-1, max=-1 — never the two different
// shapes (-1/-1 vs 0/0) the agent used to emit.
func TestPlayers_UnknownRepresentationIsConsistent(t *testing.T) {
	t.Parallel()

	noRCON := newSrv(t, "cs2-018-no-rcon", rcon.Disabled{})
	rconNoFormat := newSrv(t, "cs2-018-no-format", &fakeRcon{
		respond: func(string) (string, error) {
			return "hostname: my server\nplayers : 0 humans, 0 bots (16 max)\n", nil
		},
	})

	for _, srv := range []*httptest.Server{noRCON, rconNoFormat} {
		resp, err := testGet(t, srv.URL+"/players")
		if err != nil {
			t.Fatalf("GET /players: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(resp.Body)
			t.Fatalf("status=%d body=%s", resp.StatusCode, b)
		}
		var snap Snapshot
		if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if snap.Online != -1 || snap.Max != -1 {
			t.Fatalf("snapshot=%+v, want online=-1 max=-1 (unknown)", snap)
		}
	}
}
