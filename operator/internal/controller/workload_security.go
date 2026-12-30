package controller

import (
	"errors"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
)

const agentTokenVolumeName = "agent-api-token"
const workloadSecurityLabel = "gameplane.local/workload-security"

// Values of the workloadSecurityLabel annotation. A pod without it was
// rendered while --restricted-workloads was off.
const (
	workloadProfileRestricted = "restricted"
	// workloadProfileImageDefault marks a game that names no user, so it runs
	// as its image's own default user, which may be root.
	workloadProfileImageDefault = "image-default"
)

// restrictedIdentityMessage is the failure reported for a restricted server
// whose effective identity is not usable (OD-5 A: validation uses the effective
// values, so an override is refused by the same rule as a template default).
const restrictedIdentityMessage = "restricted workload requires template security.runAsUser and security.fsGroup greater than zero, and a positive security.runAsGroup when specified; use an image compatible with that identity, or, when no user is set, set podSecurity.enforceRestricted=auto in the chart to run as the image's default user"

// workloadProfile returns the security profile one server is rendered with.
// With AllowImageDefaultUser, a server whose effective run-as user is unset
// keeps its image's default user; every other server stays Restricted.
func (r *GameServerReconciler) workloadProfile(sec resolvedGameSecurity) string {
	switch {
	case !r.RestrictedWorkloads:
		return ""
	case r.AllowImageDefaultUser && sec.RunAsUser.Value == nil:
		return workloadProfileImageDefault
	default:
		return workloadProfileRestricted
	}
}

// workloadModeChanged reports whether a workload rendered with the prior
// profile no longer fits the operator's mode, so its pods must be replaced:
// restricted mode was turned on or off, or the image's default user is no
// longer allowed.
func (r *GameServerReconciler) workloadModeChanged(prior string) bool {
	if r.RestrictedWorkloads != (prior != "") {
		return true
	}
	return prior == workloadProfileImageDefault && !r.AllowImageDefaultUser
}

// runningGameSecurity returns sec with the ids the game container of a running
// workload was started with. The init containers of a Restricted pod take their
// identity from it, so a saved override changes none of them until the next start.
func runningGameSecurity(sec resolvedGameSecurity, running *corev1.PodSpec) resolvedGameSecurity {
	for i := range running.Containers {
		c := &running.Containers[i]
		if c.Name != gameContainerName || c.SecurityContext == nil {
			continue
		}
		sec.RunAsUser.Value = c.SecurityContext.RunAsUser
		sec.RunAsGroup.Value = c.SecurityContext.RunAsGroup
	}
	return sec
}

// validateWorkloadIdentity refuses a server whose effective identity does not
// fit the Restricted profile it would be rendered with.
func (r *GameServerReconciler) validateWorkloadIdentity(sec resolvedGameSecurity) error {
	if r.workloadProfile(sec) != workloadProfileRestricted {
		return nil
	}
	return validateRestrictedSecurity(sec)
}

// Images must declare their compatible numeric identity; guessing from an
// image name or trusting an unknown image USER only moves failure to kubelet.
func validateRestrictedTemplate(tmpl *gameplanev1alpha1.GameTemplate) error {
	return validateRestrictedSecurity(resolveGameSecurity(tmpl, nil))
}

// validateRestrictedSecurity applies the restricted identity rule to the
// effective values of one server. An absent or "use image default" run-as user
// and filesystem group are refused, because restricted mode needs both. An
// absent group is allowed and falls back to the filesystem group.
func validateRestrictedSecurity(sec resolvedGameSecurity) error {
	if sec.RunAsUser.Value == nil || *sec.RunAsUser.Value <= 0 ||
		sec.FSGroup.Value == nil || *sec.FSGroup.Value <= 0 ||
		(sec.RunAsGroup.Value != nil && *sec.RunAsGroup.Value <= 0) {
		return errors.New(restrictedIdentityMessage)
	}
	return nil
}

func restrictedContainerSecurity(sec resolvedGameSecurity) *corev1.SecurityContext {
	group := sec.RunAsGroup.Value
	if group == nil {
		group = sec.FSGroup.Value
	}
	return &corev1.SecurityContext{
		RunAsUser: sec.RunAsUser.Value, RunAsGroup: group,
		RunAsNonRoot: ptrTo(true), AllowPrivilegeEscalation: ptrTo(false),
		Capabilities:   &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
		SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
	}
}

// All profiles restrict the mounted API credentials to the agent. Shared PID
// remains intentional for metrics: this is mount isolation, not a hard trust
// boundary against a process that can inspect another process through /proc.
func applyWorkloadSecurity(pod *corev1.PodSpec, tmpl *gameplanev1alpha1.GameTemplate, restricted bool, expirationSeconds int64) {
	applyWorkloadSecurityResolved(pod, resolveGameSecurity(tmpl, nil), restricted, expirationSeconds)
}

// applyWorkloadSecurityResolved is applyWorkloadSecurity with the effective
// values of one server. Restricted mode takes its identity from sec, so a
// server override reaches the game and init containers (OD-5 A).
func applyWorkloadSecurityResolved(pod *corev1.PodSpec, sec resolvedGameSecurity, restricted bool, expirationSeconds int64) {
	if expirationSeconds < 600 || expirationSeconds > 3600 {
		expirationSeconds = 3600
	}
	pod.AutomountServiceAccountToken = ptrTo(false)
	pod.Volumes = append(pod.Volumes, corev1.Volume{Name: agentTokenVolumeName, VolumeSource: corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{
		DefaultMode: ptrTo(int32(0o644)), Sources: []corev1.VolumeProjection{
			{ServiceAccountToken: &corev1.ServiceAccountTokenProjection{Path: "token", ExpirationSeconds: &expirationSeconds}},
			{ConfigMap: &corev1.ConfigMapProjection{LocalObjectReference: corev1.LocalObjectReference{Name: "kube-root-ca.crt"}, Items: []corev1.KeyToPath{{Key: "ca.crt", Path: "ca.crt"}}}},
			{DownwardAPI: &corev1.DownwardAPIProjection{Items: []corev1.DownwardAPIVolumeFile{{Path: "namespace", FieldRef: &corev1.ObjectFieldSelector{APIVersion: "v1", FieldPath: "metadata.namespace"}}}}},
		},
	}}})
	for i := range pod.Containers {
		c := &pod.Containers[i]
		if c.Name == "agent" {
			c.VolumeMounts = append(c.VolumeMounts, corev1.VolumeMount{Name: agentTokenVolumeName, MountPath: "/var/run/secrets/kubernetes.io/serviceaccount", ReadOnly: true})
		}
		if restricted && c.Name == "game" {
			c.SecurityContext = restrictedContainerSecurity(sec)
		}
	}
	if restricted {
		pod.SecurityContext.RunAsNonRoot = ptrTo(true)
		pod.SecurityContext.SeccompProfile = &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}
		for i := range pod.InitContainers {
			pod.InitContainers[i].SecurityContext = restrictedContainerSecurity(sec)
		}
	}
}
