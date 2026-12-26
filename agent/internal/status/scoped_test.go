package status

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/agent/internal/caps"
	"github.com/GameplanePanel/gameplane/agent/internal/target"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"github.com/go-chi/chi/v5"
)

func scopedStatusRouter(s *Source) http.Handler {
	r := chi.NewRouter()
	r.Route("/v1/targets/{uid}", func(r chi.Router) {
		r.Use(target.Guard("original"))
		s.MountScoped(r)
	})
	return r
}

func metricKey(m sa.StatusMetric) string {
	return m.ID + ":" + m.Definition("test-game", "source")
}

func readScoped(t *testing.T, router http.Handler, keys []string, status int) []sa.MetricReading {
	t.Helper()
	path := "/v1/targets/original" + sa.ScopedStatus + "?" + url.Values{"metric": keys}.Encode()
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
	if rec.Code != status || strings.Contains(rec.Body.String(), "private") {
		t.Fatalf("scoped status %d, want %d: %s", rec.Code, status, rec.Body)
	}
	if status != http.StatusOK {
		return nil
	}
	var results []sa.MetricReading
	if err := json.Unmarshal(rec.Body.Bytes(), &results); err != nil {
		t.Fatal(err)
	}
	return results
}

func TestScopedStatusVerifiesWholeSelectionBeforeQueryingAndCachesOnlySelectedMetrics(t *testing.T) {
	spec := sampleStatus()
	tps, seed := spec.Metrics[0], spec.Metrics[1]
	rc := &fakeRcon{respond: func(cmd string) (string, error) {
		if cmd != "tps" {
			t.Errorf("queried an unselected metric: %q", cmd)
		}
		return "TPS: 18.5 private", nil
	}}
	s := NewForGame(rc, spec, "test-game", "source")
	r := scopedStatusRouter(s)
	for _, path := range []string{sa.ScopedStatus, "/v1/targets/replaced" + sa.ScopedStatus} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path+"?metric="+metricKey(tps), nil))
		if rec.Code == http.StatusOK {
			t.Fatalf("accepted %q", path)
		}
	}
	key := metricKey(tps)
	for _, keys := range [][]string{nil, {key, key}, {"tps:"}, {key, "missing:unknown"},
		{key, "seed:" + seed.Definition("old-game", "source")}, {"tps:" + tps.Definition("test-game", "telnet")}} {
		readScoped(t, r, keys, http.StatusConflict)
	}
	if rc.count() != 0 {
		t.Fatalf("ran %d commands before validating all selections", rc.count())
	}
	for range 2 {
		rows := readScoped(t, r, []string{key}, http.StatusOK)
		if len(rows) != 1 || rows[0].ID != tps.ID || rows[0].Value != "18.5" || rows[0].Definition != tps.Definition("test-game", "source") {
			t.Fatalf("incorrect scoped response: %#v", rows)
		}
	}
	if rc.count() != 1 {
		t.Fatalf("same declared metric ran %d times", rc.count())
	}
	// A cached reading still needs an exact implementation match.
	for _, change := range []func(*sa.StatusMetric){
		func(m *sa.StatusMetric) { m.Command = "other" },
		func(m *sa.StatusMetric) { m.Regex = "(?P<value>.*)" },
		func(m *sa.StatusMetric) { m.DisplayName = "different" },
		func(m *sa.StatusMetric) { m.Unit = "ms" },
		func(m *sa.StatusMetric) { m.Performance = performanceSpec().Metrics[0].Performance },
	} {
		changed := tps
		change(&changed)
		readScoped(t, r, []string{metricKey(changed)}, http.StatusConflict)
	}
	ambiguous := tps
	ambiguous.Regex = "["
	spec.Metrics = append(spec.Metrics, ambiguous)
	r = scopedStatusRouter(NewForGame(rc, spec, "test-game", "source"))
	readScoped(t, r, []string{key}, http.StatusConflict)
	spec = sampleStatus()
	spec.Metrics[0].Command = "save-all flush"
	r = scopedStatusRouter(NewForGame(rc, spec, "test-game", "source"))
	readScoped(t, r, []string{key}, http.StatusConflict)
	if rc.count() != 1 {
		t.Fatal("an invalid or ambiguous declaration triggered another read")
	}
}

func TestScopedStatusDoesNotDriveOrReplaceAutomaticSamples(t *testing.T) {
	spec := performanceSpec()
	rc := &fakeRcon{respond: func(string) (string, error) { return "TPS: 0 Tick: 50 private", nil }}
	s := NewForGame(rc, spec, "test-game", "source")
	r := scopedStatusRouter(s)
	key := metricKey(spec.Metrics[0])
	readScoped(t, r, []string{key}, http.StatusNoContent)
	if rc.count() != 0 {
		t.Fatal("dashboard initiated an automatic cycle")
	}
	s.refresh(t.Context())
	rows := readScoped(t, r, []string{key}, http.StatusOK)
	if len(rows) != 1 || rows[0].ID != "tps" || rows[0].Value != "0" {
		t.Fatalf("selected automatic readout: %#v", rows)
	}
	changed := performanceSpec().Metrics[0]
	*changed.Performance.DegradedThreshold = "19"
	readScoped(t, r, []string{metricKey(changed)}, http.StatusConflict)
	s.mu.Lock()
	s.lastFetch = time.Now().Add(-performanceFreshness)
	s.mu.Unlock()
	rows = readScoped(t, r, []string{key}, http.StatusOK)
	if len(rows) != 1 || rows[0].Value != "" || rc.count() != 1 || len(s.samples) != 2 || s.samples["tick"].value != .05 {
		t.Fatalf("invalid stale readout or altered monitoring samples: %#v, calls=%d, samples=%#v", rows, rc.count(), s.samples)
	}
}

func TestStatusRejectsKnownEffectsBeforeAutomaticAndRequestedQueries(t *testing.T) {
	for _, tc := range []struct {
		game, protocol string
		commands       []string
	}{
		{"minecraft-java", "source", []string{"difficulty hard", "seed; minecraft:difficulty easy", "/ban Alex", "list", "whitelist list"}},
		{"palworld", "palworld", []string{"announce hi", "save", "players", "settings", "metrics\nSAVE"}},
		{"vintage-story", "source", []string{"stats", "list clients", "autosavenow"}},
		{"ark-survival-evolved", "source", []string{"ListPlayers", "admincheat SaveWorld"}},
		{"nuclear-option", "nuclearoption", []string{"get-player-list", "banlist-add 12", "set-time-remaining 10.0"}},
	} {
		t.Run(tc.game, func(t *testing.T) {
			rc := &fakeRcon{respond: func(command string) (string, error) {
				if command != "tps" {
					t.Errorf("executed protected command %q", command)
				}
				return "TPS: 18 private", nil
			}}
			var unsafe []sa.StatusMetric
			for i, cmd := range tc.commands {
				unsafe = append(unsafe, sa.StatusMetric{ID: fmt.Sprintf("hidden-%d", i), Command: cmd, Regex: "(?P<value>.*)"})
			}
			// Even a protected readout marked for performance must not
			// opt other rows into polling or reach the legacy status route.
			unsafe[0].Performance = performanceSpec().Metrics[0].Performance
			s := NewForGame(rc, &caps.Status{Metrics: unsafe}, tc.game, tc.protocol)
			if s.automatic {
				t.Fatal("rejected query enabled monitoring")
			}
			legacy := httptest.NewRecorder()
			s.serve(legacy, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/status", nil))
			if legacy.Code != http.StatusOK || strings.TrimSpace(legacy.Body.String()) != "[]" || rc.count() != 0 {
				t.Fatalf("legacy request returned %d %s after %d calls", legacy.Code, legacy.Body, rc.count())
			}
			// A valid sibling can enable automatic polling. It must be the
			// only command executed, including when the invalid rows come first.
			visible := sampleStatus().Metrics[0]
			visible.Performance = performanceSpec().Metrics[0].Performance
			s = NewForGame(rc, &caps.Status{Metrics: append(unsafe, visible)}, tc.game, tc.protocol)
			if !s.automatic {
				t.Fatal("valid opt-in was lost")
			}
			router := scopedStatusRouter(s)
			key := visible.ID + ":" + visible.Definition(tc.game, tc.protocol)
			for _, m := range unsafe {
				if s.definitions[m.ID] != "" {
					t.Errorf("unsafe query %q has a binding", m.Command)
				}
				readScoped(t, router, []string{key, m.ID + ":legacy"}, http.StatusConflict)
			}
			if rc.count() != 0 {
				t.Fatal("a rejected selection executed RCON")
			}
			s.refresh(t.Context())
			rows := readScoped(t, router, []string{key}, http.StatusOK)
			if len(rows) != 1 || rows[0].ID != "tps" || rows[0].Value != "18" || len(s.snapshot()) != 1 || len(s.samples) != 1 || rc.count() != 1 {
				t.Fatalf("wrong monitoring projection: rows=%#v samples=%#v calls=%d", rows, s.samples, rc.count())
			}
		})
	}
}

func TestStatusUsesOnlyTheReviewedMinecraftListExtraction(t *testing.T) {
	count := sa.StatusMetric{ID: "online", Command: "list", Regex: `There are (?P<value>\d+) of a max`}
	names := sa.StatusMetric{ID: "names", Command: "list", Regex: `players online: (?P<value>.*)`}
	rc := &fakeRcon{respond: func(cmd string) (string, error) {
		if cmd != "list" {
			t.Errorf("unexpected command %q", cmd)
		}
		return "There are 1 of a max of 10 players online: private", nil
	}}
	s := NewForGame(rc, &caps.Status{Metrics: []sa.StatusMetric{names, count}}, "minecraft-java", "source")
	router := scopedStatusRouter(s)
	key := "online:" + count.Definition("minecraft-java", "source")
	readScoped(t, router, []string{key, "names:legacy"}, http.StatusConflict)
	if rc.count() != 0 || len(s.metrics) != 1 || s.metrics[0].id != "online" {
		t.Fatal("roster extraction was compiled or fetched")
	}
	rows := readScoped(t, router, []string{key}, http.StatusOK)
	if len(rows) != 1 || rows[0].ID != "online" || rows[0].Value != "1" || rc.count() != 1 {
		t.Fatalf("unexpected anonymous count: %#v after %d calls", rows, rc.count())
	}
}

func TestPalworldMonitoringExcludesProtectedCommandsAndProjectsOnlySelectedValues(t *testing.T) {
	fps := sa.StatusMetric{ID: "server-fps", Command: "metrics", Unit: "FPS",
		Regex:       `"serverfps"\s*:\s*(?P<value>[0-9]+)\s*[,}]`,
		Performance: &sa.PerformanceMetric{Signal: "frame_rate", Unit: "per_second"}}
	count := sa.StatusMetric{ID: "online", Command: "metrics", Regex: `"currentplayernum":(?P<value>\d+)`}
	spec := &caps.Status{Metrics: []sa.StatusMetric{
		fps, count,
		{ID: "settings", Command: "settings", Regex: "(?P<value>.*)"},
		{ID: "players", Command: "players", Regex: "(?P<value>.*)"},
		{ID: "save", Command: "save", Regex: "(?P<value>.*)"},
	}}
	rc := &fakeRcon{respond: func(cmd string) (string, error) {
		if cmd != "metrics" {
			t.Errorf("unexpected Palworld command %q", cmd)
		}
		return `{"serverfps":30,"currentplayernum":2,"maxplayernum":10,"extra":"private"}`, nil
	}}
	s := NewForGame(rc, spec, "palworld", "palworld")
	router := scopedStatusRouter(s)
	fpsKey := "server-fps:" + fps.Definition("palworld", "palworld")
	readScoped(t, router, []string{fpsKey}, http.StatusNoContent)
	if rc.count() != 0 {
		t.Fatal("dashboard triggered a monitoring cycle")
	}
	s.refresh(t.Context())
	rows := readScoped(t, router, []string{fpsKey}, http.StatusOK)
	if len(rows) != 1 || rows[0].ID != "server-fps" || rows[0].Value != "30" || len(s.samples) != 1 || s.samples["server-fps"].value != 30 {
		t.Fatalf("wrong FPS projection: %#v, samples %#v", rows, s.samples)
	}
	rows = readScoped(t, router, []string{"online:" + count.Definition("palworld", "palworld")}, http.StatusOK)
	if len(rows) != 1 || rows[0].ID != "online" || rows[0].Value != "2" || len(s.snapshot()) != 2 || rc.count() != 1 {
		t.Fatalf("wrong count projection or duplicate query: %#v, calls=%d", rows, rc.count())
	}
}
