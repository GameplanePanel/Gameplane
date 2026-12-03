package controller

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func TestGameServerBackupWatch(t *testing.T) {
	manual := &gameplanev1alpha1.Backup{
		ObjectMeta: metav1.ObjectMeta{Name: "backup", Namespace: "games"},
		Spec:       gameplanev1alpha1.BackupSpec{ServerRef: gameplanev1alpha1.LocalObjectRef{Name: "world"}},
	}
	scheduled := manual.DeepCopy()
	schedule := &gameplanev1alpha1.BackupSchedule{ObjectMeta: metav1.ObjectMeta{Name: "nightly", UID: "schedule-uid"}}
	scheduled.OwnerReferences = []metav1.OwnerReference{*metav1.NewControllerRef(schedule, gameplanev1alpha1.GroupVersion.WithKind("BackupSchedule"))}
	modpack := manual.DeepCopy()
	modpack.Labels = map[string]string{modpackBackupLabel: "true"}
	watch := gameServerBackupEvents()
	want := client.ObjectKey{Namespace: "games", Name: "world"}
	for _, backup := range []*gameplanev1alpha1.Backup{manual, scheduled, modpack} {
		requests := mapBackupToGameServer(t.Context(), backup)
		if !watch.Delete(event.DeleteEvent{Object: backup}) || len(requests) != 1 || requests[0].NamespacedName != want {
			t.Fatalf("backup deletion did not enqueue %s: %v (owners %v)", want, requests, backup.OwnerReferences)
		}
		if got := watch.Update(event.UpdateEvent{ObjectOld: backup, ObjectNew: backup}); got != (backup == modpack) {
			t.Fatalf("ordinary backup update enqueued=%t for labels %v", got, backup.Labels)
		}
	}
	if !watch.Update(event.UpdateEvent{ObjectOld: modpack, ObjectNew: manual}) || !watch.Update(event.UpdateEvent{ObjectOld: manual, ObjectNew: modpack}) {
		t.Fatal("adding or removing the modpack label must wake the server")
	}
}
