package handlers

import (
	"context"
	"os"
	"reflect"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Ownership alone does not confer authority to convert a credential into
// an ordinary environment input. Keep previously admitted links in place
// across unrelated updates. Copies are new links at a different UID.
type serverCredentialUse struct {
	reserved, environment map[string]bool
	tunnel                map[string]bool
	unchanged             bool
}

func serverCredentialUses(ctx context.Context, k *kube.Client, owner, desired *unstructured.Unstructured) (serverCredentialUse, bool) {
	out := serverCredentialUse{reserved: map[string]bool{}, environment: map[string]bool{}, tunnel: map[string]bool{}}
	for _, gs := range []*unstructured.Unstructured{owner, desired} {
		out.reserved[strAt(gs, "spec", "backupPolicy", "repoRef", "name")] = true
		out.tunnel[strAt(gs, "spec", "networking", "tunnel", "credentialsSecretRef", "name")] = true
		out.tunnel[gs.GetName()+"-tunnel-auth"] = true
	}
	env, _, err := unstructured.NestedSlice(desired.Object, "spec", "env")
	if err != nil {
		return out, false
	}
	for _, item := range env {
		row, _ := item.(map[string]any)
		name, _, err := unstructured.NestedString(row, "valueFrom", "secretKeyRef", "name")
		if err != nil {
			return out, false
		}
		if name != "" {
			out.environment[name] = true
		}
	}
	if owner.GetUID() != "" && owner.GetUID() == desired.GetUID() && owner.GetName() == desired.GetName() && owner.GetNamespace() == desired.GetNamespace() {
		before, _, err := unstructured.NestedSlice(owner.Object, "spec", "env")
		oldTunnel, _, errA := unstructured.NestedFieldNoCopy(owner.Object, "spec", "networking", "tunnel")
		tunnel, _, errB := unstructured.NestedFieldNoCopy(desired.Object, "spec", "networking", "tunnel")
		out.unchanged = err == nil && errA == nil && errB == nil && reflect.DeepEqual(before, env) && reflect.DeepEqual(oldTunnel, tunnel)
	}
	tmpl, err := k.EffectiveGameTemplate(ctx, owner)
	if err != nil || tmpl == nil || tmpl.GetDeletionTimestamp() != nil {
		return out, false
	}
	out.reserved[strAt(tmpl, "spec", "rcon", "passwordSecretRef", "name")] = true
	registry, _, err := unstructured.NestedMap(tmpl.Object, "spec", "capabilities", "mods", "registry")
	if err != nil {
		return out, false
	}
	providers, _, err := unstructured.NestedSlice(registry, "providers")
	if err != nil {
		return out, false
	}
	for _, raw := range append(providers, registry) {
		p, ok := raw.(map[string]any)
		name, _, err := unstructured.NestedString(p, "credentialsSecretRef", "name")
		if !ok || err != nil {
			return out, false
		}
		out.reserved[name] = true
	}
	return out, true
}

func serviceCredential(name, typ string, labels map[string]string) bool {
	return sa.CredentialReserved(name, typ, labels, os.Getenv("GAMEPLANE_SFTP_HOST_KEY_SECRET"))
}

func (u serverCredentialUse) available(owner, name string, forTunnel bool) bool {
	return name != "" && !u.reserved[name] && !sa.ServerCredentialReserved(owner, name) &&
		(forTunnel && !u.environment[name] || !forTunnel && !u.tunnel[name])
}

// A tunnel write cannot repurpose an active environment, repository,
// registry or RCON Secret, even if the caller supplies no reference.
func tunnelKeyAvailable(ctx context.Context, k *kube.Client, gs *unstructured.Unstructured) bool {
	if access.RuntimeFrom(ctx) == nil {
		return true
	}
	name := gs.GetName() + "-tunnel-auth"
	uses, ok := serverCredentialUses(ctx, k, gs, gs)
	return ok && !serviceCredential(name, "", nil) && uses.available(gs.GetName(), name, true)
}
