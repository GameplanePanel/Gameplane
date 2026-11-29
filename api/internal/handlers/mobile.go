package handlers

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/i18n/catalog"
)

const (
	// mobileAPILevel is the level of the routes the app uses. It rises only on a breaking change
	// to them (spec 047, research R9).
	mobileAPILevel = 1
	// mobileMinAppLevel is the lowest app level this panel serves.
	mobileMinAppLevel = 1
)

// MountMobile registers the app capability routes under /mobile/v1 (spec 047). Every route is
// for device callers only: the device guard allows /mobile/v1/* to devices alone, and the
// handlers refuse any other caller as well.
func MountMobile(r chi.Router, store *db.Store) {
	h := &mobileHandler{store: store}
	r.Get("/mobile/v1/meta", h.meta)
}

type mobileHandler struct {
	store *db.Store
}

// mobileAlertsMeta is the alerts block of the meta response. Until the push relay exists every
// field is false or empty.
type mobileAlertsMeta struct {
	Available    bool   `json:"available"`
	IOSClosedApp bool   `json:"iosClosedApp"`
	RelayURL     string `json:"relayUrl"`
}

type mobileMeta struct {
	APILevel        int              `json:"apiLevel"`
	MinAppLevel     int              `json:"minAppLevel"`
	InstanceName    string           `json:"instanceName"`
	Languages       []string         `json:"languages"`
	DefaultLanguage string           `json:"defaultLanguage"`
	Alerts          mobileAlertsMeta `json:"alerts"`
}

// meta serves GET /mobile/v1/meta: what the app needs to decide whether it can talk to this panel
// and which languages to offer. It is only reachable after sign-in, so it may name the API level.
func (h *mobileHandler) meta(w http.ResponseWriter, req *http.Request) {
	if _, ok := auth.DeviceFromContext(req.Context()); !ok {
		httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
		return
	}
	languages := catalog.Listed()
	if languages == nil {
		languages = []string{}
	}
	writeJSON(w, mobileMeta{
		APILevel:        mobileAPILevel,
		MinAppLevel:     mobileMinAppLevel,
		InstanceName:    installationDisplayName(req.Context(), h.store),
		Languages:       languages,
		DefaultLanguage: instanceDefaultLanguage(req, h.store),
		Alerts:          mobileAlertsMeta{},
	})
}
