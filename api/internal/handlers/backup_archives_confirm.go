package handlers

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/strictjson"
)

// confirmRestoreRequest is the body of POST /restores/{name}:confirm.
type confirmRestoreRequest struct {
	UID        string `json:"uid,omitempty"`
	Generation int64  `json:"generation"`
	// DropTopFolder is required when the archive has a top folder
	// (status.upload.topFolder): true copies the folder's contents to the top
	// of the data volume, false keeps the folder.
	DropTopFolder *bool `json:"dropTopFolder,omitempty"`
}

// confirm handles POST /restores/{name}:confirm with {"uid": ID, "generation": N} and,
// for an archive with a top folder, {"dropTopFolder": true|false}. It succeeds
// only while the upload Restore waits in AwaitingConfirmation at that
// generation.
func (h *backupArchiveHandler) confirm(w http.ResponseWriter, req *http.Request) {
	k, ok := resolveAccessCluster(w, req, h.reg)
	if !ok {
		return
	}
	name := chi.URLParam(req, "name")
	ns, ok := resolveNS(w, req)
	if !ok {
		return
	}
	auditPath := fmt.Sprintf("/restores/%s:confirm", name)

	var body confirmRestoreRequest
	const limit = 1 << 10
	raw, err := io.ReadAll(io.LimitReader(req.Body, limit+1))
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err != nil || len(raw) > limit || !strictjson.UniqueFields(json.NewDecoder(bytes.NewReader(raw))) ||
		dec.Decode(&body) != nil || !errors.Is(dec.Decode(new(any)), io.EOF) || body.Generation < 1 {
		h.refuseMessage(w, req, auditPath, name, "bad_request", messages.New("server.restore.confirm.bad_request", nil))
		return
	}
	r, err := kube.GetRestore(req.Context(), k.Dynamic, ns, name)
	if err != nil {
		h.refuseCode(w, req, auditPath, name, "error", http.StatusInternalServerError, err)
		return
	}
	// Check the target pinned by this exact revision. A second Restore GET
	// could authorize a replacement while we patch the reviewed object.
	if r == nil || r.Name != name || r.Namespace != ns || body.UID == "" || body.UID != string(r.UID) ||
		!grantArchive(req, k, "servers", r.Spec.ServerRef.Name, r.ServerUID, "restores.applyExisting") {
		h.refuseCode(w, req, auditPath, name, "not_found", http.StatusNotFound, errors.New("not found"))
		return
	}
	if !r.AwaitingConfirmation(body.Generation) {
		h.refuseMessage(w, req, auditPath, name, "not_ready", messages.New("server.restore.confirm.not_ready", nil))
		return
	}
	// The choice belongs to an archive that has a top folder: it is required
	// there and dropped anywhere else, so a stale client cannot set it.
	dropTopFolder := body.DropTopFolder
	if r.Status.Upload == nil || r.Status.Upload.TopFolder == "" {
		dropTopFolder = nil
	} else if dropTopFolder == nil {
		h.refuseMessage(w, req, auditPath, name, "bad_request", messages.New("server.restore.confirm.top_folder_choice_required", nil))
		return
	}

	if !h.auditOrFail(w, req, auditPath, name, "", http.StatusAccepted) {
		return
	}
	err = kube.ConfirmReviewedUpload(req.Context(), k.Dynamic, r, body.Generation, dropTopFolder)
	if err != nil {
		if apierrors.IsConflict(err) {
			h.correct(req, auditPath, name, "not_ready", http.StatusConflict)
			httperr.WriteMessage(w, req, messages.New("server.restore.confirm.not_ready", nil))
			return
		}
		h.correct(req, auditPath, name, "error", http.StatusInternalServerError)
		httperr.Write(w, req, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]string{"restore": name})
}
