package handlers

import (
	"context"
	"errors"
	"reflect"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
)

// Names, labels and partial owner references cannot authorize access to
// credentials. A shared resource can affect a different workload too.
func soleServerOwner(obj metav1.Object, name string, uid types.UID) bool {
	if name == "" || uid == "" || obj.GetDeletionTimestamp() != nil {
		return false
	}
	refs := obj.GetOwnerReferences()
	return len(refs) == 1 && refs[0].APIVersion == gameServerAPIVersion && refs[0].Kind == "GameServer" &&
		refs[0].Name == name && refs[0].UID == uid
}

// A failed or missing credential must not prevent a user with disable
// authority from stopping the tunnel. This never admits a reference, a
// different recipient, or a copy to a different GameServer.
func onlyDisablingTunnel(live, next *unstructured.Unstructured) bool {
	if live == nil || live.GetUID() == "" || live.GetUID() != next.GetUID() || live.GetName() != next.GetName() || live.GetNamespace() != next.GetNamespace() {
		return false
	}
	prior, _, err := unstructured.NestedMap(live.Object, "spec", "networking", "tunnel")
	desired, _, errNext := unstructured.NestedMap(next.Object, "spec", "networking", "tunnel")
	if err != nil || errNext != nil || prior["enabled"] != true || desired == nil || desired["enabled"] != false && desired["enabled"] != nil {
		return false
	}
	delete(prior, "enabled")
	delete(desired, "enabled")
	return reflect.DeepEqual(prior, desired)
}

// Verify access against the live owner, even when validating a copy whose
// destination has no GameServer UID yet. The owner supplies the template.
func referenceOwner(ctx context.Context, k *kube.Client, cl, ns string, owner *unstructured.Unstructured) (access.Binding, bool) {
	rt := access.RuntimeFrom(ctx)
	if !accessRuntimeReady(rt) || owner == nil || !isPanelSession(ctx) {
		return access.Binding{}, false
	}
	b, ok := boundWorkloadAt(ctx, rt.Registry, k, cl, ns, owner.GetName())
	if !ok || !sameModInputs(owner, b.Server.Object) || owner.GetDeletionTimestamp() != nil {
		return access.Binding{}, false
	}
	live, err := access.ReloadForCaller(ctx, rt.Store, b.Snapshot.UserID, b.Server.Target)
	return b, err == nil && b.Snapshot.SameAuthority(live)
}

// An ordinary creation or clone has no server UID yet. A CSI restore instead
// has a verified source. The operator rechecks that owner before copying
// inputs to new, independently owned Secrets and ConfigMaps on the target.
func validateServerReferences(ctx context.Context, k *kube.Client, cl, ns string, desired, owner *unstructured.Unstructured) error {
	destination := strAt(desired, "spec", "backupPolicy", "repoRef", "name")
	var checkedOwner access.Binding
	checkOwner := func() bool {
		if checkedOwner.Server.Object != nil {
			return true
		}
		b, ok := referenceOwner(ctx, k, cl, ns, owner)
		if ok {
			checkedOwner = b
		}
		return ok
	}
	var uses *serverCredentialUse
	type reference struct {
		resource, name string
		tunnel         bool
	}
	checked := map[reference]bool{}
	owned := func(resource string, input any, tunnel bool) bool {
		ref, ok := input.(map[string]any)
		name, _ := ref["name"].(string)
		if !ok || len(validation.IsDNS1123Subdomain(name)) != 0 ||
			resource == "secrets" && name == destination || !checkOwner() {
			return false
		}
		gvr := schema.GroupVersionResource{Version: "v1", Resource: resource}
		id := reference{resource, name, tunnel}
		if checked[id] {
			return true
		}
		obj, err := k.Dynamic.Resource(gvr).Namespace(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil || obj == nil || obj.GetName() != name || obj.GetNamespace() != ns ||
			!soleServerOwner(obj, owner.GetName(), owner.GetUID()) || resource == "secrets" && obj.GetLabels()[destinationLabel] == "true" {
			return false
		}
		if resource == "secrets" {
			if uses == nil {
				found, valid := credentialUsesForTemplate(owner, desired, credentialTemplate(checkedOwner.Server))
				if !valid && !found.unchanged {
					return false
				}
				uses = &found
			}
			typ, _, typeErr := unstructured.NestedString(obj.Object, "type")
			if !uses.unchanged && (typeErr != nil || sa.HasRCONGrant(obj.GetAnnotations()) || serviceCredential(name, typ, obj.GetLabels()) || !uses.available(owner.GetName(), name, tunnel)) {
				return false
			}
		}
		checked[id] = true
		return true
	}
	env, _, err := unstructured.NestedSlice(desired.Object, "spec", "env")
	if err != nil {
		return errors.New("invalid server environment")
	}
	for _, value := range env {
		item, ok := value.(map[string]any)
		if !ok {
			return errors.New("invalid server environment entry")
		}
		if item["valueFrom"] == nil {
			continue
		}
		from, ok := item["valueFrom"].(map[string]any)
		if !ok || len(from) != 1 || item["value"] != nil && item["value"] != "" ||
			(from["secretKeyRef"] != nil && !owned("secrets", from["secretKeyRef"], false)) ||
			(from["configMapKeyRef"] != nil && !owned("configmaps", from["configMapKeyRef"], false)) {
			return errors.New("environment reference is not a permitted server-owned input")
		}
	}
	ref, _, err := unstructured.NestedFieldNoCopy(desired.Object, "spec", "networking", "tunnel", "credentialsSecretRef")
	if err != nil || ref != nil && (!checkOwner() || !onlyDisablingTunnel(owner, desired) && !owned("secrets", ref, true)) {
		return errors.New("tunnel credentials are not a permitted server-owned input")
	}
	return nil
}
