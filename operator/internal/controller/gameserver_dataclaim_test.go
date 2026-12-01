package controller

import (
	"errors"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// TestDataClaimAdoption proves the pure adoption decision for every case of the
// DI-4 rule: new claim, already-controlled claim, unowned without annotation,
// annotation for this server, annotation for another server, foreign
// controller, and a claim being deleted.
func TestDataClaimAdoption(t *testing.T) {
	gs := &gameplanev1alpha1.GameServer{ObjectMeta: metav1.ObjectMeta{Name: "smp", Namespace: "ns", UID: types.UID("gs-uid")}}
	owner := func(name string, uid types.UID) []metav1.OwnerReference {
		return []metav1.OwnerReference{{
			APIVersion: gameplanev1alpha1.GroupVersion.String(), Kind: "GameServer",
			Name: name, UID: uid, Controller: ownerBoolPtr(true),
		}}
	}
	now := metav1.NewTime(time.Now())
	tests := []struct {
		name      string
		meta      metav1.ObjectMeta
		wantAdopt bool
		wantErr   bool
	}{
		{name: "new claim", meta: metav1.ObjectMeta{Name: "smp-data"}},
		{name: "already controlled", meta: metav1.ObjectMeta{Name: "smp-data", ResourceVersion: "1", OwnerReferences: owner("smp", "gs-uid")}},
		{name: "unowned, no annotation", meta: metav1.ObjectMeta{Name: "smp-data", ResourceVersion: "1"}, wantErr: true},
		{name: "unowned, annotation for this server", meta: metav1.ObjectMeta{Name: "smp-data", ResourceVersion: "1",
			Annotations: map[string]string{dataClaimReattachAnnotation: "smp"}}, wantAdopt: true},
		{name: "unowned, annotation for another server", meta: metav1.ObjectMeta{Name: "smp-data", ResourceVersion: "1",
			Annotations: map[string]string{dataClaimReattachAnnotation: "other"}}, wantErr: true},
		{name: "owned by same name, stale UID", meta: metav1.ObjectMeta{Name: "smp-data", ResourceVersion: "1",
			OwnerReferences: owner("smp", "old-uid"), Annotations: map[string]string{dataClaimReattachAnnotation: "smp"}}, wantErr: true},
		{name: "annotated but being deleted", meta: metav1.ObjectMeta{Name: "smp-data", ResourceVersion: "1", DeletionTimestamp: &now,
			Annotations: map[string]string{dataClaimReattachAnnotation: "smp"}}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pvc := &corev1.PersistentVolumeClaim{ObjectMeta: tt.meta}
			pvc.Namespace = "ns"
			adopt, err := dataClaimAdoption(gs, pvc)
			if (err != nil) != tt.wantErr || adopt != tt.wantAdopt {
				t.Fatalf("adopt=%v err=%v, want adopt=%v err=%v", adopt, err, tt.wantAdopt, tt.wantErr)
			}
			if err != nil && !errors.Is(err, errDataClaimNotOwned) {
				t.Errorf("err = %v, want errDataClaimNotOwned", err)
			}
		})
	}
}
