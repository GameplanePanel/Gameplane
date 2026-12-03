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
	history, err := json.Marshal(sa.DefinitionHistory{Active: map[string]string{"control": key}, Pages: map[string]string{key[:2]: name}})
	if err != nil {
		t.Fatal(err)
	}
	gs.SetAnnotations(map[string]string{sa.HistoryAnnotation: string(history)})
	fixed := true
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: gs.GetNamespace(),
		OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(gs, gs.GroupVersionKind())}},
		Immutable: &fixed, Data: map[string]string{"departures": string(entries)}}
	c := &Client{Typed: fake.NewClientset(cm)}
	defs := map[string]string{"control": "reviewed", "pending": "unobserved"}
	markers, err := c.AccessDepartures(ctx, gs, installation, defs)
	if err != nil || markers["control"] != "departure-1" || len(defs) != 1 || defs["control"] != "reviewed" {
		t.Fatalf("effective rollout markers %v, definitions %v, err %v", markers, defs, err)
	}
	gs.SetUID("new-server")
	if _, err := c.AccessDepartures(ctx, gs, installation, defs); err == nil {
		t.Fatal("replacement accepted another server's page")
	}
	gs.SetUID("server-uid")
	fixed = false
	c = &Client{Typed: fake.NewClientset(cm)}
	if _, err := c.AccessDepartures(ctx, gs, installation, defs); err == nil {
		t.Fatal("mutable page supplied an approval witness")
	}
}
