// Package handlers implements the REST surface of the API. The design
// deliberately sticks close to the Kubernetes API shape — the dashboard
// talks to the API, the API to the dynamic client, and the dynamic
// client to Gameplane CRDs. No intermediate DTOs.
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	kubejson "sigs.k8s.io/json"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// heartbeatStaleTTL is how long the agent's reported status.agent values
// (playersOnline, gameVersion) are trusted. It matches the operator's
// heartbeatFreshness window. Once a heartbeat is older than this, the
// counts are no longer current — a crashed agent would otherwise show
// its last player count forever — so the API blanks playersOnline and
// flags status.agent.stale on read.
const heartbeatStaleTTL = 60 * time.Second

// MountResources wires /servers, /templates, /backups, /schedules.
// store may be nil (tests); when set, deleting a GameServer revokes its share
// links so they cannot attach to a later server with the same name.
//
// Templates are cluster-scoped; the others are namespaced. The kube
// package's GVR map determines which is which via resource path. Every
// handler resolves its target cluster per request from reg via the
// `?cluster=` selector (resolveCluster) — a request with no selector
// resolves to scope.DefaultCluster, preserving single-cluster behavior.
//
// auditor is optional: when set, saves that change spec.security write their
// security rows (contracts/audit-events.md). A nil or absent auditor writes none.
func MountResources(r chi.Router, reg *kube.Registry, store *db.Store, auditor ...*audit.Auditor) {
	mountResources(r, reg, store, firstAuditor(auditor), nil)
}

// MountResourcesWithContent supplies the verified registry to generic GameServer
// updates so persisted pack changes use the same checks as the modpack handler.
func MountResourcesWithContent(r chi.Router, reg *kube.Registry, store *db.Store, a *audit.Auditor, catalog registrySet, credentialsNS string) {
	mountResources(r, reg, store, a, &registryHandler{clients: reg, home: reg.Management(), controlNS: credentialsNS, reg: catalog})
}

func mountResources(r chi.Router, reg *kube.Registry, store *db.Store, a *audit.Auditor, content *registryHandler) {
	for path, gvr := range kube.GVRs {
		mountOne(r, reg, store, a, path, gvr, content)
	}
}

func mountOne(r chi.Router, reg *kube.Registry, store *db.Store, auditor *audit.Auditor, path string, gvr schema.GroupVersionResource, content *registryHandler) {
	r.Route("/"+path, func(r chi.Router) {
		r.Get("/", listHandler(reg, gvr))
		r.Post("/", createHandler(reg, gvr, auditor, content))
		r.Get("/{name}", getHandler(reg, gvr))
		if path == "servers" {
			r.Get("/{name}/template", effectiveTemplateHandler(reg))
		}
		r.Put("/{name}", updateHandler(reg, gvr, auditor, content))
		r.Delete("/{name}", deleteHandler(reg, store, gvr))
	})
}

// Effective templates can differ from the catalog while a server's rollout
// is pending. Resolve the snapshot through its authorized server identity.
//
// The live server binding limits ordinary readers to display metadata for
// approved controls. A cluster catalog reader can retrieve the full template.
func effectiveTemplateHandler(reg *kube.Registry) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		u := auth.UserFromContext(req.Context())
		if u == nil {
			httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
			return
		}
		k, ok := resolveCluster(w, req, reg)
		if !ok {
			return
		}
		ns, ok := resolveNS(w, req)
		if !ok {
			return
		}
		server, ok := authorizedServer(w, req, k, ns, chi.URLParam(req, "name"))
		if !ok {
			return
		}
		b, scoped := access.ServerFrom(req.Context())
		if scoped && (!u.Can("templates:read", false, b.Server.Target.Cluster, "") && !b.Snapshot.PrimaryAdmin) {
			live, valid := refreshedServerBinding(req.Context(), k, b)
			if !valid || !b.Snapshot.SameAuthority(live.Snapshot) {
				httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
				return
			}
			writeJSON(w, live.Server.DisplayTemplate(req.Context(), live.Snapshot))
			return
		}
		if cl := scope.RequestedCluster(req); !scoped && !u.Can("templates:read", false, cl, "") {
			if access := serverFleetAccess(u, cl, ns, server); !access.IsOwner && !access.IsCollaborator {
				httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
				return
			}
		}
		tmpl, err := k.EffectiveGameTemplate(req.Context(), server)
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		tmpl = catalogTemplate(tmpl)
		if scoped {
			ctx, cl := req.Context(), b.Server.Target.Cluster
			current, err := currentWorkloadActor(ctx, access.RuntimeFrom(ctx), k, cl, "*")
			if err != nil || b.Revalidate == nil || !b.Revalidate(ctx, u.ID) ||
				!current.IsPrimaryAdmin() && !current.Can("templates:read", false, cl, "") {
				httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
				return
			}
			tmpl = b.WithControlHints(ctx, tmpl)
		}
		writeJSON(w, tmpl.Object)
	}
}

// resolveNS validates the namespace query parameter and writes a 403
// response when the caller is not permitted to use it. ok=false means
// the caller should stop processing and return.
func resolveNS(w http.ResponseWriter, req *http.Request) (string, bool) {
	ns, err := scope.Resolve(req)
	if err != nil {
		httperr.Write(w, req, err)
		return "", false
	}
	return ns, true
}

// resolveCluster validates the ?cluster= query param and returns the target
// cluster's client. ok=false means a response was already written; stop.
func resolveCluster(w http.ResponseWriter, req *http.Request, reg *kube.Registry) (*kube.Client, bool) {
	id, err := scope.ResolveCluster(req, reg)
	if err != nil {
		httperr.Write(w, req, err)
		return nil, false
	}
	c, ok := reg.Get(id)
	if !ok {
		httperr.Write(w, req, scope.ErrForbiddenCluster)
		return nil, false
	}
	return c, true
}

// rejectRemoteCluster answers 501 Not Implemented for a request carrying a
// non-local `?cluster=` selector, for handlers that hold a bare *kube.Client
// (the LOCAL/home cluster only) instead of a cluster-dispatch *kube.Registry —
// MountModIDs, MountModUpdates and MountRegistry. These routes serve only the
// home cluster until a cross-cluster agent exists to serve them on a remote
// cluster, so 501 (with a readable reason) is the honest answer.
//
// The guard must also stay in place for correctness: rbac.Middleware
// (api/internal/rbac/rbac.go) authorizes namespaced permissions against
// whatever `?cluster=` the caller supplies, so without it a user bound only
// to a registered REMOTE cluster could pass `?cluster=<remote>` to satisfy
// that check while still reaching the LOCAL cluster's same-named GameServer
// here. See ws.rejectRemoteCluster for the WS-side twin of this guard.
// Returns true if the request was rejected (caller must stop processing).
func rejectRemoteCluster(w http.ResponseWriter, req *http.Request) bool {
	if isRemoteCluster(req) {
		httperr.WriteRemoteClusterNotImplemented(w)
		return true
	}
	return false
}

// isRemoteCluster reports whether req carries a `?cluster=` selector naming
// a cluster other than the home cluster (scope.DefaultCluster). An absent or
// blank selector means the home cluster.
func isRemoteCluster(req *http.Request) bool {
	c := strings.TrimSpace(req.URL.Query().Get("cluster"))
	return c != "" && c != scope.DefaultCluster
}

func listHandler(reg *kube.Registry, gvr schema.GroupVersionResource) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		k, ok := resolveCluster(w, req, reg)
		if !ok {
			return
		}
		var (
			list *unstructured.UnstructuredList
			err  error
			read *collectionRead
		)
		if cluster(gvr) {
			list, err = k.Dynamic.Resource(gvr).List(req.Context(), metav1.ListOptions{})
			if err == nil && list != nil {
				if !currentTemplateReader(w, req, k) {
					return
				}
				for i := range list.Items {
					list.Items[i] = *catalogTemplate(&list.Items[i])
				}
			}
		} else {
			ns, ok := resolveNS(w, req)
			if !ok {
				return
			}
			read = beginCollection(req.Context(), access.RuntimeFrom(req.Context()), k, scope.RequestedCluster(req), ns)
			list, err = k.Dynamic.Resource(gvr).Namespace(ns).List(req.Context(), metav1.ListOptions{})
		}
		if err == nil && list != nil && gvr.Resource == "gameservers" {
			if rt := access.RuntimeFrom(req.Context()); rt != nil {
				ns, ok := resolveNS(w, req)
				if !ok {
					return
				}
				projectServerRows(req.Context(), rt, scope.RequestedCluster(req), ns, list, read)
				read.finish(req.Context(), list)
			} else {
				for i := range list.Items {
					gateStaleAgent(&list.Items[i])
				}
				newConfigRuleCache(k).redactList(req.Context(), list)
			}
		}
		if kind := access.RecoveryKind(gvr.Resource); kind != "" && err == nil && list != nil && access.RuntimeFrom(req.Context()) != nil {
			rt, u := access.RuntimeFrom(req.Context()), auth.UserFromContext(req.Context())
			ns, ok := resolveNS(w, req)
			if !ok {
				return
			}
			if u == nil {
				http.NotFound(w, req)
				return
			}
			items := []unstructured.Unstructured{}
			for i := range list.Items {
				if obj, ok := projectListedRecovery(req.Context(), rt, k, u.ID, scope.RequestedCluster(req), ns, kind, &list.Items[i], "/"+kind, read); ok {
					items = append(items, *obj)
				}
			}
			list.Items = items
			read.finish(req.Context(), list)
		}
		writeOrErr(w, req, list, err)
	}
}

func getHandler(reg *kube.Registry, gvr schema.GroupVersionResource) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		k, ok := resolveCluster(w, req, reg)
		if !ok {
			return
		}
		name := chi.URLParam(req, "name")
		var (
			obj *unstructured.Unstructured
			err error
		)
		if cluster(gvr) {
			obj, err = k.Dynamic.Resource(gvr).Get(req.Context(), name, metav1.GetOptions{})
			if err == nil && obj != nil {
				if !currentTemplateReader(w, req, k) {
					return
				}
				obj = catalogTemplate(obj)
			}
		} else {
			ns, ok := resolveNS(w, req)
			if !ok {
				return
			}
			if gvr.Resource == "gameservers" {
				if prior, bound := access.ServerFrom(req.Context()); bound {
					live, ok := currentServerDetail(req.Context(), prior, scope.RequestedCluster(req), ns, name)
					if !ok {
						httperr.Write(w, req, apierrors.NewNotFound(gvr.GroupResource(), name))
						return
					}
					writeJSON(w, projectCurrentServer(req.Context(), live))
					return
				}
				if access.RuntimeFrom(req.Context()) != nil {
					httperr.Write(w, req, apierrors.NewNotFound(gvr.GroupResource(), name))
					return
				}
				obj, ok = authorizedServer(w, req, k, ns, name)
				if !ok {
					return
				}
				gateStaleAgent(obj)
				newConfigRuleCache(k).redact(req.Context(), obj)
			} else {
				obj, err = k.Dynamic.Resource(gvr).Namespace(ns).Get(req.Context(), name, metav1.GetOptions{})
			}
		}
		if kind := access.RecoveryKind(gvr.Resource); kind != "" && err == nil && obj != nil {
			var visible bool
			obj, visible = childProjection(req, k, kind, obj)
			if !visible {
				httperr.Write(w, req, apierrors.NewNotFound(gvr.GroupResource(), name))
				return
			}
		}
		writeOrErr(w, req, obj, err)
	}
}

func createHandler(reg *kube.Registry, gvr schema.GroupVersionResource, auditor *audit.Auditor, content *registryHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		k, ok := resolveCluster(w, req, reg)
		if !ok {
			return
		}
		var placement *createScope
		var ns string
		if !cluster(gvr) {
			ns, ok = resolveNS(w, req)
			if !ok {
				return
			}
			placement, ok = pinCreateScope(req, reg, k, ns)
			if !ok {
				http.Error(w, "placement unavailable", http.StatusForbidden)
				return
			}
		}
		obj, err := decode(req.Body)
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		if placement != nil && !placement.matches(req.Context()) {
			http.Error(w, "placement unavailable", http.StatusForbidden)
			return
		}
		if rejectRetiredAnnotations(w, obj) {
			return
		}
		if cluster(gvr) && !admitTemplateChange(w, req, k, obj, nil) {
			return
		}
		// A client-set ownerReference can make the Kubernetes garbage collector
		// delete the object, and client finalizers can block deletion. Neither
		// is ever taken from the client.
		protectOwnership(obj, nil)
		protectBackupRestoreAnnotations(gvr.Resource, obj, nil)
		// Record the creating user as the server's owner (informational).
		if gvr.Resource == "gameservers" {
			if !validServerName(obj.GetName()) {
				httperr.WriteMessage(w, req, messages.New("server.lifecycle.name_invalid", nil))
				return
			}
			if clientContentControls(obj) {
				http.Error(w, "modpack controls cannot be set on a new server", http.StatusForbidden)
				return
			}
			protectServerAnnotations(obj, nil)
			if err := permitProvision(req, k, ns, obj); err != nil {
				workloadError(w, req, err)
				return
			}
			stampOwner(obj, req)
			stripRedactedConfig(obj)
			if !restoreRedactedEnv(obj, nil) || !prepareContentEnvironment(req.Context(), k, obj, nil, false) {
				httperr.WriteMessage(w, req, messages.New("server.content.legacy_override", nil))
				return
			}
		}
		// spec.origin is the operator's proof that a BackupSchedule generated
		// the Backup; retention prunes by it. Panel users only create manual
		// Backups, so a forged origin is dropped rather than trusted.
		if gvr.Resource == "backups" {
			unstructured.RemoveNestedField(obj.Object, "spec", "origin")
		}
		var created *unstructured.Unstructured
		if cluster(gvr) {
			created, err = k.Dynamic.Resource(gvr).Create(req.Context(), obj, metav1.CreateOptions{})
			if err == nil && created != nil {
				created = catalogTemplate(created)
			}
		} else {
			obj.SetNamespace(ns)
			if !admitRecovery(req, k, access.RecoveryKind(gvr.Resource), obj, nil, content) {
				http.Error(w, "recovery operation unavailable", http.StatusForbidden)
				return
			}
			var changeReason string
			if gvr.Resource == "gameservers" {
				cl := scope.RequestedCluster(req)
				if err := validateAndProtectGameServer(req.Context(), k, cl, ns, obj.GetName(), obj, nil); err != nil {
					writeSecurityRefusal(req, auditor, obj.GetName(), err)
					writeServerValidationError(w, req, err)
					return
				}
				if err := validateSecurityRootRule(req.Context(), reg, cl, obj, nil); err != nil {
					writeSecurityRefusal(req, auditor, obj.GetName(), err)
					writeServerValidationError(w, req, err)
					return
				}
				if err := newConfigRuleCache(k).protectUnpinnedConfig(req.Context(), obj, nil); err != nil {
					writeServerValidationError(w, req, err)
					return
				}
				if !content.admitInitialContent(req, k, obj, nil, false) || !stampInitialContent(obj, nil) {
					http.Error(w, "content unavailable at the requested placement", http.StatusForbidden)
					return
				}
				if !serverDestinationsCurrent(req, k, obj, nil) {
					http.Error(w, "backup destination unavailable", http.StatusForbidden)
					return
				}
				changeReason = securityChangeReason(req.Context(), k, obj, nil)
			}
			if !writeSecurityChange(w, req, auditor, k, obj, nil, changeReason, http.StatusCreated) {
				return
			}
			if !placement.matches(req.Context()) {
				if changeReason != "" {
					writeSecuritySaveFailed(req, auditor, obj.GetName(), messages.New("server.security.forbidden", nil))
				}
				http.Error(w, "placement unavailable", http.StatusForbidden)
				return
			}
			created, err = k.Dynamic.Resource(gvr).Namespace(ns).Create(req.Context(), obj, metav1.CreateOptions{})
			if err != nil && changeReason != "" {
				writeSecuritySaveFailed(req, auditor, obj.GetName(), err)
			}
		}
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		if gvr.Resource == "gameservers" {
			created = created.DeepCopy()
			newConfigRuleCache(k).redact(req.Context(), created)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		if kind := access.RecoveryKind(gvr.Resource); kind != "" && access.RuntimeFrom(req.Context()) != nil {
			projected, visible := childProjection(req, k, kind, created)
			if visible {
				_ = json.NewEncoder(w).Encode(projected)
			}
			return
		}
		_ = json.NewEncoder(w).Encode(created)
	}
}

func updateHandler(reg *kube.Registry, gvr schema.GroupVersionResource, auditor *audit.Auditor, content *registryHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		k, ok := resolveCluster(w, req, reg)
		if !ok {
			return
		}
		obj, err := decode(req.Body)
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		name := chi.URLParam(req, "name")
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
		var cfgRules *configRuleCache
		var changeReason string
		if gvr.Resource == "gameservers" {
			ns, ok := resolveNS(w, req)
			if !ok {
				return
			}
			var getErr error
			live, getErr = k.Dynamic.Resource(gvr).Namespace(ns).
				Get(req.Context(), name, metav1.GetOptions{})
			if getErr != nil && !apierrors.IsNotFound(getErr) {
				httperr.Write(w, req, getErr)
				return
			}
			bound, active := access.ServerFrom(req.Context())
			if active {
				if live == nil || live.GetDeletionTimestamp() != nil || string(live.GetUID()) != bound.Server.Target.UID ||
					obj.GetUID() != "" && obj.GetUID() != live.GetUID() ||
					!recoveryIdentityMatches(req, "X-Gameplane-Server-UID", bound.Server.Target.UID) ||
					live.GetResourceVersion() == "" || obj.GetResourceVersion() == "" {
					http.Error(w, "server update is unavailable", http.StatusForbidden)
					return
				}
				// Controller status updates can race both the caller's read and
				// admission. Never apply the old body to a different revision.
				if live.GetResourceVersion() != obj.GetResourceVersion() || live.GetResourceVersion() != bound.Server.Object.GetResourceVersion() {
					httperr.WriteMessage(w, req, messages.New(httperr.IDConflictRetry, nil))
					return
				}
				obj.SetUID(live.GetUID())
			}
			protectServerAnnotations(obj, live)
			protectOwnership(obj, live)
			// The dashboard sends spec back wholesale, so password config values
			// arrive as the redaction marker: keep the stored value for those.
			cfgRules = newConfigRuleCache(k)
			writeRules := restoreRedactedConfig(req.Context(), cfgRules, obj, live)
			if !restoreRedactedEnv(obj, live) {
				httperr.WriteMessage(w, req, messages.New("server.content.legacy_override", nil))
				return
			}
			if active && !checkServerFieldDiff(req, bound, obj, live, content) {
				http.Error(w, "server update is unavailable", http.StatusForbidden)
				return
			}
			cl := scope.RequestedCluster(req)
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
			if active {
				if !serverDestinationsCurrent(req, k, obj, live) {
					http.Error(w, "server update is unavailable", http.StatusForbidden)
					return
				}
				if !checkSettingsWrite(w, req, k, bound, obj, live) {
					return
				}
			}
		}
		if gvr.Resource != "gameservers" {
			// Other kinds: keep the stored ownerReferences and finalizers too.
			var liveOther *unstructured.Unstructured
			var getErr error
			if cluster(gvr) {
				liveOther, getErr = k.Dynamic.Resource(gvr).Get(req.Context(), name, metav1.GetOptions{})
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
			if !admitRecovery(req, k, access.RecoveryKind(gvr.Resource), obj, liveOther, content) {
				http.Error(w, "recovery operation unavailable", http.StatusForbidden)
				return
			}
		}
		var updated *unstructured.Unstructured
		if cluster(gvr) {
			updated, err = k.Dynamic.Resource(gvr).Update(req.Context(), obj, metav1.UpdateOptions{})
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
			updated, err = k.Dynamic.Resource(gvr).Namespace(ns).Update(req.Context(), obj, metav1.UpdateOptions{})
			if err != nil && changeReason != "" {
				writeSecuritySaveFailed(req, auditor, name, err)
			}
			if err == nil && gvr.Resource == "gameservers" {
				pruneTunnelProviderOnSpecChange(req.Context(), k, ns, name, live, updated)
				updated = updated.DeepCopy()
				cfgRules.redact(req.Context(), updated)
				if b, ok := access.ServerFrom(req.Context()); ok {
					updated = projectServer(req.Context(), b, updated)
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

// pruneTunnelProviderOnSpecChange is called by updateHandler once a GameServer
// PUT has succeeded. The dashboard (web/src/routes/tabs/settings/Networking.tsx)
// saves a tunnel credential and a spec.networking.tunnel.provider switch as
// separate requests: tunnelCredsHandler.put keeps the still-active provider's
// key alive for an in-flight pod while the new credential is written, but
// nothing then prunes that superseded key once the spec switch itself lands
// here. This closes that gap: when live and updated disagree on the tunnel
// provider, every other provider's key is removed from the GameServer's
// <name>-tunnel-auth Secret via pruneStaleTunnelProviderKeys (tunnelcreds.go),
// which shares tunnelCredentialPatch with the credential PUT path.
//
// A prune failure never fails the spec update, which has already committed:
// it is logged, and the next credential PUT cleans up any leftover key too.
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

func deleteHandler(reg *kube.Registry, store *db.Store, gvr schema.GroupVersionResource) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		k, ok := resolveCluster(w, req, reg)
		if !ok {
			return
		}
		name := chi.URLParam(req, "name")
		var err error
		var ns string
		var deleted *unstructured.Unstructured
		if cluster(gvr) {
			live, getErr := k.Dynamic.Resource(gvr).Get(req.Context(), name, metav1.GetOptions{})
			if getErr != nil {
				httperr.Write(w, req, getErr)
				return
			}
			if !admitTemplateChange(w, req, k, nil, live) {
				return
			}
			err = k.Dynamic.Resource(gvr).Delete(req.Context(), name, metav1.DeleteOptions{Preconditions: objectDeletePreconditions(live)})
		} else {
			var ok bool
			ns, ok = resolveNS(w, req)
			if !ok {
				return
			}
			options := metav1.DeleteOptions{}
			if gvr == kube.GVRs["schedules"] || gvr == kube.GVRs["backups"] {
				selected, version, ok := recoverySelection(req, gvr == kube.GVRs["backups"])
				if !ok {
					httperr.Write(w, req, apierrors.NewBadRequest("expectedUID and expectedResourceVersion must each be provided once and match any supplied identity"))
					return
				}
				if version != "" {
					uid := types.UID(selected)
					options.Preconditions = &metav1.Preconditions{UID: &uid, ResourceVersion: &version}
				}
			}
			if gvr == kube.GVRs["servers"] {
				obj, ok := authorizedServer(w, req, k, ns, name)
				if !ok {
					return
				}
				// Repeat the owner-only check against the same snapshot used by
				// the delete preconditions. Middleware authenticates production
				// requests; direct handler fixtures may omit the caller.
				if u := auth.UserFromContext(req.Context()); u != nil &&
					!u.Can("*", true, scope.RequestedCluster(req), ns) && !isServerOwner(obj, u.ID) {
					httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
					return
				}
				deleted = obj
				options.Preconditions = objectDeletePreconditions(obj)
			}
			if kind := access.RecoveryKind(gvr.Resource); kind != "" && access.RuntimeFrom(req.Context()) != nil {
				child, ok := childDelete(req, k, kind, ns, name)
				if !ok {
					http.NotFound(w, req)
					return
				}
				if p := options.Preconditions; p != nil && (p.UID != nil && *p.UID != child.GetUID() || p.ResourceVersion != nil && *p.ResourceVersion != child.GetResourceVersion()) {
					http.Error(w, "resource changed", http.StatusConflict)
					return
				}
				options.Preconditions = objectDeletePreconditions(child)
			}
			err = k.Dynamic.Resource(gvr).Namespace(ns).Delete(req.Context(), name, options)
		}
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		if store != nil && deleted != nil {
			// Keep the cluster and UID used by the deletion, even if the
			// registration disappears or the name is reused before cleanup.
			clusterID := scope.RequestedCluster(req)
			if rerr := store.RevokeServerShares(req.Context(), clusterID, ns, name, string(deleted.GetUID()), deleted.GetCreationTimestamp().Time); rerr != nil {
				slog.Warn("revoke share links after server delete", "server", name, "namespace", ns, "err", rerr)
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

var errTemplateAdmin = errors.New("creating a template or changing its workload configuration requires templates:admin on this cluster")

func cluster(gvr schema.GroupVersionResource) bool {
	return gvr.Resource == "gametemplates"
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

// maxBodyBytes caps request body size in JSON decoders. CRD objects
// we accept are far smaller than this; exceeding it indicates abuse.
const maxBodyBytes = 1 << 20 // 1 MiB

func decode(r io.ReadCloser) (*unstructured.Unstructured, error) {
	defer func() { _ = r.Close() }()
	data, err := io.ReadAll(io.LimitReader(r, maxBodyBytes+1))
	if err != nil {
		var oversized *http.MaxBytesError
		if errors.As(err, &oversized) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, apierrors.NewBadRequest("invalid resource body")
		}
		return nil, fmt.Errorf("read resource: %w", err)
	}
	if len(data) > maxBodyBytes {
		return nil, apierrors.NewBadRequest("resource exceeds request size limit")
	}
	if !utf8.Valid(data) {
		return nil, apierrors.NewBadRequest("resource must be UTF-8 JSON")
	}
	// Match the dynamic client's integer representation. Decoding Kubernetes
	// generations and retention values as floats can lose identity or turn an
	// unchanged field into an apparent change to the pruning policy.
	var raw map[string]any
	problems, err := kubejson.UnmarshalStrict(data, &raw, kubejson.DisallowDuplicateFields)
	if err != nil {
		return nil, apierrors.NewBadRequest("invalid resource JSON")
	}
	if len(problems) != 0 {
		return nil, apierrors.NewBadRequest("a resource field was supplied more than once")
	}
	if raw == nil {
		return nil, apierrors.NewBadRequest("a resource object is required")
	}
	// GetAnnotations and GetLabels silently return nil for a malformed
	// entry. Reject it before normalizing protected keys or comparing
	// visible changes so a bad value cannot erase a whole field group.
	for _, field := range []string{"annotations", "labels"} {
		if _, _, err := unstructured.NestedStringMap(raw, "metadata", field); err != nil {
			return nil, apierrors.NewBadRequest("invalid resource metadata")
		}
	}
	return &unstructured.Unstructured{Object: raw}, nil
}

func writeOrErr(w http.ResponseWriter, req *http.Request, v any, err error) {
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	writeJSON(w, v)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// writeJSONCreated sets the JSON Content-Type header before writing a 201
// Created status code. net/http snapshots response headers at WriteHeader
// time, so Content-Type must be set first — calling WriteHeader directly
// and then writeJSON leaves the body sniffed as text/plain.
func writeJSONCreated(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(v)
}

// errTemplateRefImmutable is returned by validateAndProtectGameServer when
// an update attempts to change spec.templateRef on an existing GameServer.
// It mirrors the CRD's CEL rule (self == oldSelf on
// GameServerSpec.TemplateRef, see operator/api/v1alpha1/gameserver_types.go)
// so the handler can reject the change with a clear 409 before it ever
// reaches the API server, instead of surfacing the apiserver's 422 CEL
// validation error to the caller (F-047).
var errTemplateRefImmutable = errors.New(
	"spec.templateRef is immutable; delete and recreate the GameServer to switch templates",
)

// validateAndProtectGameServer enforces RBAC and security boundaries on
// GameServer spec fields during create and update mutations:
//   - spec.templateRef: Immutable once the GameServer exists. Changing it is
//     rejected with errTemplateRefImmutable regardless of role.
//   - spec.capture: Retention requires capture management on the verified
//     backend. Both opt-ins are changed only by dedicated actions.
//   - spec.serviceAccountName: Requires admin privileges. Non-admins cannot set or override
//     the ServiceAccount.
//   - spec.image: Requires admin privileges. Non-admins choose versions from GameTemplate
//     catalog versions instead of supplying arbitrary container images.
//   - spec.env: Non-admins cannot reference arbitrary Secrets (such as backup destination
//     credentials or auth secrets) via valueFrom.secretKeyRef. Even an
//     administrator must prove the live UID owns the referenced input.
func validateAndProtectGameServer(
	ctx context.Context,
	k *kube.Client,
	cl, ns, name string,
	desired *unstructured.Unstructured,
	live *unstructured.Unstructured,
) error {
	return validateGameServer(ctx, k, cl, ns, name, desired, live, live)
}

// A CSI restore has no current target, but copies validated inputs owned by
// its source. Keep that identity separate from all target admission checks.
func validateGameServer(ctx context.Context, k *kube.Client, cl, ns, name string, desired, live, inputOwner *unstructured.Unstructured) error {
	u := auth.UserFromContext(ctx)
	isAdmin := false
	if u != nil {
		isAdmin = u.Can("*", true, cl, ns)
	}

	// 0. Validate spec.templateRef is unchanged (immutable once created).
	if live != nil {
		desiredRef, _, _ := unstructured.NestedString(desired.Object, "spec", "templateRef", "name")
		liveRef, _, _ := unstructured.NestedString(live.Object, "spec", "templateRef", "name")
		if desiredRef != liveRef {
			return errTemplateRefImmutable
		}
	}
	if err := validateSnapshotDataSource(ctx, k, cl, ns, desired, live); err != nil {
		return err
	}
	if !admitInlinePolicy(ctx, k, cl, ns, name, desired, live) {
		return errors.New("backup policy is unavailable at this placement")
	}

	// 1. Validate spec.capture
	if err := protectCaptureSettings(ctx, k, cl, ns, desired, live); err != nil {
		return err
	}

	// 1b. Validate spec.security field by field (see security_overrides.go).
	if err := validateSecurityOverride(ctx, cl, ns, desired, live); err != nil {
		return err
	}

	// 2. Validate spec.serviceAccountName
	sa, hasSA, _ := unstructured.NestedString(desired.Object, "spec", "serviceAccountName")
	if !isAdmin {
		if live == nil {
			if hasSA && sa != "" {
				return errors.New("spec.serviceAccountName override requires admin privileges")
			}
		} else {
			liveSA, liveHasSA, _ := unstructured.NestedString(live.Object, "spec", "serviceAccountName")
			if hasSA && sa != "" {
				if !liveHasSA || sa != liveSA {
					return errors.New("spec.serviceAccountName override requires admin privileges")
				}
			} else if liveHasSA && liveSA != "" {
				_ = unstructured.SetNestedField(desired.Object, liveSA, "spec", "serviceAccountName")
			}
		}
	}

	// 3. Validate spec.image
	img, hasImg, _ := unstructured.NestedString(desired.Object, "spec", "image")
	if !isAdmin {
		if live == nil {
			if hasImg && img != "" {
				return errors.New("spec.image override requires admin privileges")
			}
		} else {
			liveImg, liveHasImg, _ := unstructured.NestedString(live.Object, "spec", "image")
			if hasImg && img != "" {
				if !liveHasImg || img != liveImg {
					return errors.New("spec.image override requires admin privileges")
				}
			} else if liveHasImg && liveImg != "" {
				_ = unstructured.SetNestedField(desired.Object, liveImg, "spec", "image")
			}
		}
	}

	if err := validateServerReferences(ctx, k, ns, desired, inputOwner); err != nil {
		return err
	}

	// Validate tunnel config fields: serverAddr/name are escaped at render time, but pattern validation
	// ensures they parse as valid before reaching the pod (defense in depth).
	if tunnelFrp, ok, _ := unstructured.NestedMap(desired.Object, "spec", "networking", "tunnel", "frp"); ok && tunnelFrp != nil {
		// CRD Pattern already enforces these; defensive double-check.
		if serverAddr, ok := tunnelFrp["serverAddr"].(string); ok && serverAddr == "" {
			return fmt.Errorf("spec.networking.tunnel.frp.serverAddr must not be empty")
		}
		if remotePorts, ok := tunnelFrp["remotePorts"].([]interface{}); ok {
			for i, port := range remotePorts {
				if portMap, ok := port.(map[string]interface{}); ok {
					if portName, ok := portMap["name"].(string); ok && portName == "" {
						return fmt.Errorf("spec.networking.tunnel.frp.remotePorts[%d].name must not be empty", i)
					}
				}
			}
		}
	}

	return nil
}

// gameServerAPIVersion is the apiVersion an owner reference must carry to
// count as a Gameplane GameServer: a same-named kind of another API group
// does not make an object server-owned.
const gameServerAPIVersion = "gameplane.local/v1alpha1"

// protectOwnership never takes metadata.ownerReferences or metadata.finalizers
// from the client: it keeps the live object's values, or clears them when
// there is no live object (create, or a PUT that creates).
func protectOwnership(obj, live *unstructured.Unstructured) {
	if live == nil {
		obj.SetOwnerReferences(nil)
		obj.SetFinalizers(nil)
		return
	}
	obj.SetOwnerReferences(live.GetOwnerReferences())
	obj.SetFinalizers(live.GetFinalizers())
}
