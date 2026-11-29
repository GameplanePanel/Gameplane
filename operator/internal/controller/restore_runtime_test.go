package controller

import (
	"strings"
	"testing"

	v1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func TestRecoveryRuntimeComparison(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	other := "sha256:" + strings.Repeat("b", 64)
	identity := func(image, id, build string) *v1.RecoveryRuntimeIdentity {
		return &v1.RecoveryRuntimeIdentity{Image: image, ImageID: id, GameBuild: build}
	}
	const build = "marker:one"
	for _, tc := range []struct {
		name          string
		saved, target *v1.RecoveryRuntimeIdentity
		want          string
	}{
		{"historical source", nil, identity("wrapper", "", build), "Unknown"},
		{"mutable wrapper", identity("wrapper", "", build), identity("wrapper", "", build), "Unknown"},
		{"configured image changed", identity("wrapper:A", "", build), identity("wrapper:B", "", build), "Mismatch"},
		{"different immutable images", identity("repo@"+digest, "", build), identity("repo@"+other, "", build), "Mismatch"},
		{"immutable alias", identity("repo@"+digest, "", build), identity("mirror@"+digest, "", build), "Verified"},
		{"same pin no installed build", identity("repo@"+digest, "", build), identity("repo@"+digest, "", ""), "Unknown"},
		{"same wrapper changed installed build", identity("repo@"+digest, "", build), identity("repo@"+digest, "", "marker:two"), "Mismatch"},
		{"comparable runtime IDs", identity("alias1", "docker-pullable://repo@"+digest, build), identity("alias2", "mirror@"+digest, build), "Verified"},
		{"different observed runtime IDs", identity("wrapper", "containerd://"+digest, ""), identity("wrapper", "containerd://"+other, ""), "Mismatch"},
		{"different runtime ID formats", identity("wrapper", "containerd://"+digest, build), identity("wrapper", "mirror@"+digest, build), "Unknown"},
		{"pin and CRI ID are distinct evidence", identity("", "containerd://"+digest, build), identity("repo@"+digest, "", build), "Unknown"},
		{"marker and Steam IDs use different schemes", identity("repo@"+digest, "", build), identity("repo@"+digest, "", "steam:12:34"), "Unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := compareRecoveryRuntime(tc.saved, tc.target)
			if got != tc.want || (err != nil) != (tc.want == "Mismatch") {
				t.Fatalf("got %s, %v; want %s", got, err, tc.want)
			}
		})
	}
}

func TestRestoreRuntimeGrantAndMigration(t *testing.T) {
	digest := "wrapper@sha256:" + strings.Repeat("a", 64)
	saved := &v1.RecoveryRuntimeIdentity{Image: digest, GameBuild: "marker:one"}
	selected := &v1.RecoveryRuntimeIdentity{Image: digest}
	var plan v1.RestoreRecoveryPlan
	if err := assessRestoreRuntime(&plan, saved, selected, &saved.GameBuild, false); err != nil || plan.RuntimeCompatibility != "Verified" {
		t.Fatalf("prepared worker evidence: %+v %v", plan, err)
	}
	if err := assessRestoreRuntime(&plan, saved, selected, nil, true); err != nil || plan.RuntimeCompatibility != "Verified" || plan.Runtime.GameBuild != saved.GameBuild {
		t.Fatalf("lost pre-copy decision after authorization: %+v %v", plan, err)
	}
	legacy := v1.RestoreRecoveryPlan{}
	if err := assessRestoreRuntime(&legacy, saved, selected, &saved.GameBuild, true); err != nil || legacy.RuntimeCompatibility != "Unknown" || legacy.Runtime != nil {
		t.Fatalf("post-copy target incorrectly supplied pre-copy evidence: %+v %v", legacy, err)
	}
}

func TestRestoreRuntimeStopsUsingDrainedMutableImage(t *testing.T) {
	saved := &v1.RecoveryRuntimeIdentity{Image: "wrapper:latest", ImageID: "observed-image", GameBuild: "marker:one"}
	plan := v1.RestoreRecoveryPlan{Runtime: saved.DeepCopy()}
	stopped := &v1.RecoveryRuntimeIdentity{Image: saved.Image}
	if err := assessRestoreRuntime(&plan, saved, stopped, &saved.GameBuild, false); err != nil || plan.RuntimeCompatibility != "Unknown" || plan.Runtime.ImageID != saved.ImageID {
		t.Fatalf("stopped mutable runtime: %+v %v", plan, err)
	}
}
