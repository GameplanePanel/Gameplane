package handlers

import (
	"context"
	"encoding/json"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/robfig/cron/v3"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	kubejson "k8s.io/apimachinery/pkg/util/json"
	"k8s.io/apimachinery/pkg/util/validation"
)

// Apply the CRD shape and the operator's cluster-timezone cron dialect.
// In particular, field count alone accepts impossible times.
var inlineSchedule = regexp.MustCompile(`^\S+\s+\S+\s+\S+\s+\S+\s+\S+(\s+\S+)?$`)

func pauseOnly(actions []string) bool {
	return len(actions) == 1 && actions[0] == "schedules.pause"
}

func validBackupSchedule(expr string) bool {
	if len(expr) < 9 || strings.Contains(expr, "=") || !inlineSchedule.MatchString(expr) {
		return false
	}
	_, err := cron.NewParser(cron.SecondOptional | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow).Parse(expr)
	return err == nil
}

func validInlinePolicy(policy map[string]any) bool {
	expression, _ := policy["schedule"].(string)
	ref, _ := policy["repoRef"].(map[string]any)
	name, _ := ref["name"].(string)
	key, _ := ref["key"].(string)
	if !validBackupSchedule(expression) || len(ref) != 2 || len(validation.IsDNS1123Subdomain(name)) != 0 || len(validation.IsConfigMapKey(key)) != 0 {
		return false
	}
	for field, v := range policy {
		switch field {
		case "schedule", "repoRef":
		case "powerPolicy":
			if v != "preserve" && v != "stop-copy-restart" {
				return false
			}
		case "volumePolicy":
			if v != "primary-only" && v != "all-data" {
				return false
			}
		case "suspend":
			if _, ok := v.(bool); !ok {
				return false
			}
		case "retention":
			if !validBackupRetention(v) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func validBackupRetention(v any) bool {
	limits, ok := v.(map[string]any)
	if !ok {
		return false
	}
	for name, value := range limits {
		switch name {
		case "keepLast", "keepHourly", "keepDaily", "keepWeekly", "keepMonthly", "keepYearly":
		default:
			return false
		}
		if n, ok := value.(int64); !ok || n < 0 || n > math.MaxInt32 {
			return false
		}
	}
	return true
}

func inlinePolicy(obj *unstructured.Unstructured) (map[string]any, bool) {
	if obj == nil {
		return nil, true
	}
	v, _, err := unstructured.NestedFieldNoCopy(obj.Object, "spec", "backupPolicy")
	if err != nil {
		return nil, false
	}
	if v == nil {
		return nil, true
	}
	policy, ok := v.(map[string]any)
	return policy, ok
}

// Policy changes materialize an owned BackupSchedule. Check all effects on
// the server at this placement. On create, the source and the future owner
// cannot contribute authority to the provisioner's placement grants.
func admitInlinePolicy(ctx context.Context, k *kube.Client, cl, ns, name string, desired, live *unstructured.Unstructured) bool {
	if desired == nil {
		return false
	}
	old, readable := inlinePolicy(live)
	next, ok := inlinePolicy(desired)
	if !ok || !readable {
		return false
	}
	if old == nil && next == nil {
		return true
	}
	pinned, ok := pinPanelWorkload(ctx, k, cl)
	if !ok || name == "" || desired.GetName() != name || desired.GetNamespace() != "" && desired.GetNamespace() != ns {
		return false
	}
	rt := access.RuntimeFrom(ctx)
	actor := auth.UserFromContext(ctx)
	var b access.Binding
	if live == nil {
		var err error
		b, err = rt.ProvisionBinding(ctx, actor.ID, cl, ns, name)
		if err != nil {
			return false
		}
	} else {
		b, ok = referenceOwner(ctx, k, cl, ns, live)
		if !ok || b.Server.Target.Name != name {
			return false
		}
		if reflect.DeepEqual(old, next) {
			return pinned.Current(rt.Registry, cl)
		}
		if !canEditInlinePolicy(b) {
			return false
		}
	}
	d, pin := inlinePolicyDecision(ctx, k, b, old, next, access.Request{})
	if !pinned.Current(rt.Registry, cl) || d.Status != access.Permitted {
		return false
	}
	if old != nil && next != nil {
		// A pause does not reauthorize a recipient. Keep even an invalid
		// pin in place so a later resume cannot silently adopt a new UID.
		if changes, valid := access.ScheduleChanges(old, next); valid && pauseOnly(changes) {
			return true
		}
	}
	annotations := desired.GetAnnotations()
	delete(annotations, access.RecoveryDestinationUID)
	desired.SetAnnotations(annotations)
	stampRecovery(desired, access.RecoveryDestinationUID, pin)
	return true
}

func canEditInlinePolicy(b access.Binding) bool {
	return b.Snapshot.FullBaselineRead() && b.Snapshot.HasFleet("servers:write")
}

func previewInlinePolicy(ctx context.Context, b access.Binding, rq access.Request, value map[string]any, child *previewResource) access.Decision {
	unavailable := access.Decision{Request: rq, Status: access.Unavailable}
	rt := access.RuntimeFrom(ctx)
	policy, present := value["backupPolicy"]
	if !accessRuntimeReady(rt) || !present || len(value) != 1 || child != nil || rq.Action == "" || !canEditInlinePolicy(b) {
		return unavailable
	}
	k, ok := rt.Registry.Get(b.Server.Target.Cluster)
	if !ok || !workloadClientReady(k) || b.Server.Object == nil || !isPanelSession(ctx) || b.Snapshot.UserID != auth.UserFromContext(ctx).ID {
		return unavailable
	}
	old, ok := inlinePolicy(b.Server.Object)
	if !ok {
		return unavailable
	}
	var next map[string]any
	raw, err := json.Marshal(policy)
	if err != nil || kubejson.Unmarshal(raw, &next) != nil {
		return unavailable
	}
	d, _ := inlinePolicyDecision(ctx, k, b, old, next, rq)
	return d
}

func inlinePolicyDecision(ctx context.Context, k *kube.Client, b access.Binding, old, next map[string]any, rq access.Request) (access.Decision, string) {
	unavailable := access.Decision{Request: rq, Status: access.Unavailable}
	var ids []string
	if next == nil {
		if old == nil {
			return unavailable, ""
		}
		ids = []string{"schedules.delete"}
	} else {
		var ok bool
		ids, ok = access.ScheduleChanges(old, next)
		if !ok || len(ids) == 0 || (!pauseOnly(ids) && !validInlinePolicy(next)) {
			return unavailable, ""
		}
	}
	if rq.Action == "" {
		rq = access.Request{Action: ids[0], Operation: access.Projection(ids[0])}
	} else if !slices.Contains(ids, rq.Action) || rq.Operation != access.Projection(rq.Action) {
		return unavailable, ""
	}
	job := &unstructured.Unstructured{Object: map[string]any{"spec": next}}
	d := access.RecoveryDecision(ctx, b, rq.Action, rq.Operation, job, true)
	for _, id := range ids {
		if id == rq.Action {
			continue
		}
		other := access.RecoveryDecision(ctx, b, id, access.Projection(id), job, true)
		d.Needed = append(d.Needed, other)
		if other.Status != access.Permitted {
			d.Status = access.Denied
			d.Missing = append(d.Missing, id)
		}
	}
	if d.Status != access.Permitted || next == nil {
		return d, ""
	}
	var previous, pin string
	if old != nil {
		previous = strAt(b.Server.Object, "spec", "backupPolicy", "repoRef", "name")
		pin = b.Server.Object.GetAnnotations()[access.RecoveryDestinationUID]
	}
	if pauseOnly(ids) {
		return d, pin
	}
	uid, ok := approvedScheduleRepository(ctx, k, b, job, previous, b.Server.Object)
	if !ok {
		return unavailable, ""
	}
	return d, uid
}
