package controller

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// With DNS turned off, a status.dns and DNSPublished condition left from a
// time DNS was on are cleared; other conditions stay (spec 046 walk, 3.1).
func TestReconcileDNSRecordSetClearsStatusWhenDNSOff(t *testing.T) {
	r := &GameServerReconciler{}
	gs := &gameplanev1alpha1.GameServer{}
	gs.Status.DNS = &gameplanev1alpha1.GameServerDNSStatus{Reason: "Not published: public port unknown"}
	gs.Status.Conditions = []metav1.Condition{
		{Type: gameplanev1alpha1.GameServerConditionDNSPublished, Status: metav1.ConditionFalse, Reason: "Pending"},
		{Type: "Ready", Status: metav1.ConditionTrue, Reason: "Running"},
	}
	if err := r.reconcileDNSRecordSet(t.Context(), gs, nil, nil); err != nil {
		t.Fatalf("reconcileDNSRecordSet: %v", err)
	}
	if gs.Status.DNS != nil {
		t.Fatalf("status.dns = %+v, want nil with DNS off", gs.Status.DNS)
	}
	if len(gs.Status.Conditions) != 1 || gs.Status.Conditions[0].Type != "Ready" {
		t.Fatalf("conditions = %+v, want only Ready", gs.Status.Conditions)
	}
}
