package handlers

import (
	"context"
	"reflect"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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

func credentialUsesForTemplate(owner, desired, tmpl *unstructured.Unstructured) (serverCredentialUse, bool) {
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
		row, valid := item.(map[string]any)
		name, _, err := unstructured.NestedString(row, "valueFrom", "secretKeyRef", "name")
		if !valid || err != nil {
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
	if tmpl == nil || tmpl.GetDeletionTimestamp() != nil {
		return out, false
	}
	inputs, valid := templateCredentialInputs(tmpl)
	if !valid {
		return out, false
	}
	for _, name := range inputs.links {
		out.reserved[name] = true
	}
	for name := range inputs.envRefs {
		out.environment[name] = true
	}
	// Older provider contracts could include one explicit registry-wide link.
	name, _, err := unstructured.NestedString(tmpl.Object, "spec", "capabilities", "mods", "registry", "credentialsSecretRef", "name")
	if err != nil {
		return out, false
	}
	out.reserved[name] = true
	return out, true
}

func serviceCredential(name, typ string, labels map[string]string) bool {
	return sa.CredentialReserved(name, typ, labels, sa.SFTPHostKeySecret())
}

func (u serverCredentialUse) available(owner, name string, forTunnel bool) bool {
	return name != "" && !u.reserved[name] && !sa.ServerCredentialReserved(owner, name) &&
		(forTunnel && !u.environment[name] || !forTunnel && !u.tunnel[name])
}

// permits checks a new reference to this Secret, for the save check and for
// the list a user picks from.
func (u serverCredentialUse) permits(sec metav1.Object, typ, owner string, forTunnel bool) bool {
	return !sa.HasRCONGrant(sec.GetAnnotations()) && !serviceCredential(sec.GetName(), typ, sec.GetLabels()) &&
		u.available(owner, sec.GetName(), forTunnel)
}

// Use only the template already verified by the server resolver. Earlier
// immutable, server-owned snapshots include their revision digest but may
// predate the catalog UID. Never borrow provenance from today's catalog.
func credentialTemplate(server access.Server) *unstructured.Unstructured {
	tmpl, err := server.ResolvedTemplate()
	if err != nil || tmpl.GetDeletionTimestamp() != nil || server.Object == nil ||
		tmpl.GetUID() == "" && server.Object.GetAnnotations()[kube.EffectiveTemplateRevisionAnnotation] == "" {
		return nil
	}
	return tmpl
}

// A tunnel write cannot repurpose an active environment, repository,
// registry or RCON Secret, even if the caller supplies no reference.
func tunnelKeyAvailable(ctx context.Context, b access.Binding, name string) bool {
	gs := b.Server.Object
	t := b.Server.Target
	if !accessRuntimeReady(access.RuntimeFrom(ctx)) || !sameServerResult(gs, t.Namespace, t.Name, t.UID) {
		return false
	}
	uses, ok := credentialUsesForTemplate(gs, gs, credentialTemplate(b.Server))
	return ok && !serviceCredential(name, "", nil) && uses.available(gs.GetName(), name, true)
}
