package status

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/GameplanePanel/gameplane/agent/internal/caps"
	"github.com/GameplanePanel/gameplane/agent/internal/httpjson"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"github.com/go-chi/chi/v5"
)

type cachedReading struct {
	value string
	at    time.Time
}

// NewForGame binds the scoped route to the declarations this agent loaded at
// startup. Duplicate IDs are ambiguous even when only one row compiled.
func NewForGame(rc Rcon, spec *caps.Status, game, protocol string) *Source {
	s := New(rc, spec)
	if spec == nil || len(spec.Metrics) > sa.MaxStatusMetrics {
		return s
	}
	s.definitions = make(map[string]string, len(spec.Metrics))
	for _, m := range spec.Metrics {
		if _, seen := s.definitions[m.ID]; seen {
			s.definitions[m.ID] = ""
		} else {
			s.definitions[m.ID] = m.Definition(game, protocol)
		}
	}
	return s
}

// MountScoped registers the readout protocol only below the target UID guard.
func (s *Source) MountScoped(r chi.Router) {
	r.Get(sa.ScopedStatus, s.serveScoped)
}

func (s *Source) selectedMetrics(raw string) ([]metric, bool) {
	q, err := url.ParseQuery(raw)
	if err != nil {
		return nil, false
	}
	// The direct transport retains the resolved namespace. The gateway
	// carries it in the target path instead.
	q.Del("namespace")
	keys := q["metric"]
	if len(q) != 1 || len(keys) == 0 || len(keys) > sa.MaxStatusMetrics {
		return nil, false
	}
	want := make(map[string]bool, len(keys))
	for _, key := range keys {
		id, definition, ok := strings.Cut(key, ":")
		if !ok || want[id] || definition == "" || s.definitions[id] != definition {
			return nil, false
		}
		want[id] = true
	}
	selected := make([]metric, 0, len(keys))
	for _, m := range s.metrics {
		if want[m.id] {
			selected = append(selected, m)
		}
	}
	return selected, len(selected) == len(keys)
}

func (s *Source) serveScoped(w http.ResponseWriter, req *http.Request) {
	selected, ok := s.selectedMetrics(req.URL.RawQuery)
	if !ok {
		http.Error(w, "metric selection unavailable", http.StatusConflict)
		return
	}
	values := s.scopedValues(req.Context(), selected)
	if len(values) == 0 {
		// Monitoring has no completed cycle yet, or RCON is disabled.
		w.WriteHeader(http.StatusNoContent)
		return
	}
	out := make([]sa.MetricReading, 0, len(selected))
	for _, m := range selected {
		val, found := values[m.id]
		if !found {
			http.Error(w, "incomplete readouts", http.StatusServiceUnavailable)
			return
		}
		out = append(out, sa.MetricReading{ID: m.id, Definition: s.definitions[m.id], Value: val})
	}
	httpjson.Write(w, http.StatusOK, out)
}

func (s *Source) scopedValues(ctx context.Context, selected []metric) map[string]string {
	values := make(map[string]string, len(selected))
	if s.automatic {
		// Monitoring alone owns this cache and its refresh schedule.
		for _, row := range s.snapshot() {
			values[row.ID] = row.Value
		}
		return values
	}
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()
	if ctx.Err() != nil {
		return nil
	}
	var missing []metric
	for _, m := range selected {
		if entry, ok := s.onDemand[m.id]; ok && time.Since(entry.at) < cacheTTL {
			values[m.id] = entry.value
		} else {
			missing = append(missing, m)
		}
	}
	if len(missing) != 0 {
		results, _ := s.fetch(ctx, missing)
		if ctx.Err() != nil || len(results) != len(missing) {
			return nil
		}
		if s.onDemand == nil {
			s.onDemand = make(map[string]cachedReading)
		}
		now := time.Now()
		for _, row := range results {
			s.onDemand[row.ID] = cachedReading{value: row.Value, at: now}
			values[row.ID] = row.Value
		}
	}
	return values
}
