package handlers

import (
	"context"
	"net/http"
	"reflect"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// checkServerFieldDiff checks the payload actually submitted to generic PUT.
// An omitted invisible field survives a round trip; explicit clears and mixed
// writes require every selected field's effective view and mutation.
func checkServerFieldDiff(r *http.Request, b access.Binding, desired, live *unstructured.Unstructured, content *registryHandler) bool {
	if !rawContentDiff(r, b, desired) || strAt(live, "spec", "image") != strAt(desired, "spec", "image") && !contentSelectionSafe(b, sa.PackAlias|sa.IDAlias) {
		return false
	}
	before, after := live.DeepCopy(), desired.DeepCopy()
	ref := []string{"spec", "networking", "tunnel", "credentialsSecretRef"}
	oldRef, hadRef, oldErr := unstructured.NestedFieldCopy(live.Object, ref...)
	newRef, hasRef, newErr := unstructured.NestedFieldCopy(desired.Object, ref...)
	if oldErr != nil || newErr != nil {
		return false
	}
	if hadRef && !hasRef {
		// Generic projections omit the write-only reference. The dedicated
		// credential route coordinates the Secret and GameServer writes.
		if err := unstructured.SetNestedField(desired.Object, oldRef, ref...); err != nil {
			return false
		}
	} else if hadRef != hasRef || !reflect.DeepEqual(oldRef, newRef) {
		return false
	}
	unstructured.RemoveNestedField(before.Object, ref...)
	unstructured.RemoveNestedField(after.Object, ref...)
	if !checkVersionDiff(r, b, before, after, desired) {
		return false
	}
	if !contentPackDiff(r, b, before, after, desired, content) || !contentIDsDiff(r, b, before, after, desired) || !gameFieldDiff(r, b, before, after, desired) {
		return false
	}
	resourceChange := false
	for _, section := range []string{"general", "version", "resources", "networking", "lifecycle", "placement", "security"} {
		id := "settings." + section + ".edit"
		for _, field := range sa.StaticFields(id) {
			if section == "version" && field == "version" {
				continue // checkVersionDiff consumed both catalog and custom selections.
			}
			path := fieldPath(section, field)
			if len(path) == 0 {
				continue
			}
			old, had, e1 := unstructured.NestedFieldCopy(before.Object, path...)
			value, has, e2 := unstructured.NestedFieldCopy(after.Object, path...)
			if e1 != nil || e2 != nil {
				return false
			}
			sel := sa.Selector{Field: field}
			// A correct guess of an invisible value must fail just like a
			// wrong guess. Security overrides already went through their
			// own admission, which restores omitted fields before this diff.
			visible := func(ctx context.Context) bool {
				view := "settings." + section + ".view"
				see := b.Server.Request(view, sel, access.Projection(view))
				return b.Snapshot.Decide(see, b.Server.Gates(ctx)).Status == access.Permitted
			}
			if has && section != "security" && !b.Snapshot.FullBaselineRead() && !visible(r.Context()) {
				return false
			}
			if had != has || !reflect.DeepEqual(old, value) {
				redacted := field == "tunnel.frp.caCertificate" && !validSavedRelayTrust(live)
				if had && !has && (redacted || !visible(r.Context())) {
					if err := unstructured.SetNestedField(desired.Object, old, path...); err != nil {
						return false
					}
				} else {
					if field == "tunnel.frp.remotePorts" && value == nil && !parentRemovesFRP(desired) {
						return false
					}
					resourceChange = resourceChange || section == "resources"
					op := b.Server.Request(id, sel, sa.Operation{Transport: "HTTP", Name: "PUT /servers/{name}"})
					if settingDecision(r, b, op, value).Status != access.Permitted {
						return false
					}
				}
			}
			unstructured.RemoveNestedField(before.Object, path...)
			unstructured.RemoveNestedField(after.Object, path...)
		}
	}
	if resourceChange && !withinResourceLimits(desired, b.Server.ContentTemplate()) {
		return false
	}
	// Container shape can differ after removing the last selected field.
	// Compare only remaining leaf values. Indirect changes to decorations,
	// game content, schedules or arbitrary fields need the broad legacy read
	// and their own reviewed effects before they can be dispatched.
	beforeSpec, _, _ := unstructured.NestedMap(before.Object, "spec")
	afterSpec, _, _ := unstructured.NestedMap(after.Object, "spec")
	clearEmpty(beforeSpec)
	clearEmpty(afterSpec)
	annsBefore, annsAfter := before.GetAnnotations(), after.GetAnnotations()
	for _, key := range []string{packDestinationName, packDestinationUID, modpackRemoveAnnotation, modpackAdoptedAnnotation} {
		if annsBefore[key] != annsAfter[key] {
			return false
		}
	}
	if reflect.DeepEqual(beforeSpec, afterSpec) && reflect.DeepEqual(before.GetLabels(), after.GetLabels()) && sameStrings(annsBefore, annsAfter) {
		return true
	}
	if !b.Snapshot.FullBaselineRead() {
		return false
	}
	// Inline backup policies use the same schedule and destination decisions
	// as provisioning, applied by validateAndProtectGameServer after this diff.
	for _, key := range []string{"mods", "modpack"} {
		if !reflect.DeepEqual(beforeSpec[key], afterSpec[key]) {
			return false
		}
	}
	return true
}

func clearEmpty(m map[string]any) {
	for k, v := range m {
		if child, ok := v.(map[string]any); ok {
			clearEmpty(child)
			if len(child) == 0 {
				delete(m, k)
			}
		}
	}
}
func sameStrings(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			return false
		}
	}
	return true
}
