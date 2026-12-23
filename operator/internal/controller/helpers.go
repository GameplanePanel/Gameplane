package controller

import (
	"context"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// upsertCondition replaces a condition by Type if present, otherwise
// appends. Sets LastTransitionTime to now when the status flips. Preserve the
// input slice so callers can compare old and new conditions before persisting.
func upsertCondition(conds []metav1.Condition, c metav1.Condition) []metav1.Condition {
	conds = append([]metav1.Condition(nil), conds...)
	now := metav1.Now()
	for i := range conds {
		if conds[i].Type != c.Type {
			continue
		}
		if conds[i].Status != c.Status {
			c.LastTransitionTime = now
		} else {
			c.LastTransitionTime = conds[i].LastTransitionTime
		}
		// Bounds check: i is guaranteed to be valid from the range loop
		if i < len(conds) {
			conds[i] = c
		}
		return conds
	}
	if c.LastTransitionTime.IsZero() {
		c.LastTransitionTime = now
	}
	return append(conds, c)
}

// sameConditions compares two condition slices for equivalence,
// ignoring LastTransitionTime (which changes only on status flips).
func sameConditions(a, b []metav1.Condition) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Type != b[i].Type ||
			a[i].Status != b[i].Status ||
			a[i].Reason != b[i].Reason ||
			a[i].Message != b[i].Message ||
			a[i].ObservedGeneration != b[i].ObservedGeneration {
			return false
		}
	}
	return true
}

// EffectiveConsoleMode resolves a GameTemplate's console mode, applying
// the default when ConsoleMode is unset:
//   - if RCON is configured with a non-"none" protocol → "rcon"
//   - otherwise → "none"
//
// Exported so the API service can consume the same defaulting rule when
// it decides which console WebSocket to expose for a given template.
func EffectiveConsoleMode(tmpl *gameplanev1alpha1.GameTemplate) string {
	if tmpl == nil {
		return "none"
	}
	if tmpl.Spec.ConsoleMode != "" {
		return tmpl.Spec.ConsoleMode
	}
	if tmpl.Spec.RCON != nil && tmpl.Spec.RCON.Protocol != "" && tmpl.Spec.RCON.Protocol != "none" {
		if tmpl.Spec.RCON.Protocol == "cli" {
			return "pty"
		}
		return "rcon"
	}
	return "none"
}

// enqueueTemplateForServer maps a GameServer change to a reconcile on
// the GameTemplate it references, so the template's InUseCount is kept
// up to date. Only a change that can move the count does so: a server that
// appears, goes away or names another template. Every other update, such as
// an agent heartbeat in the status, is dropped.
func enqueueTemplateForServer() handler.EventHandler {
	add := func(q workqueue.TypedRateLimitingInterface[reconcile.Request], objs ...client.Object) {
		for _, obj := range objs {
			if gs, ok := obj.(*gameplanev1alpha1.GameServer); ok && gs.Spec.TemplateRef.Name != "" {
				q.Add(reconcile.Request{NamespacedName: types.NamespacedName{Name: gs.Spec.TemplateRef.Name}})
			}
		}
	}
	return handler.Funcs{
		CreateFunc: func(_ context.Context, e event.CreateEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
			add(q, e.Object)
		},
		UpdateFunc: func(_ context.Context, e event.UpdateEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
			if templateRefName(e.ObjectOld) != templateRefName(e.ObjectNew) {
				add(q, e.ObjectOld, e.ObjectNew)
			}
		},
		DeleteFunc: func(_ context.Context, e event.DeleteEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
			add(q, e.Object)
		},
	}
}

func templateRefName(obj client.Object) string {
	if gs, ok := obj.(*gameplanev1alpha1.GameServer); ok {
		return gs.Spec.TemplateRef.Name
	}
	return ""
}

// templateHasRCON reports whether the game actually exposes an RCON
// console the agent can dial. Mirrors EffectiveConsoleMode's defaulting:
// an absent RCON block or protocol "none" means no console port exists.
func templateHasRCON(tmpl *gameplanev1alpha1.GameTemplate) bool {
	return tmpl != nil && tmpl.Spec.RCON != nil &&
		tmpl.Spec.RCON.Protocol != "" && tmpl.Spec.RCON.Protocol != "none"
}

// rconProtocol returns the wire protocol the agent should speak when
// dialing RCON, defaulting to "source" for back-compat with templates
// that predate this field (mirrors RCONSpec.Protocol's own kubebuilder
// default). The agent ignores this value entirely when RCON is disabled.
func rconProtocol(tmpl *gameplanev1alpha1.GameTemplate) string {
	if tmpl != nil && tmpl.Spec.RCON != nil && tmpl.Spec.RCON.Protocol != "" {
		return tmpl.Spec.RCON.Protocol
	}
	return "source"
}
