package handlers

import (
	"net/http"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"
)

func remotePorts(value any) (map[string]int64, bool) {
	out := map[string]int64{}
	if value == nil {
		return out, true
	}
	rows, ok := value.([]any)
	if !ok || len(rows) > 16 {
		return nil, false
	}
	used := map[int64]bool{}
	for _, raw := range rows {
		row, ok := raw.(map[string]any)
		if !ok || len(row) != 2 {
			return nil, false
		}
		name, ok := row["name"].(string)
		if !ok || len(validation.IsDNS1123Label(name)) != 0 {
			return nil, false
		}
		var port int64
		switch n := row["remotePort"].(type) {
		case int64:
			port = n
		case float64:
			port = int64(n)
			if float64(port) != n {
				return nil, false
			}
		default:
			return nil, false
		}
		if port < 1 || port > 65535 || used[port] || out[name] != 0 {
			return nil, false
		}
		used[port] = true
		out[name] = port
	}
	return out, true
}

func mappingChanges(before, after any) ([]string, bool) {
	a, ok := remotePorts(before)
	if !ok {
		return nil, false
	}
	b, ok := remotePorts(after)
	if !ok {
		return nil, false
	}
	var add, edit, remove bool
	for k, port := range b {
		switch {
		case a[k] == 0:
			add = true
		case a[k] != port:
			edit = true
		}
	}
	for k := range a {
		if b[k] == 0 {
			remove = true
		}
	}
	var out []string
	if add {
		out = append(out, "network.mappings.add")
	}
	if edit {
		out = append(out, "network.mappings.edit")
	}
	if remove {
		out = append(out, "network.mappings.remove")
	}
	return out, true
}

func mappingDecision(r *http.Request, b access.Binding, rq access.Request, value any) access.Decision {
	out := access.Decision{Request: rq, Status: access.Unavailable}
	if rq.Operation.Transport != "HTTP" || (rq.Operation.Name != "PUT /servers/{name}/settings/networking" && rq.Operation.Name != "PUT /servers/{name}") {
		return out
	}
	old, _, err := unstructured.NestedFieldCopy(b.Server.Object.Object, fieldPath("networking", "tunnel.frp.remotePorts")...)
	ids, ok := mappingChanges(old, value)
	if err != nil || !ok {
		return out
	}
	gates := b.Server.Gates(r.Context())
	base := gates.Resolve
	gates.Resolve = func(check access.Request, a sa.Action) ([]access.Request, bool) {
		if a.Check == "each-mapping-change" {
			return nil, true
		}
		return base(check, a)
	}
	view := "settings.networking.view"
	out = b.Snapshot.Decide(access.Request{Action: view, Selector: sa.Selector{Field: "tunnel.frp.remotePorts"}, Operation: access.Projection(view)}, gates)
	out.Request = rq
	for _, id := range ids {
		d := b.Snapshot.Decide(access.Request{Action: id, Operation: rq.Operation}, gates)
		out.Needed = append(out.Needed, d)
		if d.Status != access.Permitted {
			out.Status = d.Status
			out.Missing = append(out.Missing, id)
		}
	}
	return out
}
