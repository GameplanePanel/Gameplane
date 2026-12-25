// Package handlers implements the REST surface of the API. The design
// deliberately sticks close to the Kubernetes API shape — the dashboard
// talks to the API, the API to the dynamic client, and the dynamic
// client to Gameplane CRDs. No intermediate DTOs.
package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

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
	a := firstAuditor(auditor)
	for path, gvr := range kube.GVRs {
		mountOne(r, reg, store, a, path, gvr)
	}
}

func mountOne(r chi.Router, reg *kube.Registry, store *db.Store, auditor *audit.Auditor, path string, gvr schema.GroupVersionResource) {
	r.Route("/"+path, func(r chi.Router) {
		r.Get("/", listHandler(reg, gvr))
		r.Post("/", createHandler(reg, gvr, auditor))
		r.Get("/{name}", getHandler(reg, gvr))
		if path == "servers" {
			r.Get("/{name}/template", effectiveTemplateHandler(reg))
		}
		r.Put("/{name}", updateHandler(reg, gvr, auditor))
		r.Delete("/{name}", deleteHandler(reg, store, gvr))
	})
}

// Effective templates can differ from the catalog while a server's rollout
// is pending. Resolve the snapshot through its authorized server identity.
//
// The caller needs templates:read on the cluster, or must own or collaborate
// on this server: owners and collaborators manage the server's mods, modpacks
// and console, and the dashboard needs its template to show those tabs
// (#1063). The grant covers only the template of a server they hold.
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
		if cl := scope.RequestedCluster(req); !u.Can("templates:read", false, cl, "") {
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
		)
		if cluster(gvr) {
			list, err = k.Dynamic.Resource(gvr).List(req.Context(), metav1.ListOptions{})
		} else {
			ns, ok := resolveNS(w, req)
			if !ok {
				return
			}
			list, err = k.Dynamic.Resource(gvr).Namespace(ns).List(req.Context(), metav1.ListOptions{})
		}
		if err == nil && list != nil && gvr.Resource == "gameservers" {
			cfgRules := newConfigRuleCache(k)
			for i := range list.Items {
				gateStaleAgent(&list.Items[i])
				cfgRules.redact(req.Context(), &list.Items[i])
			}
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
		} else {
			ns, ok := resolveNS(w, req)
			if !ok {
				return
			}
			if gvr.Resource == "gameservers" {
				obj, ok = authorizedServer(w, req, k, ns, name)
				if !ok {
					return
				}
			} else {
				obj, err = k.Dynamic.Resource(gvr).Namespace(ns).Get(req.Context(), name, metav1.GetOptions{})
			}
		}
		if err == nil && obj != nil && gvr.Resource == "gameservers" {
			gateStaleAgent(obj)
			newConfigRuleCache(k).redact(req.Context(), obj)
		}
		writeOrErr(w, req, obj, err)
	}
}

func createHandler(reg *kube.Registry, gvr schema.GroupVersionResource, auditor *audit.Auditor) http.HandlerFunc {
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
			protectServerAnnotations(obj, nil)
			stampOwner(obj, req)
			stripRedactedConfig(obj)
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
		} else {
			ns, ok := resolveNS(w, req)
			if !ok {
				return
			}
			obj.SetNamespace(ns)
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
				changeReason = securityChangeReason(req.Context(), k, obj, nil)
			}
			if !writeSecurityChange(w, req, auditor, obj.GetName(), changeReason, http.StatusCreated) {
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
		_ = json.NewEncoder(w).Encode(created)
	}
}

func updateHandler(reg *kube.Registry, gvr schema.GroupVersionResource, auditor *audit.Auditor) http.HandlerFunc {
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
		if gvr.Resource == "gametemplates" {
			if blocked, err := managedTemplateBlocked(req, k, name); err != nil {
				httperr.Write(w, req, err)
				return
			} else if blocked != "" {
				httperr.WriteCode(w, req, http.StatusConflict, errors.New(blocked))
				return
			}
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
			protectServerAnnotations(obj, live)
			protectOwnership(obj, live)
			// The dashboard sends spec back wholesale, so password config values
			// arrive as the redaction marker: keep the stored value for those.
			cfgRules = newConfigRuleCache(k)
			writeRules := restoreRedactedConfig(req.Context(), cfgRules, obj, live)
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
		}
		var updated *unstructured.Unstructured
		if cluster(gvr) {
			updated, err = k.Dynamic.Resource(gvr).Update(req.Context(), obj, metav1.UpdateOptions{})
		} else {
			ns, ok := resolveNS(w, req)
			if !ok {
				return
			}
			obj.SetNamespace(ns)
			if !writeSecurityChange(w, req, auditor, name, changeReason, http.StatusOK) {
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
	if oldProvider == newProvider || newProvider == "" {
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
		if gvr.Resource == "gametemplates" {
			if blocked, err := managedTemplateBlocked(req, k, name); err != nil {
				httperr.Write(w, req, err)
				return
			} else if blocked != "" {
				httperr.WriteCode(w, req, http.StatusConflict, errors.New(blocked))
				return
			}
		}
		var err error
		var ns string
		if cluster(gvr) {
			err = k.Dynamic.Resource(gvr).Delete(req.Context(), name, metav1.DeleteOptions{})
		} else {
			var ok bool
			ns, ok = resolveNS(w, req)
			if !ok {
				return
			}
			options := metav1.DeleteOptions{}
			if gvr == kube.GVRs["schedules"] {
				query := req.URL.Query()
				if query.Has("expectedUID") || query.Has("expectedResourceVersion") {
					uid := types.UID(query.Get("expectedUID"))
					version := query.Get("expectedResourceVersion")
					if uid == "" || version == "" || len(query["expectedUID"]) != 1 || len(query["expectedResourceVersion"]) != 1 {
						httperr.Write(w, req, apierrors.NewBadRequest("expectedUID and expectedResourceVersion must each be provided once"))
						return
					}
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
				options.Preconditions = objectDeletePreconditions(obj)
			}
			err = k.Dynamic.Resource(gvr).Namespace(ns).Delete(req.Context(), name, options)
		}
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		if store != nil && gvr == kube.GVRs["servers"] {
			// The server is gone; its share links must not outlive it. A
			// failure here is logged, not surfaced: the delete already
			// happened, and the public share handlers also reject any link
			// older than the live server's creationTimestamp.
			clusterID, _ := scope.ResolveCluster(req, reg) // already validated by resolveCluster above
			if rerr := store.RevokeShareLinksForServer(req.Context(), clusterID, ns, name); rerr != nil {
				slog.Warn("revoke share links after server delete", "server", name, "namespace", ns, "err", rerr)
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// managedTemplateBlocked returns a non-empty reason when the named
// GameTemplate is managed by a Module (gameplane.local/managed-by=Module).
// In that case, direct mutations via /templates are refused — the user
// must go through /modules to install/upgrade/uninstall.
func managedTemplateBlocked(req *http.Request, k *kube.Client, name string) (string, error) {
	tmpl, err := k.Dynamic.Resource(kube.GVRs["templates"]).Get(req.Context(), name, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return "", nil // create / new — guard doesn't apply
		}
		return "", err
	}
	if tmpl.GetLabels()["gameplane.local/managed-by"] == "Module" {
		modName := tmpl.GetLabels()["gameplane.local/module-name"]
		if modName == "" {
			modName = name
		}
		return "GameTemplate \"" + name + "\" is managed by Module \"" + modName +
			"\"; mutate via /modules instead", nil
	}
	return "", nil
}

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
	dec := json.NewDecoder(io.LimitReader(r, maxBodyBytes))
	var raw map[string]any
	if err := dec.Decode(&raw); err != nil {
		return nil, err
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
//   - spec.capture: Requires captures:manage permission. Non-admins cannot enable,
//     modify, or configure capture settings.
//   - spec.serviceAccountName: Requires admin privileges. Non-admins cannot set or override
//     the ServiceAccount.
//   - spec.image: Requires admin privileges. Non-admins choose versions from GameTemplate
//     catalog versions instead of supplying arbitrary container images.
//   - spec.networking.dns.publicMappings: Requires admin privileges. A mapping points the
//     server's DNS records at an address the user types, so non-admins keep the mappings
//     an admin set and cannot add, change or remove them.
//   - spec.networking.serviceAnnotations: Requires admin privileges, for the same reason. The
//     annotations reach the server's Service unchanged, and external-dns reads the DNS name
//     and the address to publish from them.
//   - spec.probes: A probe that runs a command requires admin privileges, because the command
//     runs in the game container without console access. The template's own command and the
//     other probe settings do not.
//   - spec.env: Non-admins cannot reference arbitrary Secrets (such as backup destination
//     credentials or auth secrets) via valueFrom.secretKeyRef. Secret references are permitted
//     only to server-owned Secrets (e.g. matching OwnerReference, gameplane.local/server-name
//     label, or canonical server credential names).
func validateAndProtectGameServer(
	ctx context.Context,
	k *kube.Client,
	cl, ns, name string,
	desired *unstructured.Unstructured,
	live *unstructured.Unstructured,
) error {
	u := auth.UserFromContext(ctx)
	isAdmin := false
	canManageCaptures := false
	if u != nil {
		isAdmin = u.Role == "admin" || u.Can("*", false, cl, ns)
		canManageCaptures = isAdmin || u.Can("captures:manage", true, cl, ns)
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
	if err := validateCustomVersion(ctx, k, desired, live); err != nil {
		return err
	}

	// 1. Validate spec.capture
	captureRaw, hasCapture, _ := unstructured.NestedFieldNoCopy(desired.Object, "spec", "capture")
	if !canManageCaptures {
		if live == nil {
			if hasCapture && captureRaw != nil {
				return errors.New("configuring capture requires captures:manage permission")
			}
		} else {
			liveCaptureRaw, liveHasCapture, _ := unstructured.NestedFieldNoCopy(live.Object, "spec", "capture")
			if hasCapture && captureRaw != nil {
				if !liveHasCapture || !reflect.DeepEqual(captureRaw, liveCaptureRaw) {
					return errors.New("modifying capture settings requires captures:manage permission")
				}
			} else if liveHasCapture && liveCaptureRaw != nil {
				_ = unstructured.SetNestedField(desired.Object, liveCaptureRaw, "spec", "capture")
			}
		}
	}

	// 1b. Validate spec.security field by field (see security_overrides.go).
	if err := validateSecurityOverride(ctx, cl, ns, desired, live); err != nil {
		return err
	}

	// 2. Validate spec.serviceAccountName
	// A host-capable diagnostic exception must be a separate, synchronously
	// audited administrator action. Generic edits may preserve an existing
	// opt-in, but cannot grant/revoke it or inherit it on a clone.
	nodeDiagnostic, hasNodeDiagnostic, err := unstructured.NestedBool(desired.Object, "spec", "capture", "nodeDiagnostic")
	if err != nil {
		return errors.New("spec.capture.nodeDiagnostic must be a boolean")
	}
	liveNodeDiagnostic := false
	if live != nil {
		liveNodeDiagnostic, _, _ = unstructured.NestedBool(live.Object, "spec", "capture", "nodeDiagnostic")
		if !hasNodeDiagnostic && liveNodeDiagnostic {
			if err := unstructured.SetNestedField(desired.Object, true, "spec", "capture", "nodeDiagnostic"); err != nil {
				return fmt.Errorf("preserve node diagnostic exception: %w", err)
			}
			nodeDiagnostic = true
		}
	}
	if nodeDiagnostic != liveNodeDiagnostic {
		return errors.New("change the node diagnostic exception through the administrator capture-node-enable/capture-node-disable action")
	}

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

	// 3b. Validate spec.networking.dns.publicMappings,
	// spec.networking.serviceAnnotations and the commands of spec.probes. The wildcard must cover this
	// server's cluster and namespace: one held on another cluster does not
	// count, and one held on this namespace alone does.
	if u == nil || (u.Role != "admin" && !u.Can("*", true, cl, ns)) {
		if err := protectPublicMappings(desired, live); err != nil {
			return err
		}
		if err := protectServiceAnnotations(desired, live); err != nil {
			return err
		}
		if err := protectProbeCommands(ctx, k, desired, live); err != nil {
			return err
		}
	}

	// 4. Validate spec.env for unowned secret/configmap references
	envSlice, hasEnv, _ := unstructured.NestedSlice(desired.Object, "spec", "env")
	if hasEnv {
		for _, item := range envSlice {
			itemMap, ok := item.(map[string]any)
			if !ok {
				continue
			}
			valFromRaw, ok := itemMap["valueFrom"]
			if !ok || valFromRaw == nil {
				continue
			}
			valFrom, ok := valFromRaw.(map[string]any)
			if !ok {
				continue
			}
			if secRefRaw, ok := valFrom["secretKeyRef"]; ok && secRefRaw != nil {
				if secRef, ok := secRefRaw.(map[string]any); ok {
					secName, _ := secRef["name"].(string)
					if secName == "" {
						return errors.New("secretKeyRef name must not be empty")
					}
					var gsUID types.UID
					if live != nil {
						gsUID = live.GetUID()
					}
					if !isServerOwnedSecret(ctx, k, ns, name, gsUID, secName) {
						return fmt.Errorf("secret reference %q in env is not permitted: not a server-owned secret", secName)
					}
				}
			}
			if cmRefRaw, ok := valFrom["configMapKeyRef"]; ok && cmRefRaw != nil {
				if cmRef, ok := cmRefRaw.(map[string]any); ok {
					cmName, _ := cmRef["name"].(string)
					if cmName == "" {
						return errors.New("configMapKeyRef name must not be empty")
					}
					var gsUID types.UID
					if live != nil {
						gsUID = live.GetUID()
					}
					if !isServerOwnedConfigMap(ctx, k, ns, name, gsUID, cmName) {
						return fmt.Errorf("configMap reference %q in env is not permitted: not a server-owned configMap", cmName)
					}
				}
			}
		}
	}

	// 5. Validate spec.networking.tunnel.credentialsSecretRef for unowned secret references
	tunnelSecName, hasTunnelSec, _ := unstructured.NestedString(desired.Object, "spec", "networking", "tunnel", "credentialsSecretRef", "name")
	if hasTunnelSec && tunnelSecName != "" {
		var gsUID types.UID
		if live != nil {
			gsUID = live.GetUID()
		}
		if !isServerOwnedSecret(ctx, k, ns, name, gsUID, tunnelSecName) {
			return fmt.Errorf("tunnel credentials secret reference %q is not permitted: not a server-owned secret", tunnelSecName)
		}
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

// isServerOwnedSecret reports whether the given Secret belongs to the named GameServer
// in the specified namespace by inspecting the Secret's OwnerReferences.
// An OwnerReference specifying a non-empty UID must match the live GameServer UID;
// if the GameServer UID is unknown (e.g. during pre-creation validation), an OwnerReference
// that already specifies a concrete UID cannot match and is rejected.
func isServerOwnedSecret(ctx context.Context, k *kube.Client, ns, serverName string, gsUID types.UID, secretName string) bool {
	if secretName == "" || serverName == "" {
		return false
	}
	if k != nil && k.Dynamic != nil {
		gvr := schema.GroupVersionResource{Version: "v1", Resource: "secrets"}
		sec, err := k.Dynamic.Resource(gvr).Namespace(ns).Get(ctx, secretName, metav1.GetOptions{})
		if err == nil && sec != nil {
			for _, ref := range sec.GetOwnerReferences() {
				if ref.APIVersion == gameServerAPIVersion && ref.Kind == "GameServer" && ref.Name == serverName {
					// A create or clone has no live UID yet. An owner reference that
					// names a specific GameServer UID must not be accepted on a name match alone.
					if ref.UID != "" && ref.UID != gsUID {
						continue
					}
					return true
				}
			}
			return false
		}
	}
	return false
}

// isServerOwnedConfigMap reports whether the given ConfigMap belongs to the named GameServer
// in the specified namespace by inspecting the ConfigMap's OwnerReferences.
// An OwnerReference specifying a non-empty UID must match the live GameServer UID;
// if the GameServer UID is unknown (e.g. during pre-creation validation), an OwnerReference
// that already specifies a concrete UID cannot match and is rejected.
func isServerOwnedConfigMap(ctx context.Context, k *kube.Client, ns, serverName string, gsUID types.UID, cmName string) bool {
	if cmName == "" || serverName == "" {
		return false
	}
	if k != nil && k.Dynamic != nil {
		gvr := schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}
		cm, err := k.Dynamic.Resource(gvr).Namespace(ns).Get(ctx, cmName, metav1.GetOptions{})
		if err == nil && cm != nil {
			for _, ref := range cm.GetOwnerReferences() {
				if ref.APIVersion == gameServerAPIVersion && ref.Kind == "GameServer" && ref.Name == serverName {
					// A create or clone has no live UID yet. An owner reference that
					// names a specific GameServer UID must not be accepted on a name match alone.
					if ref.UID != "" && ref.UID != gsUID {
						continue
					}
					return true
				}
			}
			return false
		}
	}
	return false
}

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

// errPublicMappingsAdminOnly is returned when a non-admin tries to change the
// public address a server's DNS records point at.
var errPublicMappingsAdminOnly = errors.New("spec.networking.dns.publicMappings requires admin privileges")

// protectPublicMappings keeps a non-admin from adding, changing or removing
// the DNS public mappings of a server. A request that leaves the field out
// keeps the live mappings.
func protectPublicMappings(desired, live *unstructured.Unstructured) error {
	fields := []string{"spec", "networking", "dns", "publicMappings"}
	want, hasWant, err := unstructured.NestedSlice(desired.Object, fields...)
	if err != nil {
		return errors.New("spec.networking.dns.publicMappings must be a list")
	}
	hasWant = hasWant && len(want) > 0
	if live == nil {
		if hasWant {
			return errPublicMappingsAdminOnly
		}
		return nil
	}
	have, hasHave, _ := unstructured.NestedSlice(live.Object, fields...)
	hasHave = hasHave && len(have) > 0
	switch {
	case hasWant && (!hasHave || !sameJSON(want, have)):
		return errPublicMappingsAdminOnly
	case !hasWant && hasHave:
		if err := unstructured.SetNestedSlice(desired.Object, have, fields...); err != nil {
			return fmt.Errorf("keep DNS public mappings: %w", err)
		}
	}
	return nil
}

// errServiceAnnotationsAdminOnly is returned when a non-admin tries to change
// the annotations of a server's Service.
var errServiceAnnotationsAdminOnly = errors.New("spec.networking.serviceAnnotations requires admin privileges")

// protectServiceAnnotations keeps a non-admin from adding, changing or
// removing the annotations of a server's Service. A request that leaves the
// field out, or sends it empty, keeps the live annotations.
func protectServiceAnnotations(desired, live *unstructured.Unstructured) error {
	fields := []string{"spec", "networking", "serviceAnnotations"}
	want, _, err := unstructured.NestedFieldNoCopy(desired.Object, fields...)
	if err != nil {
		return errors.New("spec.networking must be an object")
	}
	wantMap, isMap := want.(map[string]any)
	if want != nil && !isMap {
		return errors.New("spec.networking.serviceAnnotations must be an object")
	}
	var have map[string]any
	if live != nil {
		if have, _, err = unstructured.NestedMap(live.Object, fields...); err != nil {
			return fmt.Errorf("read the live service annotations: %w", err)
		}
	}
	if len(wantMap) > 0 {
		if !sameJSON(wantMap, have) {
			return errServiceAnnotationsAdminOnly
		}
		return nil
	}
	if len(have) > 0 {
		if err := unstructured.SetNestedMap(desired.Object, have, fields...); err != nil {
			return fmt.Errorf("keep service annotations: %w", err)
		}
	}
	return nil
}

// errProbeCommandAdminOnly is returned when a non-admin tries to change the
// command a server's health probe runs.
var errProbeCommandAdminOnly = errors.New("a spec.probes entry that runs a command requires admin privileges")

// errProbeTemplateUnavailable means the server's template could not be read,
// so a probe command could not be compared with it.
var errProbeTemplateUnavailable = errors.New("the server's game template could not be read to check the probe command")

// protectProbeCommands keeps a non-admin from adding, changing or removing the
// command of a server's health probe: the kubelet runs it in the game
// container. The template's own command is not restricted, because the
// dashboard copies it into the server when a user edits only the timing of
// that probe. A request that leaves out a probe with another command keeps the
// live probe. Probes without a command are not restricted.
func protectProbeCommands(ctx context.Context, k *kube.Client, desired, live *unstructured.Unstructured) error {
	var tmpl *unstructured.Unstructured
	for _, name := range []string{"readiness", "liveness", "startup"} {
		want, _, err := unstructured.NestedFieldNoCopy(desired.Object, "spec", "probes", name, "exec")
		if err != nil {
			return fmt.Errorf("spec.probes.%s must be an object: %w", name, err)
		}
		var have any
		if live != nil {
			if have, _, err = unstructured.NestedFieldNoCopy(live.Object, "spec", "probes", name, "exec"); err != nil {
				return fmt.Errorf("read the live %s probe: %w", name, err)
			}
		}
		if sameJSON(want, have) {
			continue
		}
		if tmpl == nil {
			if tmpl, err = probeTemplate(ctx, k, desired, live); err != nil {
				return err
			}
		}
		inherited, _, err := unstructured.NestedFieldNoCopy(tmpl.Object, "spec", "probes", name, "exec")
		if err != nil {
			return fmt.Errorf("read the template's %s probe: %w", name, err)
		}
		if (want == nil || sameJSON(want, inherited)) && (have == nil || sameJSON(have, inherited)) {
			continue
		}
		if probe, _, _ := unstructured.NestedFieldNoCopy(desired.Object, "spec", "probes", name); probe != nil {
			return errProbeCommandAdminOnly
		}
		if err := keepProbe(desired, live, name); err != nil {
			return err
		}
	}
	return nil
}

// probeTemplate returns the template the server uses, or an empty one when it
// does not exist, so that no command counts as the template's.
func probeTemplate(ctx context.Context, k *kube.Client, desired, live *unstructured.Unstructured) (*unstructured.Unstructured, error) {
	server := desired
	if live != nil {
		server = live
	}
	tmpl, err := k.EffectiveGameTemplate(ctx, server)
	if apierrors.IsNotFound(err) {
		return &unstructured.Unstructured{Object: map[string]any{}}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errProbeTemplateUnavailable, err)
	}
	return tmpl, nil
}

// keepProbe copies the live server's probe into desired.
func keepProbe(desired, live *unstructured.Unstructured, name string) error {
	probe, _, err := unstructured.NestedMap(live.Object, "spec", "probes", name)
	if err != nil {
		return fmt.Errorf("read the live %s probe: %w", name, err)
	}
	// An explicit null would block writing below it.
	if probes, _, _ := unstructured.NestedFieldNoCopy(desired.Object, "spec", "probes"); probes == nil {
		unstructured.RemoveNestedField(desired.Object, "spec", "probes")
	}
	if err := unstructured.SetNestedMap(desired.Object, probe, "spec", "probes", name); err != nil {
		return fmt.Errorf("keep the %s probe: %w", name, err)
	}
	return nil
}

// sameJSON reports whether two decoded JSON values are equal once written
// back as JSON. A request body carries its numbers as float64 and an object
// read from Kubernetes as int64, so the values are not compared directly.
func sameJSON(a, b any) bool {
	ja, errA := json.Marshal(a)
	jb, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(ja, jb)
}
