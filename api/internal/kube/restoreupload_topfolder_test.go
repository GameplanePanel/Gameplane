package kube

import (
	"context"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

func TestConfirmUploadRestoreTopFolderRecordsChoice(t *testing.T) {
	for _, drop := range []bool{true, false} {
		dyn := newRestoreFake(uploadRestoreObject("rs", "AwaitingConfirmation", 3))
		if err := ConfirmUploadRestoreTopFolder(context.Background(), dyn, "games", "rs", 3, drop); err != nil {
			t.Fatal(err)
		}
		got, err := GetRestore(context.Background(), dyn, "games", "rs")
		if err != nil || got == nil || got.Spec.Upload == nil || !got.Spec.Upload.Confirmed {
			t.Fatalf("drop=%v: not confirmed: %+v %v", drop, got, err)
		}
		if got.Spec.Upload.DropTopFolder == nil || *got.Spec.Upload.DropTopFolder != drop {
			t.Fatalf("drop=%v: dropTopFolder = %v", drop, got.Spec.Upload.DropTopFolder)
		}
		if got.Spec.Upload.FileName != "b.zip" || got.Spec.Upload.DeclaredBytes != 7 {
			t.Fatalf("other upload fields changed: %+v", got.Spec.Upload)
		}
	}
}

func TestConfirmUploadRestoreLeavesTopFolderChoiceUnset(t *testing.T) {
	dyn := newRestoreFake(uploadRestoreObject("rs", "AwaitingConfirmation", 3))
	if err := ConfirmUploadRestore(context.Background(), dyn, "games", "rs", 3); err != nil {
		t.Fatal(err)
	}
	got, err := GetRestore(context.Background(), dyn, "games", "rs")
	if err != nil || got == nil || got.Spec.Upload == nil || got.Spec.Upload.DropTopFolder != nil {
		t.Fatalf("dropTopFolder was set without a choice: %+v %v", got, err)
	}
}

func TestConfirmUploadRestoreTopFolderRefusedWhenNotWaiting(t *testing.T) {
	dyn := newRestoreFake(uploadRestoreObject("rs", "Receiving", 3))
	err := ConfirmUploadRestoreTopFolder(context.Background(), dyn, "games", "rs", 3, true)
	if !apierrors.IsConflict(err) {
		t.Fatalf("err=%v, want a conflict", err)
	}
	got, err := GetRestore(context.Background(), dyn, "games", "rs")
	if err != nil || got == nil || got.Spec.Upload == nil || got.Spec.Upload.Confirmed || got.Spec.Upload.DropTopFolder != nil {
		t.Fatalf("restore was changed by a refused confirm: %+v %v", got, err)
	}
}
