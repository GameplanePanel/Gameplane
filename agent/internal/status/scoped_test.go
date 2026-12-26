package status

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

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
