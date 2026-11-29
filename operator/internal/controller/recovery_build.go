package controller

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	v1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
)

const recoveryBuildContainer = "recovery-build"

// An init container reports the installed build before a Restic worker can be
// Ready. Its only mount is the primary PVC, read-only even on a restore Job.
func addRecoveryBuildReader(spec *corev1.PodSpec, image string, policy corev1.PullPolicy, capture bool) {
	if image == "" {
		return
	}
	worker := &spec.Containers[0]
	for _, mount := range worker.VolumeMounts {
		if mount.MountPath != "/volumes/primary" {
			continue
		}
		mount.ReadOnly = true
		spec.AutomountServiceAccountToken = ptrTo(false)
		reportMode := "--termination-log"
		if capture {
			reportMode = "--capture-termination-log"
		}
		spec.InitContainers = append(spec.InitContainers, corev1.Container{
			Name: recoveryBuildContainer, Image: image, ImagePullPolicy: policy,
			Args:         []string{"recovery-build", reportMode, mount.MountPath},
			VolumeMounts: []corev1.VolumeMount{mount}, SecurityContext: resticContainerSecurityContext(),
			Resources: worker.Resources, TerminationMessagePolicy: corev1.TerminationMessageReadFile,
		})
		return
	}
}

var recoveryBuildReport = regexp.MustCompile(`^(marker:[A-Za-z0-9][A-Za-z0-9._:+-]{0,127}|steam:[1-9][0-9]{0,9}:[1-9][0-9]{0,19})$`)

// Call only for the exact owned worker Pod whose copy is being authorized.
// Legacy workers have no reader. A declared reader must explicitly report a
// result, including when the volume has no supported build metadata.
func recoveryWorkerBuild(pod *corev1.Pod) (string, error) {
	for _, c := range pod.Spec.InitContainers {
		if c.Name != recoveryBuildContainer {
			continue
		}
		for _, status := range pod.Status.InitContainerStatuses {
			end := status.State.Terminated
			if status.Name != c.Name || end == nil || end.ExitCode != 0 {
				continue
			}
			line := strings.TrimSuffix(end.Message, "\n")
			if line == "v1" || (line == "v1 unavailable" && len(c.Args) == 3 && c.Args[1] == "--capture-termination-log") {
				return "", nil
			}
			if value, ok := strings.CutPrefix(line, "v1 "); ok && recoveryBuildReport.MatchString(value) {
				return value, nil
			}
			return "", errors.New("invalid installed game build report")
		}
		return "", errors.New("missing completed installed game build inspection")
	}
	return "", nil
}

// Pin the first observation before granting the copy token. A replacement
// worker must see the same build, including an earlier unknown result.
func pinBackupGameBuild(b *v1.Backup, worker *corev1.Pod) (bool, error) {
	build, err := recoveryWorkerBuild(worker)
	if err != nil {
		return false, err
	}
	manifest := b.Status.CaptureManifest
	saved := ""
	if manifest.Runtime != nil {
		saved = manifest.Runtime.GameBuild
	}
	if saved == build {
		return false, nil
	}
	if saved != "" || b.Annotations[backupAuthorizedWorkerAnnotation] != "" {
		return false, fmt.Errorf("installed game build changed at capture: %q to %q", saved, build)
	}
	if manifest.Runtime == nil {
		manifest.Runtime = &v1.RecoveryRuntimeIdentity{}
	}
	manifest.Runtime.GameBuild = build
	return true, nil
}
