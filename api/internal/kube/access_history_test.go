package kube

import (
	"encoding/json"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/kubernetes/fake"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func TestEffectiveAccessHistoryRejectsStaleOrForeignEvidence(t *testing.T) {
	ctx := t.Context()
	gs := &unstructured.Unstructured{}
	gs.SetName("survival")
	gs.SetNamespace("games")
	gs.SetUID("server-uid")
	gs.SetKind("GameServer")
	gs.SetAPIVersion("gameplane.local/v1alpha1")
	const installation = "installation-uid"
	key := sa.DefinitionKey(installation, "control", "reviewed")
	entries, err := json.Marshal(map[string]string{key: "departure-1"})
	if err != nil {
		t.Fatal(err)
	}
	name := sa.HistoryPageName(string(gs.GetUID()), string(entries))
	other := sa.DefinitionKey(installation, "view", "unchanged")
	if other[:2] == key[:2] {
		t.Fatal("fixture must exercise two history shards")
	}
	history, err := json.Marshal(sa.DefinitionHistory{Active: map[string]string{"control": key, "view": other}, Pages: map[string]string{key[:2]: name}})
	if err != nil {
		t.Fatal(err)
	}
	gs.SetAnnotations(map[string]string{sa.HistoryAnnotation: string(history)})
	fixed := true
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: gs.GetNamespace(),
		OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(gs, gs.GroupVersionKind())}},
		Immutable: &fixed, Data: map[string]string{"departures": string(entries)}}
	c := &Client{Typed: fake.NewClientset(cm)}
	invalid := gs.DeepCopy()
	invalid.SetAnnotations(map[string]string{sa.HistoryAnnotation: ""})
	if _, _, err := c.AccessDepartures(ctx, invalid, installation, map[string]string{"control": "reviewed"}); err == nil {
		t.Fatal("empty history was treated as pre-cutover")
	}
	defs := map[string]string{"control": "reviewed", "pending": "unobserved"}
	markers, unknown, err := c.AccessDepartures(ctx, gs, installation, defs)
	if err != nil || len(unknown) != 0 || markers["control"] != "departure-1" || len(defs) != 1 || defs["control"] != "reviewed" {
		t.Fatalf("effective rollout markers %v, definitions %v, err %v", markers, defs, err)
	}
	misdirected, err := json.Marshal(sa.DefinitionHistory{Active: map[string]string{"control": key, "view": other}, Pages: map[string]string{key[:2]: name, other[:2]: name}})
	if err != nil {
		t.Fatal(err)
	}
	gs.SetAnnotations(map[string]string{sa.HistoryAnnotation: string(misdirected)})
	defs = map[string]string{"control": "reviewed", "view": "unchanged"}
	markers, unknown, err = c.AccessDepartures(ctx, gs, installation, defs)
	if err != nil || markers["control"] != "departure-1" || len(unknown) != 1 || !unknown["view"] || len(defs) != 1 || defs["control"] != "reviewed" {
		t.Fatalf("alias of a valid history page proved a different shard: %v %v %v %v", markers, unknown, defs, err)
	}
	gs.SetAnnotations(map[string]string{sa.HistoryAnnotation: string(history)})
	gs.SetUID("new-server")
	checkIndependent := func() {
		t.Helper()
		current := map[string]string{"control": "reviewed", "view": "unchanged"}
		_, unavailable, err := c.AccessDepartures(ctx, gs, installation, current)
		if err != nil || len(unavailable) != 1 || !unavailable["control"] || len(current) != 1 || current["view"] != "unchanged" {
			t.Fatalf("invalid page failed to isolate its dependent definition: %v %v %v", current, unavailable, err)
		}
	}
	checkIndependent()
	gs.SetUID("server-uid")
	c = &Client{}
	checkIndependent()
	ambiguous := cm.DeepCopy()
	ambiguous.OwnerReferences = append(ambiguous.OwnerReferences, metav1.OwnerReference{Kind: "GameServer", UID: "another"})
	c = &Client{Typed: fake.NewClientset(ambiguous)}
	checkIndependent()
	fixed = false
	c = &Client{Typed: fake.NewClientset(cm)}
	checkIndependent()
}
