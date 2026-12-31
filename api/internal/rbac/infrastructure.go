package rbac

import (
	"net/http"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// Each route admits only its own historical broad effect. Object-dependent
// operations are narrowed further by the handler after reading the object.
type infrastructureDuty struct{ key, broad string }

func (d infrastructureDuty) granted(u *auth.User, cl, ns string) bool {
	return d.grantedBy(ns, func(key, namespace string) bool { return u.Can(key, true, cl, namespace) })
}

func (d infrastructureDuty) grantedBy(ns string, has func(key, namespace string) bool) bool {
	p, ok := fleetRegistry[d.key]
	if !ok {
		return false
	}
	if p.Scope == FleetCluster {
		ns = ""
	}
	if !has(d.key, ns) && (d.broad == "" || !has(d.broad, ns)) {
		return false
	}
	for _, required := range p.Operations[0].Views {
		allowed := false
		for _, key := range required.AnyOf {
			if has(key, ns) {
				allowed = true
				break
			}
			switch key {
			case "moduleSources:read", "modules:installed:read", "modules:catalog:read":
				allowed = has("modules:read", "")
			case "captures:server:read", "captures:node:read":
				allowed = has("captures:manage", ns)
			}
			if allowed {
				break
			}
		}
		if !allowed {
			return false
		}
	}
	return true
}

// InfrastructureAllowed checks one concrete fleet dispatch and all catalog
// views for that dispatch. Callers supply a historical key only on its routes.
func InfrastructureAllowed(u *auth.User, cluster, namespace, key, historical string) bool {
	return (infrastructureDuty{key, historical}).granted(u, cluster, namespace)
}

var infrastructureRoutes = map[string]infrastructureDuty{
	"GET /modules":                         {"modules:installed:read", "modules:read"},
	"GET /modules/{}":                      {"modules:installed:read", "modules:read"},
	"GET /modules/{}/locales/{}":           {"modules:installed:read", "modules:read"},
	"GET /modules/{}/changelog":            {"modules:installed:read", "modules:read"},
	"GET /modules/{}/update":               {"modules:installed:read", "modules:read"},
	"POST /modules/{}/update":              {"modules:upgrade", "modules:manage"},
	"POST /modules":                        {"modules:install", "modules:manage"},
	"PATCH /modules/{}":                    {"modules:upgrade", "modules:manage"},
	"DELETE /modules/{}":                   {"modules:uninstall", "modules:manage"},
	"GET /modules/catalog":                 {"modules:catalog:read", "modules:read"},
	"GET /modules/catalog/{}/changelog":    {"modules:catalog:read", "modules:read"},
	"GET /modules/sources":                 {"moduleSources:read", "modules:read"},
	"POST /modules/sources":                {"moduleSources:create", "modules:manage"},
	"PUT /modules/sources/{}":              {"moduleSources:edit", "modules:manage"},
	"DELETE /modules/sources/{}":           {"moduleSources:delete", "modules:manage"},
	"POST /modules/sources/{}/upload":      {"moduleSources:upload", "modules:manage"},
	"DELETE /modules/sources/{}/upload/{}": {"moduleSources:removeUpload", "modules:manage"},
	"GET /modules/builder/archetypes":      {"modules:author", "modules:read"},
	"POST /modules/builder/scaffold":       {"modules:author", "modules:manage"},
	"POST /modules/builder/validate":       {"modules:author", "modules:manage"},
	"POST /modules/builder/preview":        {"modules:author", "modules:manage"},
	"POST /modules/builder/export":         {"modules:author", "modules:manage"},
	"POST /templates":                      {"templates:create", "templates:write"},
	"PUT /templates/{}":                    {"templates:edit", "templates:write"},
	"DELETE /templates/{}":                 {"templates:delete", "templates:write"},
	"POST /servers":                        {"servers:create", "servers:write"},
}

func attributeInfrastructure(req *http.Request, rt *access.Runtime) {
	if req.Method == http.MethodGet {
		return
	}
	d, ok := infrastructureDutyFor(req.Method, req.URL.Path)
	if !ok {
		return
	}
	def := fleetRegistry[d.key]
	ns := "*"
	if def.Scope == FleetNamespace {
		var err error
		ns, err = scope.Resolve(req)
		if err != nil {
			return
		}
	}
	id, err := rt.Registry.ResolveWorkloadScope(req.Context(), scope.RequestedCluster(req), ns)
	if err != nil {
		return
	}
	audit.Attribute(req.Context(), id, d.key, def.Operations[0].Target)
}

func infrastructureDutyFor(method, path string) (infrastructureDuty, bool) {
	p := strings.Split(strings.Trim(path, "/"), "/")
	switch p[0] {
	case "templates":
		if len(p) == 2 {
			p[1] = "{}"
		}
	case "modules":
		if len(p) > 1 {
			switch p[1] {
			case "sources":
				if len(p) > 2 {
					p[2] = "{}"
				}
				if len(p) == 5 && p[3] == "upload" {
					p[4] = "{}"
				}
			case "catalog":
				if len(p) == 4 && p[3] == "changelog" {
					p[2] = "{}"
				}
			case "builder":
			default:
				p[1] = "{}"
				if len(p) == 4 && p[2] == "locales" {
					p[3] = "{}"
				}
			}
		}
	}
	d, ok := infrastructureRoutes[method+" /"+strings.Join(p, "/")]
	return d, ok
}

// InfrastructureRoute authorizes the concrete request for the selected
// workload cluster. Namespace requests must also satisfy placement selection.
func InfrastructureRoute(u *auth.User, req *http.Request) (matched, allowed bool) {
	d, ok := infrastructureDutyFor(req.Method, req.URL.Path)
	if strings.Split(strings.Trim(req.URL.Path, "/"), "/")[0] == "backup-destinations" {
		p := strings.Split(strings.Trim(req.URL.Path, "/"), "/")
		ns, err := scope.Resolve(req)
		if err != nil {
			return true, false
		}
		cl := scope.RequestedCluster(req)
		switch {
		case req.Method == http.MethodGet && (len(p) == 1 || len(p) == 2):
			return true, u.Can("destinations:read", true, cl, ns) || u.Can("destinations:use", true, cl, ns)
		case req.Method == http.MethodPost && len(p) == 1:
			for _, verb := range []string{"create", "edit", "replaceCredential"} {
				if InfrastructureAllowed(u, cl, ns, "destinations:"+verb, "destinations:manage") {
					return true, true
				}
			}
			return true, false
		case req.Method == http.MethodDelete && len(p) == 2:
			return true, InfrastructureAllowed(u, cl, ns, "destinations:delete", "destinations:manage")
		default:
			return true, false
		}
	}
	if !ok {
		return false, false
	}
	ns := ""
	if fleetRegistry[d.key].Scope == FleetNamespace {
		var err error
		ns, err = scope.Resolve(req)
		if err != nil {
			return true, false
		}
	}
	return true, d.granted(u, scope.RequestedCluster(req), ns)
}
