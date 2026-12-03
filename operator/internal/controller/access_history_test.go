package controller

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func TestAccessHistoryAcrossUnobservedRollback(t *testing.T) {
	r, gs, original := revisionFixture(t)
	original.UID = "installation-a"
	original.Spec.ServerAccess = &gp.TemplateServerAccess{Permissions: []gp.TemplatePermission{
		{ID: "start", Action: "power.start"}, {ID: "see", Action: "server.view"},
	}}
	during := original.DeepCopy()
	during.Spec.ServerAccess.Permissions[0].Action = "power.stop"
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
	if len(first.Active) != 2 || len(first.Pages) != 0 {
		t.Fatalf("new target history %+v", first)
	}
	changed := commit(original, during)
	returned := commit(during, original)
	key := first.Active["start"]
	page, err := r.readHistoryPage(ctx, gs, returned.Pages[key[:2]])
	if err != nil || page[key] == "" || first.Active["start"] != returned.Active["start"] || first.Active["start"] == changed.Active["start"] {
		t.Fatalf("lost first departure marker: page=%v err=%v", page, err)
	}
	untouched := first.Active["see"]
	page, err = r.readHistoryPage(ctx, gs, returned.Pages[untouched[:2]])
	if err != nil || page[untouched] != "" {
		t.Fatalf("unchanged view acquired departure: page=%v err=%v", page, err)
	}
	alias := &gp.GameServer{ObjectMeta: metav1.ObjectMeta{UID: "another"}}
	if _, err := r.readHistoryPage(ctx, alias, returned.Pages[key[:2]]); err == nil {
		t.Fatal("replacement accepted another target's history")
	}
}
