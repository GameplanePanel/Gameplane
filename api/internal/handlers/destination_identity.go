package handlers

import (
	"net/http"
	"reflect"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// A supplied header must describe a destination selected by this operation.
// An empty selection never matches, even if the header itself is blank.
func destinationIdentityMatches(r *http.Request, uid string) bool {
	return recoveryIdentityMatches(r, "X-Gameplane-Destination-UID", uid)
}

// Compare the optional client precondition to fresh admission pins, never to
// the client's annotations or to an unrelated previous policy. A combined
// operation may identify one destination only if all selections agree.
func serverDestinationsCurrent(r *http.Request, k *kube.Client, desired, live *unstructured.Unstructured) bool {
	ctx := r.Context()
	cl := scope.RequestedCluster(r)
	pin, ok := pinPanelWorkload(ctx, k, cl)
	if !ok || desired == nil {
		return false
	}
	before, valid := inlinePolicy(live)
	after, ok := inlinePolicy(desired)
	if !valid || !ok {
		return false
	}
	selected := ""
	if after != nil && !reflect.DeepEqual(before, after) {
		changes, ok := access.ScheduleChanges(before, after)
		if !ok {
			return false
		}
		if !pauseOnly(changes) {
			// The original decision may predate a slow registry or template read.
			// A new permission or Secret cannot substitute for that decision.
			selected = desired.GetAnnotations()[access.RecoveryDestinationUID]
			checked := desired.DeepCopy()
			if selected == "" || !admitInlinePolicy(ctx, k, cl, desired.GetNamespace(), desired.GetName(), checked, live) || checked.GetAnnotations()[access.RecoveryDestinationUID] != selected {
				return false
			}
		}
	}
	if live != nil && strAt(desired, "spec", "modpack", "requestId") != strAt(live, "spec", "modpack", "requestId") {
		if backup, _, _ := unstructured.NestedBool(desired.Object, "spec", "modpack", "backupFirst"); backup {
			b, bound := referenceOwner(ctx, k, cl, desired.GetNamespace(), live)
			if !bound {
				return false
			}
			name, uid := recoveryPointDestination(ctx, k, b)
			ann := desired.GetAnnotations()
			if uid == "" || ann[packDestinationUID] != uid || ann[packDestinationName] != name || !destinationIdentityMatches(r, uid) {
				return false
			}
			if selected == "" {
				selected = uid
			}
		}
	}
	return destinationIdentityMatches(r, selected) && pin.Current(access.RuntimeFrom(ctx).Registry, cl)
}
