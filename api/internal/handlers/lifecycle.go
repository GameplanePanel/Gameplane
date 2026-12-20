package handlers

import (
	"maps"
	"net/http"
	"reflect"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/ws"
)

// wipeRequestedAnnotation matches the operator's
// controller.WipeRequestedAnnotation (a different, internal package, so the
// string is duplicated here deliberately).
const wipeRequestedAnnotation = "gameplane.local/wipe-data-requested"

// restartRequestedAnnotation matches the operator's
// controller.RestartRequestedAnnotation (a different, internal package, so the
// string is duplicated here deliberately).
const restartRequestedAnnotation = "gameplane.local/restart-requested"

// idleWakeRequestedAnnotation matches the operator's
// controller.IdleWakeRequestedAnnotation (duplicated for the same reason).
const idleWakeRequestedAnnotation = "gameplane.local/idle-wake-requested"

// MountLifecycle wires start/stop/restart/wake/clone verbs on GameServers.
//
// start/stop are expressed as patches to spec.suspend (the operator
// reconciles the rest). Restart and wake are single stamped annotations the
// operator acks: it owns the whole transition, so the request can't be
// lost the way a client-issued suspend/resume patch pair can (rule 10).
//
// auditor is optional: clone writes the security row of a copied spec.security
// when it is set (contracts/audit-events.md).
func MountLifecycle(r chi.Router, reg *kube.Registry, auditor ...*audit.Auditor) {
	mountLifecycle(r, reg, firstAuditor(auditor), nil)
}

// MountLifecycleWithContent verifies copied packs against the catalog at
// the new placement, for both preview and submission.
func MountLifecycleWithContent(r chi.Router, reg *kube.Registry, a *audit.Auditor, catalog registrySet, credentialsNS string) {
	mountLifecycle(r, reg, a, &registryHandler{clients: reg, home: reg.Management(), controlNS: credentialsNS, reg: catalog})
}

func mountLifecycle(r chi.Router, reg *kube.Registry, auditor *audit.Auditor, content *registryHandler) {
	r.Post("/servers/{name}:start", patchSuspend(reg, false))
	r.Post("/servers/{name}:stop", patchSuspend(reg, true))
	r.Post("/servers/{name}:restart", requestPowerTransition(reg, restartRequestedAnnotation))
	r.Post("/servers/{name}:wake", requestPowerTransition(reg, idleWakeRequestedAnnotation))
	r.Post("/servers/{name}:clone", cloneHandler(reg, auditor, content))
	r.Get("/servers/{name}/access/clone", previewClone(reg, content))
	r.Post("/servers/{name}:wipe-data", wipeDataHandler(reg))
}

type wipeDataReq struct {
	Confirm string `json:"confirm"`
}

// wipeDataHandler suspends the server and stamps a wipe-request annotation;
// the operator runs a one-shot Job that empties the data PVC while the pod
// is down, then acks. Destructive, so it requires the server name typed
// back as confirmation.
func wipeDataHandler(reg *kube.Registry) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		k, ok := resolveCluster(w, req, reg)
		if !ok {
			return
		}
		name := chi.URLParam(req, "name")
		ns, ok := resolveNS(w, req)
		if !ok {
			return
		}
		obj, ok := requireOwnerOrAdmin(w, req, reg, k, ns, name)
		if !ok {
			return
		}
		var body wipeDataReq
		req.Body = http.MaxBytesReader(w, req.Body, 1<<16)
		if !decodeAccessRequest(w, req, &body) {
			return
		}
		if body.Confirm != name {
			httperr.WriteMessage(w, req, messages.New("server.lifecycle.confirmation_mismatch", nil))
			return
		}
		token := strconv.FormatInt(time.Now().UTC().UnixNano(), 10)
		// Conditional on the server the ownership check read, so a caller
		// who loses ownership before the patch lands is refused.
		if !patchServerAsOwner(w, req, reg, k, ns, name, obj, func(*unstructured.Unstructured) (map[string]any, error) {
			return map[string]any{
				"metadata": map[string]any{
					"annotations": map[string]any{wipeRequestedAnnotation: token},
				},
				"spec": map[string]any{"suspend": true},
			}, nil
		}, nil) {
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}
}

func patchSuspend(reg *kube.Registry, suspend bool) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		k, ok := resolveCluster(w, req, reg)
		if !ok {
			return
		}
		name := chi.URLParam(req, "name")
		ns, ok := resolveNS(w, req)
		if !ok {
			return
		}
		obj, ok := authorizedServer(w, req, k, ns, name)
		if !ok {
			return
		}
		if err := patchServerSuspend(req.Context(), k, obj, suspend); err != nil {
			httperr.Write(w, req, err)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}
}

// restart and wake are durable, operator-acknowledged annotations. Wake
// only clears the idle policy's sleep state and must not clear spec.suspend.
func requestPowerTransition(reg *kube.Registry, annotation string) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		k, ok := resolveCluster(w, req, reg)
		if !ok {
			return
		}
		ns, ok := resolveNS(w, req)
		if !ok {
			return
		}
		obj, ok := authorizedServer(w, req, k, ns, chi.URLParam(req, "name"))
		if !ok {
			return
		}
		if obj.GetDeletionTimestamp() != nil || !ws.StreamAuthorized(req.Context()) {
			http.Error(w, "power access changed", http.StatusForbidden)
			return
		}
		token := strconv.FormatInt(time.Now().UTC().UnixNano(), 10)
		if !patchAuthorizedServer(w, req, k, obj, map[string]any{"metadata": map[string]any{"annotations": map[string]any{annotation: token}}}) {
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}
}

type cloneReq struct {
	NewName          string `json:"newName"`
	SourceGeneration *int64 `json:"sourceGeneration,omitempty"`
}

func cloneHandler(reg *kube.Registry, auditor *audit.Auditor, content *registryHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		name := chi.URLParam(req, "name")
		ns, ok := resolveNS(w, req)
		if !ok {
			return
		}
		var body cloneReq
		req.Body = http.MaxBytesReader(w, req.Body, 1<<16)
		if !decodeAccessRequest(w, req, &body) {
			return
		}
		if body.NewName == "" {
			httperr.WriteMessage(w, req, messages.New("server.lifecycle.new_name_required", nil))
			return
		}
		if !validServerName(body.NewName) {
			httperr.WriteMessage(w, req, messages.New("server.lifecycle.name_invalid", nil))
			return
		}
		k, ok := resolveAccessCluster(w, req, reg)
		if !ok {
			return
		}
		b, bound := boundWorkload(req, reg, k, ns, name)
		if !bound || b.Revalidate == nil {
			accountDenied(w, req)
			return
		}
		src, ok := authorizedServer(w, req, k, ns, name)
		if !ok {
			return
		}
		// Use the same immutable source snapshot that supplied the field decisions.
		if src.GetUID() != b.Server.Object.GetUID() || src.GetGeneration() != b.Server.Object.GetGeneration() || src.GetDeletionTimestamp() != nil ||
			!maps.Equal(src.GetAnnotations(), b.Server.Object.GetAnnotations()) || !maps.Equal(src.GetLabels(), b.Server.Object.GetLabels()) ||
			!reflect.DeepEqual(src.Object["spec"], b.Server.Object.Object["spec"]) {
			http.Error(w, "source changed", http.StatusConflict)
			return
		}
		src = b.Server.Object
		if body.SourceGeneration != nil && *body.SourceGeneration != src.GetGeneration() {
			http.Error(w, "source changed", http.StatusConflict)
			return
		}
		configRules := newConfigRuleCache(k)
		clone, refusal := prepareClone(req, reg, k, src, body.NewName, configRules, content)
		if refusal != nil {
			refusal.write(w, req, auditor, body.NewName)
			return
		}
		if !cloneStillAuthorized(req, k, src, clone, content) || !stampInitialContent(clone, nil) {
			http.Error(w, "source or placement changed", http.StatusForbidden)
			return
		}
		// A clone reads as a create: its security row has an empty before.
		changeReason := securityChangeReason(req.Context(), k, clone, nil)
		if !writeSecurityChange(w, req, auditor, k, clone, nil, changeReason, http.StatusOK) {
			return
		}

		created, err := k.Dynamic.Resource(kube.GVRs["servers"]).
			Namespace(ns).
			Create(req.Context(), clone, metav1.CreateOptions{})
		if err != nil {
			if changeReason != "" {
				writeSecuritySaveFailed(req, auditor, body.NewName, err)
			}
			httperr.Write(w, req, err)
			return
		}
		// The clone stores the source's config verbatim; only the response is redacted.
		created = created.DeepCopy()
		configRules.redact(req.Context(), created)
		writeOrErr(w, req, created, nil)
	}
}
