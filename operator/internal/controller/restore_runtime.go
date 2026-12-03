package controller

import (
	"fmt"
	"regexp"
	"strings"

	v1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

var recoveryImageDigest = regexp.MustCompile(`@sha256:[0-9a-f]{64}$`)

// OCI manifest pins and kubelet image IDs describe different layers. Compare
// each with its counterpart. Runtimes may use different ID formats.
func recoveryImageIDParts(id string) (string, string) {
	prefix, value, ok := strings.Cut(id, "://")
	if !ok {
		prefix, value = "", id
	}
	if digest := recoveryImageDigest.FindString(value); digest != "" {
		return "pullable", digest
	}
	return prefix, value
}

func compareRecoveryRuntime(saved, target *v1.RecoveryRuntimeIdentity) (string, error) {
	if saved == nil || target == nil {
		return "Unknown", nil
	}
	savedScheme, _, _ := strings.Cut(saved.GameBuild, ":")
	targetScheme, _, _ := strings.Cut(target.GameBuild, ":")
	matchedBuild := saved.GameBuild != "" && target.GameBuild != "" && savedScheme == targetScheme
	if matchedBuild && saved.GameBuild != target.GameBuild {
		return "Mismatch", fmt.Errorf("installed game build differs: capture %q, target %q", saved.GameBuild, target.GameBuild)
	}
	matchedImage := false
	if saved.ImageID != "" && target.ImageID != "" {
		savedKind, savedID := recoveryImageIDParts(saved.ImageID)
		targetKind, targetID := recoveryImageIDParts(target.ImageID)
		if savedKind == targetKind {
			if savedID != targetID {
				return "Mismatch", fmt.Errorf("observed game image ID differs: capture %q, target %q", saved.ImageID, target.ImageID)
			}
			matchedImage = true
		}
	}
	savedPin, targetPin := recoveryImageDigest.FindString(saved.Image), recoveryImageDigest.FindString(target.Image)
	if savedPin != "" && targetPin != "" {
		if savedPin != targetPin {
			return "Mismatch", fmt.Errorf("configured game image digest differs: capture %q, target %q", saved.Image, target.Image)
		}
		matchedImage = true
	}
	if !matchedImage && saved.Image != "" && target.Image != "" && saved.Image != target.Image {
		return "Mismatch", fmt.Errorf("configured game image differs: capture %q, target %q", saved.Image, target.Image)
	}
	if matchedBuild && matchedImage {
		return "Verified", nil
	}
	return "Unknown", nil
}

// Keep the evidence from before the target drained. A disappearing game Pod
// is expected during a restore and does not erase its admitted identity.
func mergeRestoreRuntime(pinned, current *v1.RecoveryRuntimeIdentity) (*v1.RecoveryRuntimeIdentity, error) {
	if pinned == nil {
		return current, nil
	}
	if current == nil {
		return pinned, nil
	}
	if pinned.Image != "" && current.Image != "" && pinned.Image != current.Image {
		return nil, fmt.Errorf("target game image selection changed after restore admission")
	}
	if pinned.GameBuild != "" && current.GameBuild != "" && pinned.GameBuild != current.GameBuild {
		return nil, fmt.Errorf("target installed game build changed after restore admission: %q to %q", pinned.GameBuild, current.GameBuild)
	}
	if _, err := compareRecoveryRuntime(pinned, current); err != nil {
		return nil, fmt.Errorf("target runtime changed after restore admission: %w", err)
	}
	merged := *pinned
	if merged.Image == "" {
		merged.Image = current.Image
	}
	if merged.ImageID == "" {
		merged.ImageID = current.ImageID
	}
	if merged.GameBuild == "" {
		merged.GameBuild = current.GameBuild
	}
	return &merged, nil
}

// A worker's init report describes the original destination only until the
// first copy grant. On retry the same PVC may already contain restored files.
func assessRestoreRuntime(plan *v1.RestoreRecoveryPlan, saved, observed *v1.RecoveryRuntimeIdentity, workerBuild *string, previouslyAuthorized bool) error {
	var current v1.RecoveryRuntimeIdentity
	if observed != nil {
		current = *observed
	}
	if workerBuild != nil && !previouslyAuthorized {
		current.GameBuild = *workerBuild
	}
	target, err := mergeRestoreRuntime(plan.Runtime, &current)
	if err != nil {
		plan.RuntimeCompatibility = "Mismatch"
		return err
	}
	if !previouslyAuthorized {
		plan.Runtime = target
	}

	// Only a currently observed imageID identifies a running target. After
	// the game drains, the same mutable reference may pull another image.
	if workerBuild != nil {
		current.GameBuild = *workerBuild
	}
	result, err := compareRecoveryRuntime(saved, &current)
	if err != nil {
		plan.RuntimeCompatibility = result
		return err
	}
	if !previouslyAuthorized {
		plan.RuntimeCompatibility = result
	} else if plan.RuntimeCompatibility == "" {
		// A worker already authorized by a previous operator release cannot
		// retrospectively attest the target's compatibility.
		plan.RuntimeCompatibility = "Unknown"
	}
	return nil
}
