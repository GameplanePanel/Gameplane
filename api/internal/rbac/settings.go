package rbac

import (
	"net/http"
	"slices"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

var panelSections = []string{"general", "auth", "notifications", "telemetry", "i18n", "modRegistries"}

// SectionAllowed checks the actual effect and accepts a separately supplied
// section view. Historical config grants retain their original field envelope.
func SectionAllowed(u *auth.User, section, effect string) bool {
	if !slices.Contains(panelSections, section) {
		return false
	}
	can := func(key string) bool { return u.Can(key, false, "", "") }
	view := can("config:read") || can("config:"+section+":read")
	if effect == "read" {
		return view
	}
	if section == "auth" {
		return view && u.IsPrimaryAdmin()
	}
	return view && (can("config:manage") || can("config:"+section+":"+effect))
}

// CanRotateInstallID requires the same view as the ID returned by the reset.
func CanRotateInstallID(u *auth.User) bool {
	return u.Can("config:read", false, "", "") && SectionAllowed(u, "telemetry", "manage")
}

// CanReadRegistryShare preserves the historical redacted GET for config:manage.
func CanReadRegistryShare(u *auth.User) bool {
	return u.Can("config:manage", false, "", "") || u.Can("config:modRegistries:read", false, "", "")
}

// CanReadRootPolicy checks the cluster-wide switch, including the historical
// local config read. Workload field views are evaluated separately.
func CanReadRootPolicy(u *auth.User, cluster string) bool {
	return u.Can("security:rootOverrides:read", true, cluster, "") ||
		(cluster == scope.DefaultCluster && u.Can("config:read", false, "", ""))
}

// CanChangeRootPolicy checks the direction requested on this exact cluster.
func CanChangeRootPolicy(u *auth.User, cluster string, enable bool) bool {
	action := "security:rootOverrides:disable"
	if enable {
		action = "security:rootOverrides:enable"
	}
	return CanReadRootPolicy(u, cluster) && (u.Can(action, true, cluster, "") ||
		(cluster == scope.DefaultCluster && u.Can("config:manage", false, "", "")))
}

// Preserve the unknown-section validation error for a full settings editor
// without forwarding an unrecognized operation to a handler. A section-only
// grant cannot inspect arbitrary keys or a protected, known section.
func unknownConfigWrite(u *auth.User, r *http.Request) bool {
	section, ok := strings.CutPrefix(r.URL.Path, "/admin/config/")
	return ok && r.Method == http.MethodPut && section != "" && !strings.Contains(section, "/") &&
		!slices.Contains(panelSections, section) &&
		u.Can("config:read", false, "", "") && u.Can("config:manage", false, "", "")
}

func settingsRoute(u *auth.User, r *http.Request) (matched, allowed bool) {
	path := strings.TrimSuffix(r.URL.Path, "/")
	p := strings.Split(strings.TrimPrefix(path, "/"), "/")
	method := r.Method
	if path == "/security-settings" {
		cluster := scope.RequestedCluster(r)
		return true, method == "GET" && CanReadRootPolicy(u, cluster) || method == "PUT" && (CanChangeRootPolicy(u, cluster, false) || CanChangeRootPolicy(u, cluster, true))
	}
	if len(p) < 2 || p[0] != "admin" {
		return false, false
	}
	switch p[1] {
	case "config":
		if len(p) == 2 && method == "GET" {
			for _, section := range panelSections {
				if SectionAllowed(u, section, "read") {
					return true, true
				}
			}
		}
		if len(p) == 3 && method == "PUT" {
			return true, SectionAllowed(u, p[2], "manage")
		}
		// Choices for the default namespace: whoever may change it.
		if len(p) == 4 && p[2] == "general" && p[3] == "namespaces" && method == "GET" {
			return true, SectionAllowed(u, "general", "manage")
		}
		if len(p) == 5 && p[2] == "auth" && p[3] == "role-mappings" && method == "DELETE" {
			return true, SectionAllowed(u, "auth", "manage")
		}
	case "auth":
		if len(p) == 5 && p[2] == "providers" && p[4] == "secret" && (method == "PUT" || method == "DELETE") {
			return true, SectionAllowed(u, "auth", "manage")
		}
	case "telemetry":
		if method == "GET" && (len(p) == 2 || len(p) == 3 && p[2] == "notice") {
			return true, SectionAllowed(u, "telemetry", "read")
		}
		if method == "POST" && len(p) == 3 && p[2] == "install-id" {
			return true, CanRotateInstallID(u)
		}
		if method == "POST" && len(p) == 3 && p[2] == "notice" {
			return true, SectionAllowed(u, "telemetry", "manage")
		}
	case "notifications":
		if len(p) == 5 && p[2] == "sinks" {
			if p[4] == "test" && method == "POST" {
				return true, SectionAllowed(u, "notifications", "test")
			}
			if p[4] == "secret" {
				return true, sectionSecretAllowed(u, "notifications", method)
			}
		}
	case "registries":
		if len(p) == 4 && p[3] == "secret" {
			return true, sectionSecretAllowed(u, "modRegistries", method)
		}
		if path == "/admin/registries/curseforge/share" {
			if method == "GET" {
				return true, CanReadRegistryShare(u)
			}
			if method == "PUT" {
				return true, SectionAllowed(u, "modRegistries", "manage")
			}
		}
	default:
		return false, false
	}
	return true, false
}

func sectionSecretAllowed(u *auth.User, section, method string) bool {
	switch method {
	case http.MethodPut:
		return SectionAllowed(u, section, "replaceCredential")
	case http.MethodDelete:
		return SectionAllowed(u, section, "removeCredential")
	default:
		return false
	}
}
