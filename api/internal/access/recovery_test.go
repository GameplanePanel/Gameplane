package access

import (
	"slices"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestScheduleCombinedChangesAndJobEffects(t *testing.T) {
	before := map[string]any{"strategy": "volume-snapshot", "serverRef": map[string]any{"name": "one"}, "schedule": "0 1 * * *", "suspend": true}
	after := map[string]any{"strategy": "volume-snapshot", "serverRef": map[string]any{"name": "two"}, "schedule": "0 2 * * *", "suspend": false, "retention": map[string]any{"keepLast": int64(3)}}
	changes, ok := ScheduleChanges(before, after)
	if !ok || !slices.Equal(changes, []string{"schedules.retarget", "schedules.edit", "schedules.resume", "schedules.retention"}) {
		t.Fatal(changes, ok)
	}
	s := Snapshot{enabled: true, Target: target("one"), UserID: 3, PrimaryAdmin: true}
	b := Binding{Snapshot: s, Server: Server{Target: s.Target}}
	job := &unstructured.Unstructured{Object: map[string]any{"spec": after}}
	ctx := auth.WithUser(t.Context(), &auth.User{ID: 3})
	op := sa.Operation{Transport: "HTTP", Name: "PUT /schedules/{name}"}
	if d := RecoveryDecision(ctx, b, "schedules.resume", op, job, true); d.Status != Permitted {
		t.Fatal(d)
	}
	b.Snapshot.blocks = []block{{action: "backups.delete"}}
	if d := RecoveryDecision(ctx, b, "schedules.resume", op, job, true); d.Status != Denied {
		t.Fatalf("pruning bypassed Block: %+v", d)
	}
	if d := RecoveryDecision(ctx, b, "schedules.pause", op, job, true); d.Status != Permitted {
		t.Fatal(d)
	}
	after["powerPolicy"] = "stop-copy-restart"
	delete(after, "retention")
	b.Snapshot.blocks = []block{{action: "power.start"}}
	if d := RecoveryDecision(ctx, b, "schedules.resume", op, job, true); d.Status != Denied {
		t.Fatal(d)
	}
}

func TestChildAdmissionEvidenceMustAgree(t *testing.T) {
	o := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"origin": map[string]any{"serverUID": "old"}}}}
	if ChildServerUID("backups", o) != "old" {
		t.Fatal("missing scheduled origin")
	}
	o.SetAnnotations(map[string]string{RecoveryServerUID: "replacement"})
	if ChildServerUID("backups", o) != "" {
		t.Fatal("conflicting UIDs accepted")
	}
}
