package controller

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// SSH keys for sftp: backup repositories.
//
// A destination Secret whose "repo" is an sftp: URL also holds the private key
// restic logs in with ("ssh-privatekey") and the server's pinned host keys
// ("known_hosts"), the same key names a git ModuleSource uses. restic runs
// `ssh` for sftp: repositories; OpenSSH's client cannot run as the Job's
// user id (it has no /etc/passwd entry) and the archive worker image has no
// ssh at all, so every pod that talks to such a repository gets the agent's
// SSH helper instead (agent/internal/sshshim): an init container copies the
// agent binary to a shared emptyDir as "ssh", and the restic containers put
// that directory first on PATH and mount the two keys at /gameplane-ssh.
const (
	repoSSHKeyKey        = "ssh-privatekey"
	repoSSHKnownHostsKey = "known_hosts"

	repoSSHToolsVolume = "repo-ssh-tools"
	repoSSHKeysVolume  = "repo-ssh-keys"
	repoSSHToolsDir    = "/repo-ssh-tools"
	// repoSSHKeyDir must match sshshim.KeyDir in the agent.
	repoSSHKeyDir = "/gameplane-ssh"
	// repoSSHPath is the default PATH of the restic (Alpine) and agent
	// (distroless) images with the helper directory in front.
	repoSSHPath = repoSSHToolsDir + ":/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	// repoSSHKeyMode lets every container user in the pod read the keys:
	// restic runs as the server's applied user in some Jobs, which is not
	// the Secret volume's owner, and nothing outside the pod sees the files.
	repoSSHKeyMode int32 = 0o444
)

// isSFTPRepo reports whether a restic repository URL uses the sftp backend.
func isSFTPRepo(repo string) bool {
	return strings.HasPrefix(strings.TrimSpace(repo), "sftp:")
}

// secretValue returns a Secret key from data or (for objects not yet
// round-tripped through the API server) stringData.
func secretValue(s *corev1.Secret, key string) string {
	if v, ok := s.Data[key]; ok && len(v) > 0 {
		return string(v)
	}
	return s.StringData[key]
}

// missingRepoSSHKeys returns the SSH keys an sftp: repository Secret lacks.
func missingRepoSSHKeys(s *corev1.Secret) []string {
	if !isSFTPRepo(secretValue(s, "repo")) {
		return nil
	}
	var missing []string
	for _, k := range []string{repoSSHKeyKey, repoSSHKnownHostsKey} {
		if secretValue(s, k) == "" {
			missing = append(missing, k)
		}
	}
	return missing
}

// repoUsesSSH reports whether pods for this repository Secret need the SSH
// helper.
func repoUsesSSH(s *corev1.Secret) bool {
	return isSFTPRepo(secretValue(s, "repo")) && secretValue(s, repoSSHKeyKey) != ""
}

// applyRepoSSH reads the repository Secret and, for an sftp: repository with
// a key, adds the SSH helper to spec. Other repositories leave spec as it is.
func applyRepoSSH(ctx context.Context, c client.Reader, namespace, secretName string, spec *corev1.PodSpec, agentImage string, pull corev1.PullPolicy) error {
	var s corev1.Secret
	if err := c.Get(ctx, types.NamespacedName{Namespace: namespace, Name: secretName}, &s); err != nil {
		return fmt.Errorf("read repo Secret %s/%s: %w", namespace, secretName, err)
	}
	if !repoUsesSSH(&s) {
		return nil
	}
	if agentImage == "" {
		return fmt.Errorf("repo Secret %s/%s is an sftp: repository but no agent image is configured for the SSH helper", namespace, secretName)
	}
	addRepoSSH(spec, secretName, agentImage, pull)
	return nil
}

// addRepoSSH adds the SSH helper volumes, the init container that installs it
// and, to every container that reads RESTIC_REPOSITORY, the mounts and PATH.
// It is idempotent.
func addRepoSSH(spec *corev1.PodSpec, secretName, agentImage string, pull corev1.PullPolicy) {
	for _, v := range spec.Volumes {
		if v.Name == repoSSHToolsVolume {
			return
		}
	}
	mode := repoSSHKeyMode
	spec.Volumes = append(spec.Volumes,
		corev1.Volume{Name: repoSSHToolsVolume, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
		corev1.Volume{Name: repoSSHKeysVolume, VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{
			SecretName:  secretName,
			DefaultMode: &mode,
			Items: []corev1.KeyToPath{
				{Key: repoSSHKeyKey, Path: repoSSHKeyKey},
				{Key: repoSSHKnownHostsKey, Path: repoSSHKnownHostsKey},
			},
		}}},
	)
	var resources corev1.ResourceRequirements
	patch := func(cs []corev1.Container) {
		for i := range cs {
			if !readsResticRepository(&cs[i]) {
				continue
			}
			if resources.Limits == nil && resources.Requests == nil {
				resources = *cs[i].Resources.DeepCopy()
			}
			cs[i].VolumeMounts = append(cs[i].VolumeMounts,
				corev1.VolumeMount{Name: repoSSHToolsVolume, MountPath: repoSSHToolsDir, ReadOnly: true},
				corev1.VolumeMount{Name: repoSSHKeysVolume, MountPath: repoSSHKeyDir, ReadOnly: true},
			)
			cs[i].Env = append(cs[i].Env, corev1.EnvVar{Name: "PATH", Value: repoSSHPath})
		}
	}
	patch(spec.InitContainers)
	patch(spec.Containers)
	install := corev1.Container{
		Name:            "repo-ssh-tools",
		Image:           agentImage,
		ImagePullPolicy: pull,
		Args:            []string{"install-ssh", repoSSHToolsDir},
		Resources:       resources,
		VolumeMounts:    []corev1.VolumeMount{{Name: repoSSHToolsVolume, MountPath: repoSSHToolsDir}},
		SecurityContext: resticContainerSecurityContext(),
	}
	spec.InitContainers = append([]corev1.Container{install}, spec.InitContainers...)
}

func readsResticRepository(c *corev1.Container) bool {
	for _, e := range c.Env {
		if e.Name == "RESTIC_REPOSITORY" {
			return true
		}
	}
	return false
}
