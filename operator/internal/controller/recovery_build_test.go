package controller

import (
	"testing"

	v1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestRecoveryBuildReaderMountsOnlyPrimaryReadOnly(t *testing.T) {
	volumes := []v1.BackupVolumeCoverage{
		{LogicalName: "extra", Included: true, ClaimName: "extra", SnapshotRoot: "/volumes/extra"},
		{LogicalName: "primary", Included: true, ClaimName: "game-data", SnapshotRoot: "/volumes/primary"},
	}
	b := &v1.Backup{Spec: v1.BackupSpec{RepoRef: &v1.SecretKeySelector{Name: "repo"}}}
	b.Spec.VolumePolicy = "all-data"
	b.Status.CaptureManifest = &v1.BackupCaptureManifest{Volumes: volumes}
	rs := &v1.Restore{}
	rs.Status.RecoveryPlan = &v1.RestoreRecoveryPlan{Volumes: volumes}
	tmpl := &v1.GameTemplate{}
	const image = "registry.example/gameplane/agent:fixture"
	pods := []corev1.PodSpec{
		(&BackupReconciler{AgentImage: image, AgentImagePullPolicy: corev1.PullNever}).buildBackupPodSpec(b, tmpl),
		(&RestoreReconciler{AgentImage: image, AgentImagePullPolicy: corev1.PullNever}).buildRestorePodSpec(rs, b, tmpl),
	}
	for _, pod := range pods {
		c := pod.InitContainers[len(pod.InitContainers)-1]
		if c.Name != recoveryBuildContainer || c.Image != image || c.ImagePullPolicy != corev1.PullNever ||
			len(c.Env) != 0 || len(c.EnvFrom) != 0 || len(c.VolumeMounts) != 1 || pod.AutomountServiceAccountToken == nil || *pod.AutomountServiceAccountToken {
			t.Fatalf("unexpected installed-build reader: %#v", c)
		}
		mount := c.VolumeMounts[0]
		if mount.Name != "root-1" || mount.MountPath != "/volumes/primary" || !mount.ReadOnly {
			t.Fatalf("reader mounts %#v", mount)
		}
	}
}

func TestPinBackupGameBuildAcrossReplacement(t *testing.T) {
	b := &v1.Backup{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{}},
		Status: v1.BackupStatus{CaptureManifest: &v1.BackupCaptureManifest{Runtime: &v1.RecoveryRuntimeIdentity{Image: "wrapper"}}}}
	pod := &corev1.Pod{Spec: corev1.PodSpec{InitContainers: []corev1.Container{{Name: recoveryBuildContainer}}}}
	if _, err := pinBackupGameBuild(b, pod); err == nil {
		t.Fatal("ready worker without its declared init result accepted")
	}
	end := &corev1.ContainerStateTerminated{Message: "v1 marker:build-A\n"}
	pod.Status.InitContainerStatuses = []corev1.ContainerStatus{{Name: recoveryBuildContainer, State: corev1.ContainerState{Terminated: end}}}
	changed, err := pinBackupGameBuild(b, pod)
	if err != nil || !changed || b.Status.CaptureManifest.Runtime.GameBuild != "marker:build-A" || b.Status.CaptureManifest.Runtime.Image != "wrapper" {
		t.Fatalf("first observation changed=%v, err=%v, runtime=%+v", changed, err, b.Status.CaptureManifest.Runtime)
	}
	b.Annotations[backupAuthorizedWorkerAnnotation] = "first-pod"
	if changed, err := pinBackupGameBuild(b, pod); changed || err != nil {
		t.Fatalf("unchanged worker evidence: changed=%v err=%v", changed, err)
	}
	for _, report := range []string{"v1 marker:build-B\n", "v1\n", "v1 marker:A\nmarker:B", "truncated"} {
		end.Message = report
		if _, err := pinBackupGameBuild(b, pod); err == nil || b.Status.CaptureManifest.Runtime.GameBuild != "marker:build-A" {
			t.Fatalf("replacement report %q accepted or rewrote capture", report)
		}
	}
	b.Status.CaptureManifest.Runtime = nil
	if changed, err := pinBackupGameBuild(b, &corev1.Pod{}); changed || err != nil {
		t.Fatalf("legacy worker: changed=%v err=%v", changed, err)
	}
	end.Message = "v1 steam:2394010:12345678\n"
	if _, err := pinBackupGameBuild(b, pod); err == nil || b.Status.CaptureManifest.Runtime != nil {
		t.Fatal("a previously authorized unknown build was rewritten")
	}
	end.Message = "v1 unavailable\n"
	if _, err := recoveryWorkerBuild(pod); err == nil {
		t.Fatal("accepted capture-only unreadable result without a capture reader")
	}
	pod.Spec.InitContainers[0].Args = []string{"recovery-build", "--capture-termination-log", "/volumes/primary"}
	if got, err := recoveryWorkerBuild(pod); got != "" || err != nil {
		t.Fatalf("capture with damaged metadata got %q, %v", got, err)
	}
}
