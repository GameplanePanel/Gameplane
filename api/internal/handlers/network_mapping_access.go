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

func advertisedMappings(tmpl *unstructured.Unstructured, value any) bool {
	requested, ok := remotePorts(value)
	return ok && len(requested) > 0 && advertisedPorts(tmpl, requested)
}

// The DNS, Service and tunnel controllers each use advertised ports only.
// Consume the locally built set so all requested names have to match.
func advertisedPorts[T any](tmpl *unstructured.Unstructured, requested map[string]T) bool {
	if tmpl == nil {
		return false
	}
	ports, found, err := unstructured.NestedSlice(tmpl.Object, "spec", "ports")
	if err != nil || !found {
		return false
	}
	seen := map[string]bool{}
	for _, raw := range ports {
		port, _ := raw.(map[string]any)
		name, _ := port["name"].(string)
		if name == "" || seen[name] {
			return false
		}
		seen[name] = true
		switch port["protocol"] {
		case nil, "", "UDP", "TCP":
			if port["advertise"] == true {
				delete(requested, name)
			}
		}
	}
	return len(requested) == 0
}

// A retained FRP configuration requires at least one mapping. Clearing the
// last one is only meaningful in a parent save that removes the FRP block.
func parentRemovesFRP(obj *unstructured.Unstructured) bool {
	tunnel, _, err := unstructured.NestedMap(obj.Object, "spec", "networking", "tunnel")
	return err == nil && tunnel["frp"] == nil && (tunnel["enabled"] != true || tunnel["provider"] != "frp")
}

func mappingFieldBlocked(b access.Binding, rq access.Request, gates access.Gates) bool {
	return len(b.Snapshot.Decide(rq, gates).Blocks) != 0
}

func mappingDecision(r *http.Request, b access.Binding, rq access.Request, value any) access.Decision {
	out := access.Decision{Request: rq, Status: access.Unavailable}
	if rq.Operation.Transport != "HTTP" || (rq.Operation.Name != "PUT /servers/{name}/settings/networking" && rq.Operation.Name != "PUT /servers/{name}") {
		return out
	}
	old, _, err := unstructured.NestedFieldCopy(b.Server.Object.Object, fieldPath("networking", "tunnel.frp.remotePorts")...)
	ids, ok := mappingChanges(old, value)
	if err != nil || !ok || rq.Selector != (sa.Selector{Field: "tunnel.frp.remotePorts"}) {
		return out
	}
	if value == nil {
		if rq.Operation.Name != "PUT /servers/{name}" || len(ids) == 0 {
			return out
		}
	} else if !advertisedMappings(b.Server.ContentTemplate(), value) {
		return out
	}
	if len(ids) == 0 {
		// A pure reorder is an edit. Reposting the same list also cannot
		// turn a redacted view grant into update authority.
		ids = []string{"network.mappings.edit"}
	}
	gates := b.Server.Gates(r.Context())
	if mappingFieldBlocked(b, rq, gates) {
		out.Status = access.Denied
		return out
	}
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
