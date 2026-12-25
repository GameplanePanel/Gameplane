package controller

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// Only an archive with a Gameplane manifest is copied with its absolute links.
func TestUploadCopyPodAbsoluteLinks(t *testing.T) {
	target := uploadTarget{
		gs:      &gameplanev1alpha1.GameServer{ObjectMeta: metav1.ObjectMeta{Name: "smp", Namespace: "games"}},
		tmpl:    secBackupTemplate(nil),
		volumes: []uploadVolume{{LogicalName: uploadPrimaryLogicalName, ClaimName: "data-smp-0"}},
	}
	r := RestoreReconciler{AgentImage: "agent:test"}
	for kind, want := range map[string]bool{"gameplane": true, "plain": false} {
		pod := r.buildUploadCopyPod(topFolderRestore(kind, "", nil), "copy", target, kind, nil, nil)
		got, ok := copyPodEnv(pod, "ARCHIVE_COPY_ABSOLUTE_LINKS")
		if ok != want || (want && got != "true") {
			t.Errorf("%s: ARCHIVE_COPY_ABSOLUTE_LINKS = %q (set %v), want set %v", kind, got, ok, want)
		}
	}
}
