package handlers

import (
	"context"
	"maps"
	"net/http"
	"reflect"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const (
	restorePackID = "gameplane.local/access-modpack-request-id"
	restoreModIDs = "gameplane.local/access-mod-ids"
)

// Request IDs, pre-change backups and adoption/removal markers belong only
// to the server on which the original operation was approved.
func clientContentControls(obj *unstructured.Unstructured) bool {
	ann := obj.GetAnnotations()
	for _, key := range []string{packDestinationName, packDestinationUID, modpackRemoveAnnotation, modpackAdoptedAnnotation,
		"gameplane.local/modpack-request-id", restorePackID, restoreModIDs} {
		if _, present := ann[key]; present {
			return true
		}
	}
	return false
}

func clearCopiedContentControls(clone *unstructured.Unstructured) {
	for _, key := range []string{"requestId", "backupFirst"} {
		unstructured.RemoveNestedField(clone.Object, "spec", "modpack", key)
	}
}

// Use a fresh request ID only after validating the final copy. For CSI the
// worker consumes the ID and ID-list approval from the immutable Restore.
func stampInitialContent(desired, restore *unstructured.Unstructured) bool {
	if restore != nil && len(readModIDs(desired)) != 0 {
		stampRecovery(restore, restoreModIDs, "approved")
	}
	_, has, err := unstructured.NestedMap(desired.Object, "spec", "modpack")
	if !has || err != nil {
		return err == nil
	}
	id, err := newModpackRequestID()
	if err != nil {
		return false
	}
	if restore != nil {
		stampRecovery(restore, restorePackID, id)
		return true
	}
	return unstructured.SetNestedField(desired.Object, id, "spec", "modpack", "requestId") == nil
}

type initialContent struct {
	ids  []ModID
	pack *modpackInstallBody
}

func readInitialContent(obj *unstructured.Unstructured) (initialContent, bool) {
	mod, _, err := unstructured.NestedMap(obj.Object, "spec", "mods")
	if err != nil || !validIDList(mod) {
		return initialContent{}, false
	}
	next := initialContent{ids: readModIDs(obj)}
	pack, found, err := unstructured.NestedMap(obj.Object, "spec", "modpack")
	if err != nil {
		return initialContent{}, false
	}
	if found {
		body, ok := genericPackBody(pack, nil)
		if !ok || body.BackupFirst {
			return initialContent{}, false
		}
		next.pack = &body
	}
	return next, true
}

// Check all selected effects before reaching a registry, then repeat against
// the current placement and session after any potentially slow lookup.
func (h *registryHandler) admitInitialContent(r *http.Request, k *kube.Client, obj *unstructured.Unstructured, source *access.Binding, csi bool) bool {
	ctx := r.Context()
	rt := access.RuntimeFrom(ctx)
	if rt == nil {
		return true
	}
	choice, valid := readInitialContent(obj)
	if !valid {
		return false
	}
	if len(choice.ids) == 0 && choice.pack == nil {
		return prepareContentEnvironment(ctx, k, obj, nil, false)
	}
	cl, ns := scope.RequestedCluster(r), obj.GetNamespace()
	current := func(ctx context.Context) (access.Binding, bool) {
		actor, err := currentWorkloadActor(ctx, rt, k, cl, ns)
		if err != nil || actor == nil || !rbac.InfrastructureAllowed(actor, cl, ns, "servers:create", "servers:write") {
			return access.Binding{}, false
		}
		actorCtx := auth.WithUser(ctx, actor)
		check := r.WithContext(actorCtx)
		checked := obj.DeepCopy()
		if checkProvisionTemplate(check, k, ns, checked) != nil || !maps.Equal(checked.GetAnnotations(), obj.GetAnnotations()) {
			return access.Binding{}, false
		}
		b, err := rt.ProvisionContentBinding(actorCtx, actor.ID, cl, ns, obj)
		if err != nil || csi && (source == nil || !source.Server.SameContentRuntime(b.Server)) ||
			!safeInitialEnvironment(b.Server.ContentTemplate(), obj) {
			return access.Binding{}, false
		}
		return b, h.permitInitialEffects(check, k, b, choice)
	}
	b, ok := current(ctx)
	if !ok {
		return false
	}
	if choice.pack != nil {
		tmpl := b.Server.ContentTemplate()
		prov, ok := pickProvider(tmpl, choice.pack.Provider)
		if !ok || h == nil || h.reg == nil {
			return false
		}
		entry := activeVersionEntry(tmpl, strAt(obj, "spec", "version"))
		check := r.WithContext(access.WithBinding(ctx, b))
		if !h.admitPackVersion(check, prov, choice.pack, entry) {
			return false
		}
	}
	if source != nil && !sourceContentCurrent(ctx, rt, *source, csi) {
		return false
	}
	live, ok := current(ctx)
	a, z := b.Server.Target, live.Server.Target
	return ok && ctx.Err() == nil && a.RegistrationUID == z.RegistrationUID && a.NamespaceUID == z.NamespaceUID &&
		b.Server.SameContentPolicy(live.Server)
}

func (h *registryHandler) permitInitialEffects(r *http.Request, k *kube.Client, b access.Binding, choice initialContent) bool {
	tmpl := b.Server.ContentTemplate()
	if len(choice.ids) > 0 && (!declaresIDList(tmpl) || !permitModIDs(r, b, nil, choice.ids, access.Projection("content.install"))) {
		return false
	}
	if choice.pack == nil {
		return true
	}
	if h == nil || h.reg == nil {
		return false
	}
	t := b.Server.Target
	target := &modTarget{k: k, server: b.Server.Object, template: tmpl, namespace: t.Namespace, cluster: t.Cluster}
	const action = "content.packInstall"
	if _, ok := h.admitPack(r.WithContext(access.WithBinding(r.Context(), b)), target, action, false, access.Projection(action)); !ok {
		return false
	}
	prov, ok := pickProvider(tmpl, choice.pack.Provider)
	return ok && prov.modpacks != nil && prov.modpacks.refEnv != "" && h.modpacksBlockedReason(r.Context(), target, prov) == ""
}

func sourceContentCurrent(ctx context.Context, rt *access.Runtime, prior access.Binding, csi bool) bool {
	t := prior.Server.Target
	next, err := rt.RecoveryBinding(ctx, prior.Snapshot.UserID, t.Cluster, t.Namespace, t.Name, t.UID)
	if err != nil || next.Server.Target.RegistrationUID != t.RegistrationUID || next.Server.Target.NamespaceUID != t.NamespaceUID ||
		!prior.Server.SameContentPolicy(next.Server) {
		return false
	}
	old, cur := prior.Server.Object, next.Server.Object
	if old.GetGeneration() != cur.GetGeneration() || !maps.Equal(old.GetLabels(), cur.GetLabels()) || !maps.Equal(old.GetAnnotations(), cur.GetAnnotations()) ||
		!reflect.DeepEqual(old.Object["spec"], cur.Object["spec"]) || !copySettingsVisible(ctx, next, cur, csi) {
		return false
	}
	if csi {
		return recoveryAllowed(ctx, next, "backups.download", access.Projection("backups.download"), nil) &&
			recoveryAllowed(ctx, next, "restores.createNew", recoveryOp("POST", "/restores"), nil)
	}
	return next.Snapshot.OwnerAuthority(next.Server.Gates(ctx)) || next.Snapshot.HasFleet("servers:write")
}
