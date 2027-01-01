package handlers

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func updateHandler(reg *kube.Registry, gvr schema.GroupVersionResource, auditor *audit.Auditor, content *registryHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		k, ok := resolveResourceCluster(w, req, reg, gvr.Resource)
		if !ok {
			return
		}
		name := chi.URLParam(req, "name")
		var bound access.Binding
		if gvr.Resource == "gameservers" {
			ns, ok := resolveNS(w, req)
			if !ok {
				return
			}
			bound, ok = resourceServer(req, reg, k, ns, name)
			if !ok || !bound.Snapshot.HasFleet("servers:write") {
				accountDenied(w, req)
				return
			}
		}
		obj, err := decode(req.Body)
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		if gvr.Resource == "gameservers" && (obj.GetName() != "" && obj.GetName() != name ||
			obj.GetNamespace() != "" && obj.GetNamespace() != bound.Server.Target.Namespace) {
			accountDenied(w, req)
			return
		}
		obj.SetName(name)
		if rejectRetiredAnnotations(w, obj) {
			return
		}
		// For GameServers, preserve ownership annotations from the live object
		// so clients can't mutate them via PUT, and validate sensitive spec fields.
		// live is also consulted after a successful Update below, to detect a
		// spec.networking.tunnel.provider switch and prune the superseded
		// provider's credential — so it is declared outside this block.
		var live *unstructured.Unstructured
		var changeReason string
		if gvr.Resource == "gameservers" {
			ns := bound.Server.Target.Namespace
			current, ok := currentResourceServer(req, reg, k, bound)
			if !ok {
				accountDenied(w, req)
				return
			}
			live = current.Server.Object
			if obj.GetUID() != "" && obj.GetUID() != live.GetUID() ||
				live.GetResourceVersion() == "" || obj.GetResourceVersion() == "" {
				http.Error(w, "server update is unavailable", http.StatusForbidden)
				return
			}
			// Validate the reviewed version, then bracket any heartbeat that
			// raced the body read with the original and current authority.
			observed := bound.Server.Object
			if !matchesSettingsVersion(req, bound, obj.GetResourceVersion()) ||
				live.GetResourceVersion() != observed.GetResourceVersion() && (hasSettingsPrecondition(req) ||
					credentialTemplate(bound.Server) == nil || credentialTemplate(current.Server) == nil || !onlyAgentHeartbeatChanged(observed, live)) {
				httperr.WriteMessage(w, req, messages.New(httperr.IDConflictRetry, nil))
				return
			}
			if obj.GetResourceVersion() != live.GetResourceVersion() {
				carryServerObservation(obj, live)
			}
			obj.SetUID(live.GetUID())
			obj.SetNamespace(ns)
			protectServerAnnotations(obj, live)
			protectOwnership(obj, live)
			// The dashboard sends spec back wholesale, so password config values
			// arrive as the redaction marker: keep the stored value for those.
			cfgRules := newConfigRuleCache(k)
			writeRules := restoreRedactedConfig(req.Context(), cfgRules, obj, live)
			if !restoreRedactedEnv(obj, live) {
				httperr.WriteMessage(w, req, messages.New("server.content.legacy_override", nil))
				return
			}
			cl := scope.RequestedCluster(req)
			// Security selectors can preserve fields missing from a limited
			// editor's view. Apply those rules before the generic field diff,
			// including the localized refusal and its audit event.
			if err := validateSecurityOverride(req.Context(), cl, ns, obj, live); err != nil {
				writeSecurityRefusal(req, auditor, name, err)
				writeServerValidationError(w, req, err)
				return
			}
			if !checkServerFieldDiff(req, bound, obj, live, content) {
				http.Error(w, "server update is unavailable", http.StatusForbidden)
				return
			}
			if err := validateAndProtectGameServer(req.Context(), k, cl, ns, name, obj, live); err != nil {
				writeSecurityRefusal(req, auditor, name, err)
				writeServerValidationError(w, req, err)
				return
			}
			if err := validateSecurityRootRule(req.Context(), reg, cl, obj, live); err != nil {
				writeSecurityRefusal(req, auditor, name, err)
				writeServerValidationError(w, req, err)
				return
			}
			if err := cfgRules.protectUnpinnedConfig(req.Context(), obj, &writeRules); err != nil {
				writeServerValidationError(w, req, err)
				return
			}
			changeReason = securityChangeReason(req.Context(), k, obj, live)
			if !serverDestinationsCurrent(req, k, obj, live) {
				http.Error(w, "server update is unavailable", http.StatusForbidden)
				return
			}
			if !checkSettingsWrite(w, req, k, bound, obj, live) {
				return
			}
		}
		if gvr.Resource != "gameservers" {
			// Other kinds: keep the stored ownerReferences and finalizers too.
			var liveOther *unstructured.Unstructured
			var getErr error
			if cluster(gvr) {
				liveOther, getErr = k.Dynamic.Resource(gvr).Get(req.Context(), name, metav1.GetOptions{})
				if !currentTemplateReader(w, req, k) {
					return
				}
			} else {
				ns, ok := resolveNS(w, req)
				if !ok {
					return
				}
				liveOther, getErr = k.Dynamic.Resource(gvr).Namespace(ns).Get(req.Context(), name, metav1.GetOptions{})
			}
			if getErr != nil && !apierrors.IsNotFound(getErr) {
				httperr.Write(w, req, getErr)
				return
			}
			protectOwnership(obj, liveOther)
			protectBackupRestoreAnnotations(gvr.Resource, obj, liveOther)
			if cluster(gvr) && !admitTemplateChange(w, req, k, obj, liveOther) {
				return
			}
			if kind := access.RecoveryKind(gvr.Resource); kind != "" && !admitRecovery(req, k, kind, obj, liveOther, content) {
				http.Error(w, "recovery operation unavailable", http.StatusForbidden)
				return
			}
		}
		var updated *unstructured.Unstructured
		if cluster(gvr) {
			updated, err = k.Dynamic.Resource(gvr).Update(req.Context(), obj, metav1.UpdateOptions{})
			if !currentTemplateReader(w, req, k) {
				return
			}
			if err == nil && updated != nil {
				updated = catalogTemplate(updated)
			}
		} else {
			ns, ok := resolveNS(w, req)
			if !ok {
				return
			}
			obj.SetNamespace(ns)
			if !writeSecurityChange(w, req, auditor, k, obj, live, changeReason, http.StatusOK) {
				return
			}
			if gvr.Resource == "gameservers" {
				updated, err = updateServerSettings(req, k, bound, obj, live)
			} else {
				updated, err = k.Dynamic.Resource(gvr).Namespace(ns).Update(req.Context(), obj, metav1.UpdateOptions{})
			}
			if err != nil && changeReason != "" {
				writeSecuritySaveFailed(req, auditor, name, err)
			}
			if err == nil && gvr.Resource == "gameservers" {
				if !sameServerResult(updated, ns, name, bound.Server.Target.UID) {
					accountDenied(w, req)
					return
				}
				current, ok := currentResourceServer(req, reg, k, bound)
				if !ok {
					accountDenied(w, req)
					return
				}
				pruneTunnelProviderOnSpecChange(req.Context(), k, ns, name, live, updated)
				updated = projectCurrentServer(req.Context(), current)
				if current.Snapshot.FullBaselineRead() {
					includeSettingsRevision(w, req, current)
				}
			}
		}
		if kind := access.RecoveryKind(gvr.Resource); kind != "" && err == nil && updated != nil {
			var visible bool
			updated, visible = childProjection(req, k, kind, updated)
			if !visible {
				httperr.Write(w, req, apierrors.NewNotFound(gvr.GroupResource(), name))
				return
			}
		}
		writeOrErr(w, req, updated, err)
	}
}

// Cleanup of old multi-provider Secrets is best effort after the spec
// commits. A subsequent authorized rotation can also prune inactive keys.
func pruneTunnelProviderOnSpecChange(ctx context.Context, k *kube.Client, ns, name string, live, updated *unstructured.Unstructured) {
	if live == nil || updated == nil {
		return
	}
	oldProvider, _, oldErr := getNestedString(live.Object, "spec", "networking", "tunnel", "provider")
	newProvider, _, newErr := getNestedString(updated.Object, "spec", "networking", "tunnel", "provider")
	if oldErr != nil || newErr != nil {
		slog.Warn("tunnel provider switch: could not read provider from spec; skipping stale credential prune",
			"server", name, "namespace", ns, "oldErr", oldErr, "newErr", newErr)
		return
	}
	// Removing or clearing the tunnel is not a provider switch: no tunnel pod
	// mounts the Secret then, and the credential DELETE endpoint is the
	// explicit way to remove a stored credential.
	if oldProvider == newProvider || newProvider == "" || !mayRemoveTunnelCredential(ctx) {
		return
	}
	if err := pruneStaleTunnelProviderKeys(ctx, k, ns, name, updated.GetUID(), newProvider); err != nil {
		slog.Warn("tunnel provider switch: stale credential prune failed; a subsequent credential PUT will retry it",
			"server", name, "namespace", ns, "oldProvider", oldProvider, "newProvider", newProvider, "err", err)
	}
}

// gateStaleAgent blanks the agent-reported values on a GameServer whose
// heartbeat has gone stale (or never arrived), so the dashboard renders
// "unknown" instead of a frozen-forever value from a dead agent. It
// mutates obj's status.agent in place: drops playersOnline and the
// resource-usage readings, and sets stale=true. Fresh heartbeats are
// left untouched.
func gateStaleAgent(obj *unstructured.Unstructured) {
	agent, found, err := unstructured.NestedMap(obj.Object, "status", "agent")
	if !found || err != nil || agent == nil {
		return
	}
	fresh := false
	if lh, ok := agent["lastHeartbeat"].(string); ok && lh != "" {
		if t, perr := time.Parse(time.RFC3339, lh); perr == nil {
			fresh = time.Since(t) < heartbeatStaleTTL
		}
	}
	if fresh {
		return
	}
	agent["stale"] = true
	for _, k := range []string{
		"playersOnline",
		"cpuMillicores", "cpuLimitMillicores",
		"memoryBytes", "memoryLimitBytes",
		"diskUsedBytes", "diskTotalBytes",
	} {
		delete(agent, k)
	}
	_ = unstructured.SetNestedMap(obj.Object, agent, "status", "agent")
}
