package access

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"
)

// The API stamps pins only after checking live UIDs. Controllers verify them
// again before use, including each execution of a long-lived schedule.
const (
	RecoveryServerUID      = kube.RecoveryServerUID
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
	return kube.ChildServerUID(kind, obj)
}

// RecoveryBinding resolves the live UID and loads the caller's current grants.
func (rt Runtime) RecoveryBinding(ctx context.Context, actor int64, cl, ns, name, uid string) (Binding, error) {
	s, err := rt.Resolve(ctx, cl, ns, name)
	if err != nil {
		return Binding{}, fmt.Errorf("resolve recovery server: %w", err)
	}
	if uid != "" && s.Target.UID != uid {
		return Binding{}, errors.New("unavailable server identity")
	}
	snap, err := Load(ctx, rt.Store, actor, s.Target)
	if err != nil {
		return Binding{}, fmt.Errorf("load recovery grants: %w", err)
	}
	return Binding{Server: s, Snapshot: snap}, nil
}

// ChildBinding verifies the source/destination of an existing child record.
func (rt Runtime) ChildBinding(ctx context.Context, actor int64, cl, ns, kind string, obj *unstructured.Unstructured) (Binding, error) {
	if rt.Store == nil || rt.Registry == nil || obj == nil || obj.GetUID() == "" || obj.GetNamespace() != ns {
		return Binding{}, errors.New("invalid child identity")
	}
	name, _, _ := unstructured.NestedString(obj.Object, "spec", "serverRef", "name")
	if name == "" {
		return Binding{}, errors.New("missing recovery server")
	}
	uid := ChildServerUID(kind, obj)
	if uid == "" && kind == "restores" && obj.GetAnnotations()[RecoverySourceUID] != "" && obj.GetAnnotations()[RecoveryBackupUID] != "" {
		// CSI recovers into a new name. Only an absent destination can
		// fall back to the source. Conflicting or malformed pins fail closed.
		_, pin, pinErr := unstructured.NestedString(obj.Object, "metadata", "annotations", RecoveryServerUID)
		_, plan, planErr := unstructured.NestedString(obj.Object, "status", "recoveryPlan", "targetUID")
		backupName, _, _ := unstructured.NestedString(obj.Object, "spec", "backupRef", "name")
		if pin || pinErr != nil || plan || planErr != nil || backupName == "" {
			return Binding{}, errors.New("unverified recovery destination")
		}
		client, ok := rt.Registry.Get(cl)
		if !ok || client == nil || client.Dynamic == nil {
			return Binding{}, errors.New("unknown registration")
		}
		backup, err := client.Dynamic.Resource(kube.GVRs["backups"]).Namespace(ns).Get(ctx, backupName, metav1.GetOptions{})
		if err != nil {
			return Binding{}, fmt.Errorf("resolve CSI recovery backup: %w", err)
		}
		if backup == nil {
			return Binding{}, errors.New("missing CSI recovery backup")
		}
		strategy, _, _ := unstructured.NestedString(backup.Object, "spec", "strategy")
		if strategy != "volume-snapshot" || backup.GetName() != backupName || backup.GetDeletionTimestamp() != nil ||
			string(backup.GetUID()) != obj.GetAnnotations()[RecoveryBackupUID] || ChildServerUID("backups", backup) != obj.GetAnnotations()[RecoverySourceUID] {
			return Binding{}, errors.New("unverified recovery source")
		}
		return rt.ChildBinding(ctx, actor, cl, ns, "backups", backup)
	}
	if uid == "" {
		return Binding{}, errors.New("unverified child server")
	}
	return rt.RecoveryBinding(ctx, actor, cl, ns, name, uid)
}

// FailedRestoreSnapshot permits only a historical fleet row for a deleted
// destination. A direct grant on the old UID cannot survive its deletion.
// Recheck fleet grants and Blocks without manufacturing a live binding or
// persisting template suspensions based on the missing server.
func (rt Runtime) FailedRestoreSnapshot(ctx context.Context, actor int64, cl, ns string, obj *unstructured.Unstructured) (Snapshot, bool) {
	caller := auth.UserFromContext(ctx)
	if rt.Registry == nil || rt.Store == nil || actor <= 0 || caller == nil || caller.ID != actor ||
		obj == nil || obj.GetNamespace() != ns || ns == "*" || obj.GetUID() == "" {
		return Snapshot{}, false
	}
	phase, _, _ := unstructured.NestedString(obj.Object, "status", "phase")
	name, _, _ := unstructured.NestedString(obj.Object, "spec", "serverRef", "name")
	uid := ChildServerUID("restores", obj)
	if phase != "Failed" || len(validation.IsDNS1123Subdomain(name)) != 0 || uid == "" {
		return Snapshot{}, false
	}
	id, err := rt.Registry.ResolveWorkloadScope(ctx, cl, ns)
	if err != nil {
		return Snapshot{}, false
	}
	k, ok := rt.Registry.Get(cl)
	if !ok || k == nil || k.Dynamic == nil {
		return Snapshot{}, false
	}
	if _, err := k.GetServer(ctx, ns, name); !apierrors.IsNotFound(err) {
		return Snapshot{}, false
	}
	current, err := rt.Registry.ResolveWorkloadScope(ctx, cl, ns)
	live, ok := rt.Registry.Get(cl)
	if err != nil || current != id || !ok || live != k {
		return Snapshot{}, false
	}
	t := Target{Cluster: cl, RegistrationUID: id.RegistrationUID, Namespace: ns, NamespaceUID: id.NamespaceUID, Name: name, UID: uid}
	snap, err := readSnapshot(ctx, rt.Store, actor, t)
	if err != nil || !snap.HasFleet("backups:read") || (!snap.HasFleet("servers:read") && !snap.HasFleet("servers:inventory")) {
		return Snapshot{}, false
	}
	b := Binding{Server: Server{Target: t}, Snapshot: snap}
	op := sa.Operation{Transport: "HTTP", Name: "GET /fleet/restores"}
	if RecoveryDecision(ctx, b, "restores.view", op, nil, true).Status != Permitted {
		return Snapshot{}, false
	}
	return snap, true
}

// ProvisionBinding evaluates effects of provisioning a new GameServer. Its UID
// does not exist yet. Only fleet and inherited grants apply, and a Block on a
// previous UID with the requested name must still hold for the replacement.
func (rt Runtime) ProvisionBinding(ctx context.Context, actor int64, cl, ns, name string) (Binding, error) {
	caller := auth.UserFromContext(ctx)
	if rt.Registry == nil || rt.Store == nil || caller == nil || caller.ID != actor || actor <= 0 ||
		ns == "*" || len(validation.IsDNS1123Subdomain(name)) != 0 {
		return Binding{}, db.ErrAccessConflict
	}
	id, err := rt.Registry.ResolveWorkloadScope(ctx, cl, ns)
	if err != nil {
		return Binding{}, fmt.Errorf("verify provisioning scope: %w", err)
	}
	target := Target{Cluster: cl, RegistrationUID: id.RegistrationUID, Namespace: ns, NamespaceUID: id.NamespaceUID, Name: name}
	snap, err := readPolicy(ctx, rt.Store, actor, target, policyChange{provision: true})
	if err != nil {
		return Binding{}, fmt.Errorf("read provisioning permissions: %w", err)
	}
	current, err := rt.Registry.ResolveWorkloadScope(ctx, cl, ns)
	if err != nil || current != id {
		return Binding{}, db.ErrAccessConflict
	}
	obj := &unstructured.Unstructured{Object: map[string]any{}}
	obj.SetName(name)
	obj.SetNamespace(ns)
	return Binding{Server: Server{Target: target, Object: obj}, Snapshot: snap}, nil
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
