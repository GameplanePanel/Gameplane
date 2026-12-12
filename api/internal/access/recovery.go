package access

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// The API stamps pins only after checking live UIDs. Controllers verify them
// again before use, including each execution of a long-lived schedule.
const (
	RecoveryServerUID      = "gameplane.local/access-server-uid"
	RecoveryBackupUID      = "gameplane.local/access-backup-uid"
	RecoverySourceUID      = "gameplane.local/access-source-server-uid"
	RecoveryDestinationUID = "gameplane.local/access-destination-uid"
)

// RecoveryKind maps a stored resource to its server access collection.
func RecoveryKind(resource string) string {
	switch resource {
	case "backups", "restores", "schedules":
		return resource
	case "backupschedules":
		return "schedules"
	}
	return ""
}

// ChildServerUID accepts the API admission record or previously established
// immutable controller evidence. Names and caller-set labels cannot confer access.
func ChildServerUID(kind string, obj *unstructured.Unstructured) string {
	if obj == nil {
		return ""
	}
	pin := obj.GetAnnotations()[RecoveryServerUID]
	var paths [][]string
	switch kind {
	case "backups":
		paths = [][]string{{"status", "captureManifest", "serverUID"}, {"spec", "origin", "serverUID"}}
	case "schedules":
		// The owner reference also identifies schedules created before the
		// operator started stamping the admission pin. Both must agree.
		if owner := metav1.GetControllerOf(obj); owner != nil && owner.Kind == "GameServer" {
			name, _, _ := unstructured.NestedString(obj.Object, "spec", "serverRef", "name")
			if owner.APIVersion != "gameplane.local/v1alpha1" || owner.Name != name || owner.UID == "" || pin != "" && pin != string(owner.UID) {
				return ""
			}
			pin = string(owner.UID)
		}
	case "restores":
		paths = [][]string{{"status", "recoveryPlan", "targetUID"}}
	}
	for _, path := range paths {
		uid, _, _ := unstructured.NestedString(obj.Object, path...)
		if uid != "" {
			if pin != "" && pin != uid {
				return ""
			}
			pin = uid
		}
	}
	return pin
}

// RecoveryBinding resolves the live UID and loads the caller's current grants.
func (rt Runtime) RecoveryBinding(ctx context.Context, actor int64, cl, ns, name, uid string) (Binding, error) {
	s, err := rt.Resolve(ctx, cl, ns, name)
	if err != nil || uid != "" && s.Target.UID != uid {
		return Binding{}, errors.New("unavailable server identity")
	}
	snap, err := Load(ctx, rt.Store, actor, s.Target)
	return Binding{Server: s, Snapshot: snap}, err
}

// ChildBinding verifies the source/destination of an existing child record.
func (rt Runtime) ChildBinding(ctx context.Context, actor int64, cl, ns, kind string, obj *unstructured.Unstructured) (Binding, error) {
	if obj == nil || obj.GetUID() == "" || obj.GetNamespace() != ns {
		return Binding{}, errors.New("invalid child identity")
	}
	name, _, _ := unstructured.NestedString(obj.Object, "spec", "serverRef", "name")
	uid := ChildServerUID(kind, obj)
	if uid == "" && kind == "restores" && obj.GetAnnotations()[RecoverySourceUID] != "" && obj.GetAnnotations()[RecoveryBackupUID] != "" {
		// CSI recovers into a new name. Its Restore is attached to its verified source.
		backupName, _, _ := unstructured.NestedString(obj.Object, "spec", "backupRef", "name")
		client, ok := rt.Registry.Get(cl)
		if !ok {
			return Binding{}, errors.New("unknown registration")
		}
		backup, err := client.Dynamic.Resource(kube.GVRs["backups"]).Namespace(ns).Get(ctx, backupName, metav1.GetOptions{})
		if err != nil || string(backup.GetUID()) != obj.GetAnnotations()[RecoveryBackupUID] || ChildServerUID("backups", backup) != obj.GetAnnotations()[RecoverySourceUID] {
			return Binding{}, errors.New("unverified recovery source")
		}
		return rt.ChildBinding(ctx, actor, cl, ns, "backups", backup)
	}
	if uid == "" {
		return Binding{}, errors.New("unverified child server")
	}
	return rt.RecoveryBinding(ctx, actor, cl, ns, name, uid)
}

// CanViewFailedRestore permits only a historical fleet row for a deleted
// destination. A direct grant on the old UID cannot survive its deletion.
// Recheck fleet grants and Blocks without manufacturing a live binding or
// persisting template suspensions based on the missing server.
func (rt Runtime) CanViewFailedRestore(ctx context.Context, actor int64, cl, ns string, obj *unstructured.Unstructured) bool {
	if obj == nil || obj.GetNamespace() != ns || obj.GetUID() == "" {
		return false
	}
	phase, _, _ := unstructured.NestedString(obj.Object, "status", "phase")
	name, _, _ := unstructured.NestedString(obj.Object, "spec", "serverRef", "name")
	uid := ChildServerUID("restores", obj)
	if phase != "Failed" || name == "" || uid == "" {
		return false
	}
	id, err := rt.Registry.ResolveWorkloadScope(ctx, cl, ns)
	if err != nil {
		return false
	}
	k, ok := rt.Registry.Get(cl)
	if !ok {
		return false
	}
	if _, err := k.GetServer(ctx, ns, name); !apierrors.IsNotFound(err) {
		return false
	}
	current, err := rt.Registry.ResolveWorkloadScope(ctx, cl, ns)
	if err != nil || current != id {
		return false
	}
	t := Target{Cluster: cl, RegistrationUID: id.RegistrationUID, Namespace: ns, NamespaceUID: id.NamespaceUID, Name: name, UID: uid}
	snap, err := readSnapshot(ctx, rt.Store, actor, t)
	if err != nil || !snap.HasFleet("backups:read") || (!snap.HasFleet("servers:read") && !snap.HasFleet("servers:inventory")) {
		return false
	}
	b := Binding{Server: Server{Target: t}, Snapshot: snap}
	op := sa.Operation{Transport: "HTTP", Name: "GET /fleet/restores"}
	return RecoveryDecision(ctx, b, "restores.view", op, nil, true).Status == Permitted
}

// RecoveryDecision enforces static post-Block dependencies plus the inspected
// operation's actual job effects. Other-UID and destination checks are performed
// by the adapter resolving the resources in that operation.
func RecoveryDecision(ctx context.Context, b Binding, action string, op sa.Operation, job *unstructured.Unstructured, verified bool) Decision {
	g := b.Server.Gates(ctx)
	base := g.Resolve
	g.Resolve = func(req Request, a sa.Action) ([]Request, bool) {
		switch a.Check {
		case "verified-resource-uid", "archive-capable-source", "bind-staging-to-destination", "restore-uid-generation-source-and-destination", "unused-name-and-provisioning":
			return nil, verified
		case "strategy-destination-and-power-effects", "resulting-job-effects", "both-server-uids-destination-and-job-effects":
			if !verified || job == nil {
				return nil, false
			}
			var effects []Request
			add := func(id string) { effects = append(effects, Request{Action: id, Operation: Projection(id)}) }
			if req.Action == "backups.create" {
				policy, _, _ := unstructured.NestedString(job.Object, "spec", "powerPolicy")
				if policy == "stop-copy-restart" {
					add("power.stop")
					add("power.start")
				}
			} else {
				add("backups.create")
				retention, _, _ := unstructured.NestedMap(job.Object, "spec", "retention")
				cp, _, _ := unstructured.NestedString(job.Object, "spec", "concurrencyPolicy")
				if len(retention) > 0 || cp == "Replace" {
					add("backups.delete")
				}
			}
			return effects, true
		default:
			return base(req, a)
		}
	}
	return b.Snapshot.Decide(Request{Action: action, Operation: op}, g)
}

// ScheduleChanges names every authorization needed by the persisted diff.
func ScheduleChanges(before, after map[string]any) ([]string, bool) {
	known := []string{"serverRef", "repoRef", "strategy", "volumeSnapshotClassName", "powerPolicy", "volumePolicy", "quiesce", "schedule", "suspend", "retention", "concurrencyPolicy", "startingDeadlineSeconds"}
	var ids []string
	add := func(id string) {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	normalize := func(in map[string]any) map[string]any {
		out := maps.Clone(in)
		if out == nil {
			out = map[string]any{}
		}
		for key, v := range map[string]any{"strategy": "restic-snapshot", "powerPolicy": "preserve", "volumePolicy": "primary-only", "concurrencyPolicy": "Forbid", "suspend": false, "quiesce": true} {
			if _, ok := out[key]; !ok {
				out[key] = v
			}
		}
		return out
	}
	if before == nil {
		add("schedules.create")
	}
	old, next := normalize(before), normalize(after)
	for k := range after {
		if !slices.Contains(known, k) {
			return nil, false
		}
	}
	for k := range before {
		if !slices.Contains(known, k) {
			return nil, false
		}
	}
	for _, field := range known {
		if reflect.DeepEqual(old[field], next[field]) {
			continue
		}
		switch field {
		case "retention":
			add("schedules.retention")
		case "concurrencyPolicy":
			if old[field] == "Replace" || next[field] == "Replace" {
				add("schedules.retention")
			} else if before != nil {
				add("schedules.edit")
			}
		case "serverRef", "repoRef", "strategy":
			if before != nil {
				add("schedules.retarget")
			}
		case "suspend":
			if before != nil {
				if next[field] == true {
					add("schedules.pause")
				} else {
					add("schedules.resume")
				}
			}
		default:
			if before != nil {
				add("schedules.edit")
			}
		}
	}
	return ids, true
}
