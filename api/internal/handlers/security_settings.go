package handlers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/strictjson"
)

// The per-cluster "allow root overrides" switch (spec 030, OD-7 C). Its only
// store is one ConfigMap in the cluster's operator control-plane namespace.
// The API reads it and updates it by name; it never creates it (Helm does).
const (
	securitySettingsConfigMap = "gameplane-security-settings"
	securitySettingsKey       = "allowRootOverrides"
	// defaultRemoteControlPlaneNamespace is used for a remote cluster whose
	// registration carries no spec.controlPlaneNamespace (OD-10 A).
	defaultRemoteControlPlaneNamespace = "gameplane"
)

// securitySettingsBody is the GET and PUT response (contracts/cluster-setting.md).
type securitySettingsBody struct {
	Cluster            string             `json:"cluster"`
	AllowRootOverrides bool               `json:"allowRootOverrides"`
	Present            bool               `json:"present"`
	CanEnable          bool               `json:"canEnable"`
	CanDisable         bool               `json:"canDisable"`
	RestartImpact      *rootRestartImpact `json:"restartImpact,omitempty"`
}

type rootRestartImpact struct {
	VisibleServers int  `json:"visibleServers"`
	Partial        bool `json:"partial"`
}

func rootSettingsResponse(u *auth.User, cl string, v, present bool) securitySettingsBody {
	return securitySettingsBody{Cluster: cl, AllowRootOverrides: v, Present: present, CanEnable: present && rbac.CanChangeRootPolicy(u, cl, true), CanDisable: present && rbac.CanChangeRootPolicy(u, cl, false)}
}

// securitySettingsHandler serves GET and PUT /security-settings?cluster=<id>.
type securitySettingsHandler struct {
	reg     *kube.Registry
	auditor *audit.Auditor
}

// MountSecuritySettings wires the per-cluster allow-root-overrides switch:
// Both routes require a policy read. Writes check the selected transition.
func MountSecuritySettings(r chi.Router, reg *kube.Registry, auditor *audit.Auditor) {
	h := securitySettingsHandler{reg: reg, auditor: auditor}
	r.Route("/security-settings", func(r chi.Router) {
		r.Get("/", h.get)
		r.Put("/", h.put)
	})
}

func (h securitySettingsHandler) get(w http.ResponseWriter, req *http.Request) {
	target, ok := securitySettingsTarget(w, req, h.reg)
	if !ok {
		return
	}
	ctx := req.Context()
	cm, err := target.configMap(ctx)
	if err != nil {
		httperr.WriteCode(w, req, http.StatusBadGateway, err)
		return
	}
	allowed := cm != nil && cm.Data[securitySettingsKey] == "true"
	var restart *rootRestartImpact
	if preview := req.URL.Query()["preview"]; allowed && len(preview) == 1 && preview[0] == "disable" {
		if rt := access.RuntimeFrom(ctx); rt != nil {
			impact := rootImpact(ctx, rt, auth.UserFromContext(ctx).ID, target)
			restart = &impact
		}
	}
	live := target.actor(ctx)
	if live == nil {
		accountDenied(w, req)
		return
	}
	resp := rootSettingsResponse(live, target.id.Cluster, allowed, cm != nil)
	resp.RestartImpact = restart
	writeJSON(w, resp)
}

// decodeAllowRootOverrides accepts exactly the requested policy switch.
func decodeAllowRootOverrides(body []byte) (bool, error) {
	var raw map[string]any
	if !strictjson.Decode(body, &raw) {
		return false, errors.New("body must be a JSON object with unique keys")
	}
	v, ok := raw[securitySettingsKey].(bool)
	if !ok || len(raw) != 1 {
		return false, errors.New("allowRootOverrides must be true or false")
	}
	return v, nil
}

// writeSecurityAudit writes one security row with WriteSync. The caller decides
// what a failure means. A nil auditor skips auditing (test routers).
func (h securitySettingsHandler) writeSecurityAudit(ctx context.Context, target, reason string, status int) error {
	if h.auditor == nil {
		return nil
	}
	return h.auditor.WriteSync(ctx, http.MethodPut, "/security-settings", target, reason, status)
}

func onOff(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

// put follows the order in contracts/cluster-setting.md: the ConfigMap must
// exist, an unchanged value writes nothing, a change writes the audit row
// first, then updates the ConfigMap.
func (h securitySettingsHandler) put(w http.ResponseWriter, req *http.Request) {
	policy, ok := securitySettingsTarget(w, req, h.reg)
	if !ok {
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, 1<<20))
	if err != nil {
		httperr.WriteMessage(w, req, messages.New("server.config.read_body", nil))
		return
	}
	if len(body) == 0 {
		httperr.WriteMessage(w, req, messages.New("server.empty_body", nil))
		return
	}
	want, err := decodeAllowRootOverrides(body)
	if err != nil {
		httperr.WriteCode(w, req, http.StatusUnprocessableEntity, err)
		return
	}
	cl, ctx := policy.id.Cluster, req.Context()
	if !rbac.CanChangeRootPolicy(policy.actor(ctx), cl, want) {
		accountDenied(w, req)
		return
	}

	cm, err := policy.configMap(ctx)
	if err != nil {
		httperr.WriteCode(w, req, http.StatusBadGateway, err)
		return
	}
	live := policy.actor(ctx)
	if !rbac.CanChangeRootPolicy(live, cl, want) {
		accountDenied(w, req)
		return
	}
	if cm == nil {
		httperr.WriteMessage(w, req, messages.New("server.cluster.security_settings_missing", nil))
		return
	}
	current := cm.Data[securitySettingsKey] == "true"
	if current == want {
		writeJSON(w, rootSettingsResponse(live, cl, current, true))
		return
	}

	target := "security/" + cl
	reason := fmt.Sprintf("%s:%s->%s", securitySettingsKey, onOff(current), onOff(want))
	if err := h.writeSecurityAudit(req.Context(), target, reason, http.StatusOK); err != nil {
		httperr.WriteCode(w, req, http.StatusInternalServerError, errors.New("audit write failed"))
		return
	}
	audit.MarkRecorded(req.Context())

	live = policy.actor(ctx)
	if !rbac.CanChangeRootPolicy(live, cl, want) {
		h.failedFlip(ctx, target, http.StatusForbidden)
		accountDenied(w, req)
		return
	}
	updated := cm.DeepCopy()
	if updated.Data == nil {
		updated.Data = map[string]string{}
	}
	updated.Data[securitySettingsKey] = onOff(want)
	if _, err := policy.client.Typed.CoreV1().ConfigMaps(policy.namespace).Update(ctx, updated, metav1.UpdateOptions{}); err != nil {
		h.failedFlip(ctx, target, http.StatusBadGateway)
		httperr.WriteCode(w, req, http.StatusBadGateway, fmt.Errorf("update %s/%s: %w", policy.namespace, securitySettingsConfigMap, err))
		return
	}
	writeJSON(w, rootSettingsResponse(live, cl, want, true))
}

// A failed save must be distinguishable from the synchronous intent row,
// including when cancellation or revocation intervened during the audit.
func (h securitySettingsHandler) failedFlip(ctx context.Context, target string, status int) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := h.writeSecurityAudit(cleanup, target, "security_save_failed", status); err != nil {
		slog.Warn("security_save_failed audit row not written", "target", target, "err", err)
	}
}
