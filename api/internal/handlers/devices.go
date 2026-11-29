package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
)

// mountDeviceRoutes registers the app device routes on the /users router (spec 047). It is called
// from MountUsers, because chi panics when /users is routed twice. /me/* acts on the caller's own
// devices, /{id}/* is the admin view under the existing users:read and users:manage rules. Listing
// your own devices is open to a device caller too; renaming and revoking are session-only, and so
// are both admin routes.
func mountDeviceRoutes(r chi.Router, sessions *auth.SessionStore) {
	h := &deviceHandler{sessions: sessions}
	r.Get("/me/devices", h.listSelf)
	r.Patch("/me/devices/{id}", h.renameSelf)
	r.Delete("/me/devices/{id}", h.revokeSelf)
	r.Get("/{id}/devices", h.listUser)
	r.Delete("/{id}/devices/{deviceId}", h.revokeUser)
}

// MountDeviceSignOut registers DELETE /auth/device on the protected group: a device signs itself out.
// It needs the protected group's Authenticate and DeviceGuard, which is why it is not on the public
// /auth router.
func MountDeviceSignOut(p chi.Router, sessions *auth.SessionStore) {
	h := &deviceHandler{sessions: sessions}
	p.Delete("/auth/device", h.signOut)
}

type deviceHandler struct {
	sessions *auth.SessionStore
}

type renameDeviceReq struct {
	Name string `json:"name"`
}

// refuseMCPOrSFTPCaller writes 403 and reports true when the request was authenticated by an MCP
// token or an SFTP session. A device caller passes.
func refuseMCPOrSFTPCaller(w http.ResponseWriter, req *http.Request) bool {
	_, isMCP := auth.MCPTokenFromContext(req.Context())
	_, isSFTP := auth.SFTPCallerFromContext(req.Context())
	if isMCP || isSFTP {
		httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
		return true
	}
	return false
}

// writeDeviceErr maps the device store errors to their registry messages.
func writeDeviceErr(w http.ResponseWriter, req *http.Request, err error) {
	switch {
	case errors.Is(err, auth.ErrDeviceName):
		httperr.WriteMessage(w, req, messages.New("server.devices.invalid_name", nil))
	case errors.Is(err, auth.ErrDeviceDuplicate):
		httperr.WriteMessage(w, req, messages.New("server.devices.duplicate_name", nil))
	case errors.Is(err, auth.ErrDeviceLimit):
		httperr.WriteMessage(w, req, messages.New("server.devices.limit_reached", nil))
	case errors.Is(err, auth.ErrDeviceNotFound):
		httperr.WriteMessage(w, req, messages.New("server.devices.not_found", nil))
	default:
		httperr.Write(w, req, err)
	}
}

// listSelf serves GET /users/me/devices for a session or a device caller. A device caller sees its
// own row marked current.
func (h *deviceHandler) listSelf(w http.ResponseWriter, req *http.Request) {
	if refuseMCPOrSFTPCaller(w, req) {
		return
	}
	userID, ok := callerID(w, req)
	if !ok {
		return
	}
	var currentID int64
	if caller, isDevice := auth.DeviceFromContext(req.Context()); isDevice {
		currentID = caller.ID
	}
	items, err := h.sessions.ListDevices(req.Context(), userID, currentID)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	writeJSON(w, items)
}

// listUser serves GET /users/{id}/devices for an admin (users:read).
func (h *deviceHandler) listUser(w http.ResponseWriter, req *http.Request) {
	if refuseTokenCaller(w, req) {
		return
	}
	userID, ok := parseIDParam(w, req, "id")
	if !ok {
		return
	}
	items, err := h.sessions.ListDevices(req.Context(), userID, 0)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	writeJSON(w, items)
}

// renameSelf serves PATCH /users/me/devices/{id}. Session callers only.
func (h *deviceHandler) renameSelf(w http.ResponseWriter, req *http.Request) {
	if refuseTokenCaller(w, req) {
		return
	}
	userID, ok := callerID(w, req)
	if !ok {
		return
	}
	id, ok := parseIDParam(w, req, "id")
	if !ok {
		return
	}
	var body renameDeviceReq
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		httperr.WriteMessage(w, req, messages.New("server.common.invalid_json", nil))
		return
	}
	d, previous, err := h.sessions.RenameDevice(req.Context(), userID, id, body.Name)
	if err != nil {
		writeDeviceErr(w, req, err)
		return
	}
	h.sessions.AuditDevice(req.Context(), req, "", fmt.Sprintf("device-rename: %s -> %s", previous, d.Name), http.StatusOK)
	writeJSON(w, d)
}

// revokeSelf serves DELETE /users/me/devices/{id}. Session callers only.
func (h *deviceHandler) revokeSelf(w http.ResponseWriter, req *http.Request) {
	if refuseTokenCaller(w, req) {
		return
	}
	userID, ok := callerID(w, req)
	if !ok {
		return
	}
	id, ok := parseIDParam(w, req, "id")
	if !ok {
		return
	}
	h.revoke(w, req, userID, id, "")
}

// revokeUser serves DELETE /users/{id}/devices/{deviceId} for an admin (users:manage).
func (h *deviceHandler) revokeUser(w http.ResponseWriter, req *http.Request) {
	if refuseTokenCaller(w, req) {
		return
	}
	userID, ok := parseIDParam(w, req, "id")
	if !ok {
		return
	}
	id, ok := parseIDParam(w, req, "deviceId")
	if !ok {
		return
	}
	h.revoke(w, req, userID, id, fmt.Sprintf("user/%d", userID))
}

func (h *deviceHandler) revoke(w http.ResponseWriter, req *http.Request, userID, id int64, target string) {
	name, err := h.sessions.RevokeDevice(req.Context(), userID, id)
	if err != nil {
		writeDeviceErr(w, req, err)
		return
	}
	h.sessions.AuditDevice(req.Context(), req, target, "device-revoke: "+name, http.StatusNoContent)
	w.WriteHeader(http.StatusNoContent)
}

// signOut serves DELETE /auth/device: the calling device revokes itself.
func (h *deviceHandler) signOut(w http.ResponseWriter, req *http.Request) {
	caller, ok := auth.DeviceFromContext(req.Context())
	if !ok {
		httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
		return
	}
	name, err := h.sessions.RevokeDevice(req.Context(), caller.UserID, caller.ID)
	if err != nil {
		writeDeviceErr(w, req, err)
		return
	}
	h.sessions.AuditDevice(req.Context(), req, "", "device-signout: "+name, http.StatusNoContent)
	w.WriteHeader(http.StatusNoContent)
}
