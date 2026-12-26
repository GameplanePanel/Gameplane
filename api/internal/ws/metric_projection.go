package ws

import (
	"context"
	"net/http"
	"net/url"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/strictjson"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

type displayMetric struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName,omitempty"`
	Value       string `json:"value"`
	Unit        string `json:"unit,omitempty"`
}

type selectedMetric struct {
	selector sa.Selector
	proof    string
	display  displayMetric
}

func allowedMetric(ctx context.Context, b access.Binding, id string) (sa.Selector, bool) {
	r := b.Server.Request("metrics.view", sa.Selector{Field: id}, sa.Operation{
		Transport: "HTTP", Name: "GET /servers/{name}/status",
	})
	return r.Selector, r.Selector.Definition != "" && b.Snapshot.Decide(r, b.Server.Gates(ctx)).Status == access.Permitted
}

func selectMetrics(ctx context.Context, b access.Binding) []selectedMetric {
	var selected []selectedMetric
	for _, id := range b.Server.MetricIDs() {
		selector, permitted := allowedMetric(ctx, b, id)
		if !permitted {
			continue
		}
		m, proof := b.Server.MetricImplementation(id)
		if proof != "" {
			selected = append(selected, selectedMetric{selector: selector, proof: proof,
				display: displayMetric{ID: id, DisplayName: m.DisplayName, Unit: m.Unit}})
		}
	}
	return selected
}

// Read only the selected IDs. A baseline upgrade can leave an older game
// pod running under the same GameServer UID with different status commands.
func (p *proxy) fetchMetrics(req *http.Request, namespace string, selected []selectedMetric) (map[string]string, bool) {
	query := url.Values{"namespace": {namespace}}
	want := make(map[string]string, len(selected))
	for _, m := range selected {
		want[m.display.ID] = m.proof
		query.Add("metric", m.display.ID+":"+m.proof)
	}
	get := req.Clone(req.Context())
	get.URL.RawQuery = query.Encode()
	get.Body, get.ContentLength = http.NoBody, 0
	buf, ok := gameResult(get, p.httpProxy(sa.ScopedStatus))
	if !ok {
		return nil, false
	}
	if buf.status == http.StatusNoContent {
		return nil, buf.body.Len() == 0
	}
	var rows []sa.MetricReading
	if buf.status != http.StatusOK || !strictjson.Decode(buf.body.Bytes(), &rows) || len(rows) != len(selected) {
		return nil, false
	}
	values := make(map[string]string, len(rows))
	for _, row := range rows {
		if row.Definition == "" || want[row.ID] != row.Definition {
			return nil, false
		}
		delete(want, row.ID)
		values[row.ID] = row.Value
	}
	return values, len(want) == 0
}

func (p *proxy) metricResponse(w http.ResponseWriter, req *http.Request, b access.Binding) {
	ctx := req.Context()
	selected := selectMetrics(ctx, b)
	if len(selected) == 0 {
		http.Error(w, "no visible readouts", http.StatusForbidden)
		return
	}
	values, ok := p.fetchMetrics(req, b.Server.Target.Namespace, selected)
	if !ok {
		http.Error(w, "readouts unavailable", http.StatusBadGateway)
		return
	}
	live, current := refreshGameBinding(ctx, b, "")
	var permitted bool
	out := []displayMetric{}
	if current {
		for _, m := range selected {
			selector, allowed := allowedMetric(ctx, live, m.display.ID)
			if !allowed || selector != m.selector {
				continue
			}
			permitted = true
			if value, found := values[m.display.ID]; found {
				m.display.Value = value
				out = append(out, m.display)
			}
		}
	}
	if !permitted {
		http.Error(w, "no visible readouts", http.StatusForbidden)
		return
	}
	writeJSON(w, out)
}
