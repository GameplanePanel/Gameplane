// Package handlers implements the REST surface of the API. The design
// deliberately sticks close to the Kubernetes API shape — the dashboard
// talks to the API, the API to the dynamic client, and the dynamic
// client to Gameplane CRDs. No intermediate DTOs.
package handlers

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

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
		if cluster(gvr) {
			r.Use(catalogAccess(reg, store, nil))
		}
		r.Get("/", listHandler(reg, store, path))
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
		k, ok := resolveAccessCluster(w, req, reg)
		if !ok {
			return
		}
		ns, ok := resolveNS(w, req)
		if !ok {
			return
		}
		ctx, name := req.Context(), chi.URLParam(req, "name")
		prior, ok := resourceServer(req, reg, k, ns, name)
		if !ok {
			accountDenied(w, req)
			return
		}
		cl := prior.Server.Target.Cluster
		catalog := prior.Snapshot.HasFleetAt("templates:read", false) &&
			(prior.Snapshot.PrimaryAdmin || auth.UserFromContext(ctx).Can("templates:read", false, cl, ""))
		live, ok := currentResourceServer(req, reg, k, prior)
		if !ok {
			accountDenied(w, req)
			return
		}
		if !catalog {
			writeJSON(w, live.Server.DisplayTemplate(ctx, live.Snapshot))
			return
		}
		tmpl, err := live.Server.ResolvedTemplate()
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		writeJSON(w, live.WithControlHints(ctx, catalogTemplate(tmpl)).Object)
	}
}

func listHandler(reg *kube.Registry, store *db.Store, route string) http.HandlerFunc {
	gvr := kube.GVRs[route]
	return func(w http.ResponseWriter, req *http.Request) {
		if !cluster(gvr) {
			rt := access.RuntimeFrom(req.Context())
			if !accessRuntimeReady(rt) || auth.UserFromContext(req.Context()) == nil || store != nil && rt.Store != store {
				accountDenied(w, req)
				return
			}
			if collectionAuthorized(w, req, reg, rt.Store) {
				selectedCollection(w, req, reg, route, false)
			}
			return
		}
		k, ok := resolveResourceCluster(w, req, reg, gvr.Resource)
		if !ok {
			return
		}
		list, err := k.Dynamic.Resource(gvr).List(req.Context(), metav1.ListOptions{})
		if !currentTemplateReader(w, req, k) {
			return
		}
		if err == nil && list != nil {
			for i := range list.Items {
				list.Items[i] = *catalogTemplate(&list.Items[i])
			}
		}
		writeOrErr(w, req, list, err)
	}
}

func getHandler(reg *kube.Registry, gvr schema.GroupVersionResource) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		k, ok := resolveResourceCluster(w, req, reg, gvr.Resource)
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
			if !currentTemplateReader(w, req, k) {
				return
			}
			if err == nil && obj != nil {
				obj = catalogTemplate(obj)
			}
		} else {
			ns, ok := resolveNS(w, req)
			if !ok {
				return
			}
			if gvr.Resource == "gameservers" {
				prior, ok := resourceServer(req, reg, k, ns, name)
				if !ok {
					accountDenied(w, req)
					return
				}
				conflict := lookupAddressConflict(req.Context(), k, prior)
				live, ok := currentResourceServer(req, reg, k, prior)
				if !ok {
					httperr.Write(w, req, apierrors.NewNotFound(gvr.GroupResource(), name))
					return
				}
				projected := projectCurrentServer(req.Context(), live)
				conflict.include(req.Context(), live, projected)
				if live.Snapshot.FullBaselineRead() {
					includeSettingsRevision(w, req, live)
				}
				writeJSON(w, projected)
				return
			}
			obj, err = k.Dynamic.Resource(gvr).Namespace(ns).Get(req.Context(), name, metav1.GetOptions{})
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
		k, ok := resolveResourceCluster(w, req, reg, gvr.Resource)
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
		if !cluster(gvr) && !placement.matches(req.Context()) {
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
		// The authenticated creator owns the new server at this placement.
		if gvr.Resource == "gameservers" {
			if obj.GetNamespace() != "" && obj.GetNamespace() != ns {
				accountDenied(w, req)
				return
			}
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
			if !currentTemplateReader(w, req, k) {
				return
			}
			if err == nil && created != nil {
				created = catalogTemplate(created)
			}
		} else {
			obj.SetNamespace(ns)
			if kind := access.RecoveryKind(gvr.Resource); kind != "" && !admitRecovery(req, k, kind, obj, nil, content) {
				http.Error(w, "recovery operation unavailable", http.StatusForbidden)
				return
			}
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
				placement.commitServer(w, req, auditor, obj, http.StatusCreated)
				return
			}
			if !placement.matches(req.Context()) {
				http.Error(w, "placement unavailable", http.StatusForbidden)
				return
			}
			created, err = k.Dynamic.Resource(gvr).Namespace(ns).Create(req.Context(), obj, metav1.CreateOptions{})
		}
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		if kind := access.RecoveryKind(gvr.Resource); kind != "" {
			projected, visible := childProjection(req, k, kind, created)
			if visible {
				_ = json.NewEncoder(w).Encode(projected)
			}
			return
		}
		_ = json.NewEncoder(w).Encode(created)
	}
}

func deleteHandler(reg *kube.Registry, store *db.Store, gvr schema.GroupVersionResource) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		k, ok := resolveResourceCluster(w, req, reg, gvr.Resource)
		if !ok {
			return
		}
		name := chi.URLParam(req, "name")
		var err error
		var ns string
		var deleted *unstructured.Unstructured
		if cluster(gvr) {
			live, getErr := k.Dynamic.Resource(gvr).Get(req.Context(), name, metav1.GetOptions{})
			if !currentTemplateReader(w, req, k) {
				return
			}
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
			var prior access.Binding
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
				prior, ok = resourceServer(req, reg, k, ns, name)
				rt := access.RuntimeFrom(req.Context())
				if !ok || !prior.Snapshot.OwnerAuthority(prior.Server.Gates(req.Context())) ||
					store != nil && store != rt.Store {
					accountDenied(w, req)
					return
				}
				live, ok := currentResourceServer(req, reg, k, prior)
				if !ok || live.Server.Object.GetResourceVersion() == "" ||
					!live.Snapshot.OwnerAuthority(live.Server.Gates(req.Context())) {
					httperr.Write(w, req, apierrors.NewNotFound(gvr.GroupResource(), name))
					return
				}
				deleted = live.Server.Object
				options.Preconditions = objectDeletePreconditions(deleted)
			}
			if kind := access.RecoveryKind(gvr.Resource); kind != "" {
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
			objects := k.Dynamic.Resource(gvr).Namespace(ns)
			err = objects.Delete(req.Context(), name, options)
			// Retry a proven heartbeat conflict once, with fresh UID and
			// resourceVersion preconditions. Cleanup still runs only on success.
			if deleted != nil && apierrors.IsConflict(err) {
				if fresh, retry := serverAfterDeleteConflict(req, reg, k, prior, deleted); retry {
					deleted = fresh
					options.Preconditions = objectDeletePreconditions(fresh)
					err = objects.Delete(req.Context(), name, options)
				}
			}
		}
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		if deleted != nil {
			shares := access.RuntimeFrom(req.Context()).Store
			// Keep the cluster and UID used by the deletion, even if the
			// registration disappears or the name is reused before cleanup.
			clusterID := scope.RequestedCluster(req)
			if rerr := shares.RevokeServerShares(req.Context(), clusterID, ns, name, string(deleted.GetUID()), deleted.GetCreationTimestamp().Time); rerr != nil {
				slog.Warn("revoke share links after server delete", "server", name, "namespace", ns, "err", rerr)
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

var errTemplateAdmin = errors.New("creating a template or changing its workload configuration requires templates:admin on this cluster")
