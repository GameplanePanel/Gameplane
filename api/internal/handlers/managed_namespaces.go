package handlers

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// MountManagedNamespaces lists the games namespaces the panel manages, for
// the default namespace setting. GET /namespaces lists only the ones where
// the caller can read servers.
func MountManagedNamespaces(r chi.Router) {
	r.Get("/admin/config/general/namespaces", managedNamespaces)
}

func managedNamespaces(w http.ResponseWriter, req *http.Request) {
	u := auth.UserFromContext(req.Context())
	if u == nil || !isPanelSession(req.Context()) || !rbac.SectionAllowed(u, "general", "manage") {
		accountDenied(w, req)
		return
	}
	items := make([]clusterChoice, 0, len(scope.AllowedNamespaces))
	for _, ns := range scope.AllowedNamespaces {
		if ns != "*" && ns != "" {
			items = append(items, clusterChoice{Name: ns})
		}
	}
	writeJSON(w, listedChoices(items, false))
}
