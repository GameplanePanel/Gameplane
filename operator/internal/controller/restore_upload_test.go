package controller

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func TestChooseStagingStorageClass(t *testing.T) {
	defaultClass := func(name string) storagev1.StorageClass {
		return storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Annotations: map[string]string{uploadStorageClassDefaultAnnotation: "true"},
		}}
	}
	plain := storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "slow"}}

	if got, err := chooseStagingStorageClass("fast", []storagev1.StorageClass{defaultClass("std")}); err != nil || got != "fast" {
		t.Fatalf("configured class: got %q, %v; want fast", got, err)
	}
	if got, err := chooseStagingStorageClass("", []storagev1.StorageClass{plain, defaultClass("std")}); err != nil || got != "std" {
		t.Fatalf("default class: got %q, %v; want std", got, err)
	}
	if got, err := chooseStagingStorageClass("", []storagev1.StorageClass{defaultClass("zeta"), defaultClass("alpha")}); err != nil || got != "alpha" {
		t.Fatalf("multiple defaults: got %q, %v; want alpha", got, err)
	}
	if _, err := chooseStagingStorageClass("", []storagev1.StorageClass{plain}); !errors.Is(err, errNoStagingStorageClass) {
		t.Fatalf("no class: err = %v, want errNoStagingStorageClass", err)
	}
	if !strings.HasPrefix(errNoStagingStorageClass.Error(), "NoStagingStorageClass: ") {
		t.Fatalf("missing-class message lacks reason prefix: %q", errNoStagingStorageClass.Error())
	}
}

func TestUploadStagingSize(t *testing.T) {
	const gi = int64(1) << 30
	cases := []struct {
		name           string
		declared, targ int64
		wantBytes      int64
	}{
		{"tiny archive floors at 1Gi", 1, 0, gi},
		{"exact GiB stays", gi/2 + gi/2, 0, gi},
		{"one byte over rounds up", gi, 1, 2 * gi},
		{"archive plus twice the target (unpacked content and safety copy)", 3 * gi, 2 * gi, 7 * gi},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := uploadStagingSize(tc.declared, tc.targ)
			if got.Value() != tc.wantBytes {
				t.Fatalf("size = %s (%d bytes), want %d bytes", got.String(), got.Value(), tc.wantBytes)
			}
			if got.Format != resource.BinarySI {
				t.Fatalf("format = %v, want BinarySI", got.Format)
			}
		})
	}
}

func TestUploadConfirmationExpired(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	if uploadConfirmationExpired(now.Add(-29*time.Minute), now) {
		t.Fatal("29 minutes after receive must still be inside the window")
	}
	if !uploadConfirmationExpired(now.Add(-30*time.Minute), now) {
		t.Fatal("exactly 30 minutes after receive must have expired")
	}
}

func TestParseUploadSummary(t *testing.T) {
	ok := `{"kind":"gameplane","manifest":{"templateName":"x"},"unpackedBytes":7,"volumes":["primary"],"zipPermissionsReset":true,"error":""}`
	s, err := parseUploadSummary(ok)
	if err != nil || s.Kind != "gameplane" || s.UnpackedBytes != 7 || len(s.Volumes) != 1 || !s.ZipPermissionsReset {
		t.Fatalf("valid summary: %+v, %v", s, err)
	}
	if s, err := parseUploadSummary(`{"kind":"","error":"archive is corrupt"}`); err != nil || s.Error != "archive is corrupt" {
		t.Fatalf("error-only summary: %+v, %v", s, err)
	}
	for _, bad := range []string{"", "   ", "not json", `{"kind":"tarball"}`} {
		if _, err := parseUploadSummary(bad); err == nil {
			t.Fatalf("parseUploadSummary(%q) accepted a bad message", bad)
		}
	}
}

func TestCheckUploadArchive(t *testing.T) {
	runtime := &gameplanev1alpha1.RecoveryRuntimeIdentity{Image: "game@sha256:" + strings.Repeat("a", 64), GameBuild: "marker:A"}
	target := uploadArchiveTarget{TemplateName: "minecraft", GameVersion: "1.21.0", VolumeNames: []string{"primary"}, Runtime: runtime}
	gameplane := func(template, version string, volumes ...string) uploadSummary {
		return uploadSummary{Kind: "gameplane", Volumes: volumes, Manifest: &uploadManifest{
			Runtime:     runtime,
			GameVersion: version,
			Template:    uploadManifestTmpl{Name: template},
		}}
	}

	if warn, reason := checkUploadArchive(gameplane("minecraft", "1.21.0", "primary"), "", target); reason != "" || len(warn) != 0 {
		t.Fatalf("matching archive refused: %q, warnings %v", reason, warn)
	}
	if _, reason := checkUploadArchive(gameplane("terraria", "1.21.0", "primary"), "", target); reason != "archive is for terraria, this server runs minecraft" {
		t.Fatalf("template mismatch reason = %q", reason)
	}
	if _, reason := checkUploadArchive(gameplane("minecraft", "1.21.0", "extra-mods"), "", target); reason != `archive has no volume "primary", which this server uses` {
		t.Fatalf("missing volume reason = %q", reason)
	}
	if _, reason := checkUploadArchive(uploadSummary{Kind: "gameplane"}, "", target); reason != "archive manifest is missing" {
		t.Fatalf("missing manifest reason = %q", reason)
	}
	warn, reason := checkUploadArchive(gameplane("minecraft", "1.20.4", "primary"), "", target)
	if reason != "" || len(warn) != 1 || !strings.Contains(warn[0], "older") {
		t.Fatalf("older game version: warnings %v, reason %q", warn, reason)
	}
	zip := gameplane("minecraft", "1.21.0", "primary")
	zip.ZipPermissionsReset = true
	if warn, reason := checkUploadArchive(zip, "", target); reason != "" || len(warn) != 1 {
		t.Fatalf("zip permission reset: warnings %v, reason %q", warn, reason)
	}

	plain := uploadSummary{Kind: "plain", Volumes: []string{"data"}}
	if _, reason := checkUploadArchive(plain, "terraria", target); reason != "plain archive is for terraria, this server runs minecraft" {
		t.Fatalf("plain mismatch reason = %q", reason)
	}
	if warn, reason := checkUploadArchive(plain, "minecraft", target); reason != "" || len(warn) != 1 || !strings.Contains(warn[0], "archive has no build evidence") {
		t.Fatalf("plain match: warnings %v, reason %q", warn, reason)
	}
	if _, reason := checkUploadArchive(uploadSummary{Kind: "tarball"}, "", target); reason == "" {
		t.Fatal("unknown kind was accepted")
	}
}

func TestUploadArchiveRuntimeCompatibility(t *testing.T) {
	image := "game@sha256:" + strings.Repeat("a", 64)
	archive := uploadSummary{Kind: "gameplane", Volumes: []string{"primary"}, Manifest: &uploadManifest{
		Template: uploadManifestTmpl{Name: "game"}, Runtime: &gameplanev1alpha1.RecoveryRuntimeIdentity{Image: image, GameBuild: "marker:A"},
	}}
	for _, tc := range []struct {
		name, image, build string
		warn, refuse       bool
	}{
		{"blank target", "", "", true, false},
		{"no target build", image, "", true, false},
		{"no target image", "", "marker:A", true, false},
		{"incomparable builds", image, "steam:123:456", true, false},
		{"verified", image, "marker:A", false, false},
		{"different build", image, "marker:B", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := uploadArchiveTarget{TemplateName: "game", VolumeNames: []string{"primary"},
				Runtime: &gameplanev1alpha1.RecoveryRuntimeIdentity{Image: tc.image, GameBuild: tc.build}}
			warnings, reason := checkUploadArchive(archive, "", target)
			if (reason != "") != tc.refuse {
				t.Fatalf("refusal = %q, want refused=%v", reason, tc.refuse)
			}
			if tc.warn {
				if len(warnings) != 1 || !strings.Contains(warnings[0], "compatibility is unknown") {
					t.Fatalf("expected one compatibility warning, got %q", warnings)
				}
			} else if len(warnings) != 0 {
				t.Fatalf("unexpected warnings %q", warnings)
			}
		})
	}
}

func TestArchiveGameVersionOlder(t *testing.T) {
	cases := []struct {
		archive, target string
		want            bool
	}{
		{"1.20.4", "1.21.0", true},
		{"v1.21.0", "1.21.0", false},
		{"1.22.0", "1.21.0", false},
		{"", "1.21.0", false},
		{"nightly", "1.21.0", false},
	}
	for _, tc := range cases {
		if got := archiveGameVersionOlder(tc.archive, tc.target); got != tc.want {
			t.Errorf("archiveGameVersionOlder(%q, %q) = %v, want %v", tc.archive, tc.target, got, tc.want)
		}
	}
}

func TestParseCopyFailure(t *testing.T) {
	if got := parseCopyFailure(`{"error":"disk full","copiedVolumes":["primary"]}`); got != "disk full" {
		t.Fatalf("structured error = %q", got)
	}
	if got := parseCopyFailure("  raw text  \n"); got != "raw text" {
		t.Fatalf("raw message = %q", got)
	}
	if got := parseCopyFailure(""); got != "" {
		t.Fatalf("empty message = %q", got)
	}
}

func TestUploadCopyVolumesPlainUsesDataClaim(t *testing.T) {
	vols := []uploadVolume{
		{LogicalName: "extra-mods", ClaimName: "smp-extra-mods"},
		{LogicalName: "primary", ClaimName: "smp-data", CapacityBytes: 10},
	}
	if got := uploadCopyVolumes("gameplane", vols); len(got) != 2 {
		t.Fatalf("gameplane copy volumes = %d, want all 2", len(got))
	}
	got := uploadCopyVolumes("plain", vols)
	if len(got) != 1 || got[0].LogicalName != "data" || got[0].ClaimName != "smp-data" {
		t.Fatalf("plain copy volumes = %+v, want the data claim as data", got)
	}
}

func TestClaimCapacityBytesPrefersProvisionedSize(t *testing.T) {
	pvc := &corev1.PersistentVolumeClaim{Spec: corev1.PersistentVolumeClaimSpec{
		Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("2Gi")}},
	}}
	if got := claimCapacityBytes(pvc); got != 2<<30 {
		t.Fatalf("requested size = %d", got)
	}
	pvc.Status.Capacity = corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("3Gi")}
	if got := claimCapacityBytes(pvc); got != 3<<30 {
		t.Fatalf("provisioned size = %d", got)
	}
}

func TestUploadWorkerPlacementOnBoundVolume(t *testing.T) {
	policy, gs, tmpl := gamePolicyFixture(t)
	policy.RecoveryPools = []string{"example.com/pool=retired"}
	gs.Name, gs.Namespace = "game", "games"
	gs.UID = "game-uid"
	tmpl.Spec.RequiredNodeArchitecture = "amd64"
	tmpl.Spec.Storage.Extra = []gameplanev1alpha1.ExtraVolumeSpec{{Name: "world"}}
	gs.Spec.NodeSelector = map[string]string{policy.PoolLabel: policy.PoolValue}
	rs := &gameplanev1alpha1.Restore{ObjectMeta: metav1.ObjectMeta{Name: "upload", Namespace: gs.Namespace}, Spec: gameplanev1alpha1.RestoreSpec{Upload: &gameplanev1alpha1.RestoreUpload{}}}
	selector := &corev1.NodeSelector{NodeSelectorTerms: []corev1.NodeSelectorTerm{{MatchExpressions: []corev1.NodeSelectorRequirement{
		{Key: corev1.LabelHostname, Operator: corev1.NodeSelectorOpIn, Values: []string{"legacy-worker"}},
	}}}}
	bound := func(name string) *corev1.PersistentVolumeClaim {
		return &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: gs.Namespace, UID: "claim", OwnerReferences: serverTestOwner(gs)}, Spec: corev1.PersistentVolumeClaimSpec{VolumeName: name + "-pv"}, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound}}
	}
	for _, state := range []string{"bound", "mixed", "deleting", "shared", "staging first consumer", "no PV affinity", "disabled"} {
		t.Run(state, func(t *testing.T) {
			primary, extra := bound(gs.Name+"-data"), bound(extraPVCName(gs, "world"))
			activePolicy, sel := policy, selector
			switch state {
			case "mixed":
				primary.Status.Phase = corev1.ClaimPending
			case "shared":
				extra.OwnerReferences = append(extra.OwnerReferences, metav1.OwnerReference{UID: "foreign"})
			case "deleting":
				now := metav1.Now()
				primary.DeletionTimestamp, primary.Finalizers = &now, []string{"kubernetes.io/pvc-protection"}
			case "staging first consumer":
				primary.Spec.VolumeName, extra.Spec.VolumeName = "", ""
				sel = nil
			case "no PV affinity":
				sel = nil
			case "disabled":
				activePolicy = nil
			}
			c := fake.NewClientBuilder().WithScheme(wipeScheme(t)).WithObjects(primary, extra).Build()
			r := RestoreReconciler{Client: c, GameWorkloadPolicy: activePolicy}
			volumes, err := r.uploadTargetVolumes(t.Context(), gs, tmpl)
			if state == "deleting" || state == "shared" {
				if !errors.Is(err, errDataClaimNotOwned) {
					t.Fatalf("accepted unsafe target claim: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			target := uploadTarget{gs: gs, tmpl: tmpl, volumes: volumes}
			var want []corev1.Toleration
			if state == "bound" {
				want = policy.boundRecoveryTolerations()
			}
			for _, pod := range []*corev1.Pod{r.buildUploadReceiverPod(rs, "receive", "staging", target, sel), r.buildUploadCopyPod(rs, "copy", target, "gameplane", sel, nil)} {
				if !slices.Equal(pod.Spec.Tolerations, want) || !reflect.DeepEqual(pod.Spec.Affinity, nodeAffinityFor(sel)) || len(pod.Spec.NodeSelector) != 0 {
					t.Errorf("%s placement = %v, %v, %v", pod.Name, pod.Spec.Tolerations, pod.Spec.Affinity, pod.Spec.NodeSelector)
				}
			}
		})
	}
}
