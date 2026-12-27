package controller

import (
	"context"
	"maps"
	"strconv"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func TestAccessHistoryStableHeartbeatsSkipPageIO(t *testing.T) {
	r, gs, original := revisionFixture(t)
	original.UID = "installation-a"
	original.Spec.ServerAccess = &gp.TemplateServerAccess{Permissions: []gp.TemplatePermission{
		{ID: "power", Action: "power.start"},
	}}
	current := original.DeepCopy()
	current.Spec.ServerAccess.Permissions[0].Action = "power.stop"
	if changed, err := r.recordAccessTransition(t.Context(), gs, original, current); err != nil || !changed {
		t.Fatalf("record departure: changed=%v err=%v", changed, err)
	}
	raw := gs.Annotations[sa.HistoryAnnotation]
	history, err := sa.ReadHistory(raw)
	if err != nil || len(history.Active) != 1 || len(history.Pages) != 1 {
		t.Fatalf("expected one active definition and one departure page: %+v, err=%v", history, err)
	}

	// Changing resource versions and agent status leave the definitions
	// unchanged. The annotation alone is sufficient for these observations.
	calls := 0
	guard := fake.NewClientBuilder().WithScheme(r.Scheme).WithInterceptorFuncs(interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			calls++
			return nil
		},
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
			calls++
			return nil
		},
		Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
			calls++
			return nil
		},
	}).Build()
	r.Client, r.APIReader = guard, guard
	for i := range 20 {
		beat := metav1.NewTime(time.Unix(1000+int64(i)*20, 0))
		gs.ResourceVersion = strconv.Itoa(1000 + i)
		gs.Status.Agent = &gp.AgentStatus{LastHeartbeat: &beat}
		changed, err := r.recordAccessTransition(t.Context(), gs, current, current)
		if err != nil || changed || gs.Annotations[sa.HistoryAnnotation] != raw || calls != 0 {
			t.Fatalf("heartbeat %d rewrote history or touched a page: changed=%v calls=%d err=%v", i, changed, calls, err)
		}
	}
}

func TestAccessHistoryAcrossUnobservedRollback(t *testing.T) {
	r, gs, original := revisionFixture(t)
	original.UID = "installation-a"
	original.Spec.ServerAccess = &gp.TemplateServerAccess{Permissions: []gp.TemplatePermission{
		{ID: "start", Action: "power.start"}, {ID: "see", Action: "server.view"},
	}}
	during := original.DeepCopy()
	during.Spec.ServerAccess.Permissions[0].Action = "power.stop"
	checkAccessHistoryRollback(t, r, gs, original, during, "start", "see")
}

func TestAccessHistoryInstalledQuickActionsAcrossRollback(t *testing.T) {
	r, gs, tmpl := revisionFixture(t)
	tmpl.UID = "installation-a"
	tmpl.OwnerReferences = []metav1.OwnerReference{
		*metav1.NewControllerRef(&metav1.ObjectMeta{Name: "unturned", UID: "module-a"}, gp.GroupVersion.WithKind("Module")),
	}
	tmpl.Spec.Game, tmpl.Spec.ConsoleMode = "unturned", "pty"
	tmpl.Spec.Capabilities = &gp.CapabilitiesSpec{Actions: []gp.ServerActionSpec{
		{ID: "set-day", DisplayName: "Set day", Transport: "stdin", Command: "Day"},
		{ID: "save-world", DisplayName: "Save world", Transport: "stdin", Command: "Save"},
	}}
	const changed, stable = "quick:set-day", "quick:save-world"
	defs := activeDefinitions(gs, tmpl)
	if len(defs) != 2 || defs[changed] == "" || defs[stable] == "" || defs[changed] == defs[stable] {
		t.Fatalf("expected two distinct quick actions without serverAccess, got %v", defs)
	}
	for _, tc := range []struct {
		name string
		edit func(*gp.GameTemplate)
	}{
		{"manual", func(o *gp.GameTemplate) { o.OwnerReferences = nil }},
		{"deleting", func(o *gp.GameTemplate) { now := metav1.Now(); o.DeletionTimestamp = &now }},
		{"missing template UID", func(o *gp.GameTemplate) { o.UID = "" }},
		{"passive", func(o *gp.GameTemplate) { o.OwnerReferences[0].Controller = nil }},
		{"missing owner UID", func(o *gp.GameTemplate) { o.OwnerReferences[0].UID = "" }},
		{"missing owner name", func(o *gp.GameTemplate) { o.OwnerReferences[0].Name = "" }},
		{"foreign", func(o *gp.GameTemplate) { o.OwnerReferences[0].APIVersion = "other/v1" }},
		{"wrong kind", func(o *gp.GameTemplate) { o.OwnerReferences[0].Kind = "GameServer" }},
		{"shared", func(o *gp.GameTemplate) {
			o.OwnerReferences = append(o.OwnerReferences, metav1.OwnerReference{Name: "other"})
		}},
	} {
		other := tmpl.DeepCopy()
		tc.edit(other)
		if got := activeDefinitions(gs, other); len(got) != 0 {
			t.Errorf("%s template acquired generated permissions %v", tc.name, got)
		}
	}

	declared := tmpl.DeepCopy()
	declared.Spec.ServerAccess = &gp.TemplateServerAccess{Permissions: []gp.TemplatePermission{{ID: "start", Action: "power.start"}}}
	mixed := activeDefinitions(gs, declared)
	declared.OwnerReferences = nil
	manual := activeDefinitions(gs, declared)
	if len(mixed) != 3 || len(manual) != 1 || manual["start"] == "" || mixed["start"] != manual["start"] {
		t.Fatalf("explicit permission changed with installation: installed=%v manual=%v", mixed, manual)
	}

	revision, err := r.saveTemplateSnapshot(t.Context(), gs, tmpl)
	if err != nil {
		t.Fatal(err)
	}
	pinned, err := loadTemplateSnapshot(t.Context(), r.APIReader, gs, revision)
	if err != nil || !maps.Equal(defs, activeDefinitions(gs, pinned)) {
		t.Fatalf("pinned actions differ from the catalog: %v", err)
	}
	during := tmpl.DeepCopy()
	during.Spec.Capabilities.Actions[0].Command = "Night"
	checkAccessHistoryRollback(t, r, gs, pinned, during, changed, stable)
}

func checkAccessHistoryRollback(t *testing.T, r *GameServerReconciler, gs *gp.GameServer, original, during *gp.GameTemplate, changedID, stableID string) {
	t.Helper()
	ctx := t.Context()
	commit := func(old, next *gp.GameTemplate) sa.DefinitionHistory {
		t.Helper()
		changed, err := r.recordAccessTransition(ctx, gs, old, next)
		if err != nil || !changed {
			t.Fatalf("record access transition: changed=%v err=%v", changed, err)
		}
		if err := r.Update(ctx, gs); err != nil {
			t.Fatal(err)
		}
		if err := r.Get(ctx, client.ObjectKeyFromObject(gs), gs); err != nil {
			t.Fatal(err)
		}
		h, err := sa.ReadHistory(gs.Annotations[sa.HistoryAnnotation])
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	first := commit(nil, original)
	if len(first.Active) != 2 || first.Active[changedID] == "" || first.Active[stableID] == "" || len(first.Pages) != 0 {
		t.Fatalf("new target history %+v", first)
	}
	changed := commit(original, during)
	returned := commit(during, original)
	key := first.Active[changedID]
	page, err := r.readHistoryPage(ctx, gs, returned.Pages[key[:2]], key[:2])
	if err != nil || page[key] == "" || returned.Active[changedID] != key || changed.Active[changedID] == "" || changed.Active[changedID] == key {
		t.Fatalf("lost first departure marker: page=%v err=%v", page, err)
	}
	untouched := first.Active[stableID]
	page, err = r.readHistoryPage(ctx, gs, returned.Pages[untouched[:2]], untouched[:2])
	if err != nil || page[untouched] != "" || changed.Active[stableID] != untouched || returned.Active[stableID] != untouched {
		t.Fatalf("unchanged permission acquired departure: page=%v err=%v", page, err)
	}
	alias := gs.DeepCopy()
	alias.UID = "another"
	if _, err := r.readHistoryPage(ctx, alias, returned.Pages[key[:2]], key[:2]); err == nil {
		t.Fatal("replacement accepted another target's history")
	}
	head := returned.Pages[key[:2]]
	var record corev1.ConfigMap
	if err := r.Get(ctx, client.ObjectKey{Name: head, Namespace: gs.Namespace}, &record); err != nil {
		t.Fatal(err)
	}
	record.OwnerReferences = append(record.OwnerReferences, metav1.OwnerReference{APIVersion: "v1", Kind: "Secret", UID: "another", Name: "shared"})
	if err := r.Update(ctx, &record); err != nil {
		t.Fatal(err)
	}
	if _, err := r.readHistoryPage(ctx, gs, head, key[:2]); err == nil {
		t.Fatal("accepted a shared history page")
	}
	gs.Annotations[sa.HistoryAnnotation] = ""
	if _, err := r.recordAccessTransition(ctx, gs, original, during); err == nil {
		t.Fatal("explicitly empty history reset departure evidence")
	}
}
