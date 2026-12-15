package handlers

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/util/retry"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/GameplanePanel/gameplane/api/internal/ws"
)

// modTarget keeps the server, template and writes on the same selected client.
// Registry provider credentials are deliberately not part of this target: those
// remain centrally configured by the API administrator.
type modTarget struct {
	cluster   string
	k         *kube.Client
	namespace string
	server    *unstructured.Unstructured
	template  *unstructured.Unstructured
	approve   func(context.Context, access.Binding) bool
	idsOnly   bool
}

// A controller may publish unrelated status while an upstream call runs.
// Preserve that status on a retry, but never rebase an install onto a
// different pack, owner, backup approval or content policy.
func sameModInputs(original, current *unstructured.Unstructured) bool {
	if original == nil || current == nil || current.GetDeletionTimestamp() != nil ||
		original.GetNamespace() != current.GetNamespace() || original.GetName() != current.GetName() ||
		original.GetUID() != current.GetUID() || !reflect.DeepEqual(original.Object["spec"], current.Object["spec"]) {
		return false
	}
	a, b := original.GetAnnotations(), current.GetAnnotations()
	for _, key := range []string{ownerIDAnnotation, modpackRemoveAnnotation, modpackAdoptedAnnotation, packDestinationName, packDestinationUID, access.RecoveryDestinationUID} {
		old, present := a[key]
		next, found := b[key]
		if present != found || old != next {
			return false
		}
	}
	return true
}

func sameModState(original, current *unstructured.Unstructured) bool {
	if !sameModInputs(original, current) {
		return false
	}
	before, _, firstErr := unstructured.NestedFieldNoCopy(original.Object, "status", "modpack")
	after, _, lastErr := unstructured.NestedFieldNoCopy(current.Object, "status", "modpack")
	return firstErr == nil && lastErr == nil && reflect.DeepEqual(before, after)
}

// ID-list requests may overlap progress on an unchanged, explicitly selected
// pack. A new applied-only state or a different target isn't that selection.
// Pack edits and adoption always depend on the complete observed state.
func (t *modTarget) sameState(original, current *unstructured.Unstructured) bool {
	if unchanged := sameModState(original, current); !t.idsOnly || unchanged {
		return unchanged
	}
	if !sameModInputs(original, current) || original.GetAnnotations()[modpackRemoveAnnotation] != "" {
		return false
	}
	spec, ok, err := unstructured.NestedMap(original.Object, "spec", "modpack")
	if err != nil || !ok || strAt(original, "spec", "modpack", "provider") == "" || strAt(original, "spec", "modpack", "project") == "" {
		return false
	}
	status, found, err := unstructured.NestedMap(current.Object, "status", "modpack")
	if err != nil || !found {
		return false
	}
	if id, _, err := unstructured.NestedString(status, "requestId"); err != nil || id != "" && id != currentModpackRequestID(original) {
		return false
	}
	if next, exists, err := unstructured.NestedMap(status, "target"); err != nil || exists && !samePack(spec, next, true) {
		return false
	}
	applied, exists, err := unstructured.NestedMap(status, "applied")
	previous, _, priorErr := unstructured.NestedMap(original.Object, "status", "modpack", "applied")
	return err == nil && priorErr == nil && (reflect.DeepEqual(previous, applied) || samePack(spec, applied, exists))
}

func (t *modTarget) currentBinding(ctx context.Context) (access.Binding, bool) {
	prior, bound := access.ServerFrom(ctx)
	rt := access.RuntimeFrom(ctx)
	if !bound {
		return access.Binding{}, rt == nil && ctx.Err() == nil
	}
	if rt == nil || rt.Registry == nil || rt.Store == nil || !ws.StreamAuthorized(ctx) {
		return access.Binding{}, false
	}
	key := prior.Server.Target
	client, found := rt.Registry.Get(t.cluster)
	if !found || client != t.k || !t.sameState(prior.Server.Object, t.server) {
		return access.Binding{}, false
	}
	live, err := rt.RecoveryBinding(ctx, prior.Snapshot.UserID, t.cluster, t.namespace, t.server.GetName(), key.UID)
	return live, err == nil && key.RegistrationUID == live.Server.Target.RegistrationUID &&
		key.NamespaceUID == live.Server.Target.NamespaceUID && prior.Server.SameContentPolicy(live.Server) &&
		t.sameState(t.server, live.Server.Object)
}

func (t *modTarget) stillReadable(w http.ResponseWriter, req *http.Request) bool {
	if _, ok := t.currentBinding(req.Context()); !ok {
		http.Error(w, "content access changed", http.StatusForbidden)
		return false
	}
	return true
}

func (t *modTarget) approved(ctx context.Context) bool {
	if _, bound := access.ServerFrom(ctx); !bound {
		return access.RuntimeFrom(ctx) == nil
	}
	live, current := t.currentBinding(ctx)
	return current && t.approve != nil && t.approve(ctx, live)
}

// updateModTarget tolerates controller status writes without rebasing a user's
// change onto another server or concurrently edited configuration. Only an
// explicit Update conflict can retry; reads and all other failures stop here.
func updateModTarget(ctx context.Context, target *modTarget, apply func(*unstructured.Unstructured)) (*unstructured.Unstructured, error) {
	resource := target.k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(target.namespace)
	original := target.server.DeepCopy()
	var updated *unstructured.Unstructured
	var lastConflict error
	attempt := 0
	err := wait.ExponentialBackoffWithContext(ctx, retry.DefaultRetry, func(ctx context.Context) (bool, error) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		current := original.DeepCopy()
		if attempt > 0 {
			fresh, err := resource.Get(ctx, original.GetName(), metav1.GetOptions{})
			if err != nil {
				return false, err
			}
			if original.GetUID() == "" || fresh.GetUID() != original.GetUID() || fresh.GetDeletionTimestamp() != nil {
				return false, apierrors.NewNotFound(kube.GVRs["servers"].GroupResource(), original.GetName())
			}
			if !target.sameState(original, fresh) {
				return false, apierrors.NewConflict(kube.GVRs["servers"].GroupResource(), original.GetName(), errors.New("server configuration or ownership changed"))
			}
			if _, bound := access.ServerFrom(ctx); !bound && fresh.GetAnnotations()[collaboratorsAnnotation] != original.GetAnnotations()[collaboratorsAnnotation] {
				// Legacy mounts have no live policy binding to revalidate.
				return false, lastConflict
			}
			current = fresh.DeepCopy()
		}
		if !target.approved(ctx) {
			if lastConflict != nil {
				return false, lastConflict
			}
			return false, apierrors.NewForbidden(kube.GVRs["servers"].GroupResource(), original.GetName(), errors.New("content access changed"))
		}
		attempt++
		apply(current)
		var err error
		updated, err = resource.Update(ctx, current, metav1.UpdateOptions{})
		if apierrors.IsConflict(err) {
			lastConflict = err
			return false, nil
		}
		return err == nil, err
	})
	if wait.Interrupted(err) {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		if lastConflict != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			err = lastConflict
		}
	}
	if err != nil {
		return nil, err
	}
	return updated, nil
}

func loadModTarget(w http.ResponseWriter, req *http.Request, clients *kube.Registry, local *kube.Client) (*modTarget, bool) {
	return resolveModTarget(w, req, clients, local, false)
}

func resolveModTarget(w http.ResponseWriter, req *http.Request, clients *kube.Registry, local *kube.Client, idsOnly bool) (*modTarget, bool) {
	query, parseErr := url.ParseQuery(req.URL.RawQuery)
	if parseErr != nil || len(query["provider"]) > 1 || len(query["backupFirst"]) > 1 || len(query["type"]) > 1 {
		http.Error(w, "invalid content selection", http.StatusBadRequest)
		return nil, false
	}
	cluster := scope.DefaultCluster
	k := local
	if clients == nil {
		// Legacy mounts have no way to select a remote client.
		if rejectRemoteCluster(w, req) {
			return nil, false
		}
	} else {
		var err error
		cluster, err = scope.ResolveCluster(req, clients)
		if err != nil {
			httperr.Write(w, req, err)
			return nil, false
		}
		k, _ = clients.Get(cluster)
	}
	if k == nil || k.Dynamic == nil {
		httperr.Write(w, req, scope.ErrForbiddenCluster)
		return nil, false
	}
	ns, ok := resolveNS(w, req)
	if !ok {
		return nil, false
	}
	name := chi.URLParam(req, "name")
	gs, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Get(req.Context(), name, metav1.GetOptions{})
	if err != nil {
		httperr.Write(w, req, err)
		return nil, false
	}
	// Ownership fallback authorizes a UID, not a reusable server name. Check
	// before reading its template or making a provider request on its behalf.
	if gs == nil || gs.GetName() != name || gs.GetNamespace() != ns || gs.GetDeletionTimestamp() != nil ||
		rbac.ValidateServerIdentity(req.Context(), cluster, ns, name, string(gs.GetUID())) != nil {
		http.NotFound(w, req)
		return nil, false
	}
	target := &modTarget{cluster: cluster, k: k, namespace: ns, server: gs, idsOnly: idsOnly}
	if !target.stillReadable(w, req) {
		return nil, false
	}
	templateName, _, _ := unstructured.NestedString(gs.Object, "spec", "templateRef", "name")
	if templateName != "" {
		if binding, scoped := access.ServerFrom(req.Context()); scoped {
			target.template = binding.Server.ContentTemplate()
			if target.template == nil {
				http.Error(w, "module unavailable", http.StatusConflict)
				return nil, false
			}
		} else {
			target.template, err = k.Dynamic.Resource(kube.GVRs["templates"]).Get(req.Context(), templateName, metav1.GetOptions{})
		}
		if err != nil {
			httperr.Write(w, req, err)
			return nil, false
		}
	}
	return target, true
}
