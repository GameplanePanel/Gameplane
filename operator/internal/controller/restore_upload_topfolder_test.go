package controller

import (
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// Only a plain archive offers its top folder, and only a name that is one safe
// path element.
func TestUploadTopFolder(t *testing.T) {
	cases := []struct {
		name string
		in   uploadSummary
		want string
	}{
		{"plain with folder", uploadSummary{Kind: "plain", TopFolder: "world"}, "world"},
		{"plain without folder", uploadSummary{Kind: "plain"}, ""},
		{"gameplane archive", uploadSummary{Kind: "gameplane", TopFolder: "world"}, ""},
		{"dot", uploadSummary{Kind: "plain", TopFolder: "."}, ""},
		{"dot dot", uploadSummary{Kind: "plain", TopFolder: ".."}, ""},
		{"slash", uploadSummary{Kind: "plain", TopFolder: "a/b"}, ""},
		{"backslash", uploadSummary{Kind: "plain", TopFolder: `a\b`}, ""},
		{"nul", uploadSummary{Kind: "plain", TopFolder: "a\x00b"}, ""},
		{"too long", uploadSummary{Kind: "plain", TopFolder: strings.Repeat("d", uploadTopFolderMax+1)}, ""},
		{"longest", uploadSummary{Kind: "plain", TopFolder: strings.Repeat("d", uploadTopFolderMax)}, strings.Repeat("d", uploadTopFolderMax)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := uploadTopFolder(tc.in); got != tc.want {
				t.Errorf("uploadTopFolder = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestParseUploadSummaryReadsTopFolder(t *testing.T) {
	s, err := parseUploadSummary(`{"kind":"plain","volumes":["data"],"topFolder":"world"}`)
	if err != nil {
		t.Fatalf("parseUploadSummary: %v", err)
	}
	if s.TopFolder != "world" {
		t.Errorf("TopFolder = %q, want world", s.TopFolder)
	}
}

func topFolderRestore(kind, folder string, drop *bool) *gameplanev1alpha1.Restore {
	return &gameplanev1alpha1.Restore{
		ObjectMeta: metav1.ObjectMeta{Name: "rs", Namespace: "games", UID: types.UID("topfolder-uid")},
		Spec: gameplanev1alpha1.RestoreSpec{
			ServerRef: gameplanev1alpha1.LocalObjectRef{Name: "smp"},
			Upload:    &gameplanev1alpha1.RestoreUpload{FileName: "world.zip", Format: "zip", DeclaredBytes: 1, ConfirmedTemplate: "minecraft", DropTopFolder: drop, Confirmed: true},
		},
		Status: gameplanev1alpha1.RestoreStatus{Upload: &gameplanev1alpha1.RestoreUploadStatus{Kind: kind, TopFolder: folder}},
	}
}

// The folder is dropped only when the user chose that for a plain archive that
// has one; anything else copies the archive as staged.
func TestUploadDropTopFolder(t *testing.T) {
	yes, no := true, false
	cases := []struct {
		name string
		rs   *gameplanev1alpha1.Restore
		want string
	}{
		{"chosen", topFolderRestore("plain", "world", &yes), "world"},
		{"keep chosen", topFolderRestore("plain", "world", &no), ""},
		{"no choice keeps the folder", topFolderRestore("plain", "world", nil), ""},
		{"no top folder", topFolderRestore("plain", "", &yes), ""},
		{"gameplane archive", topFolderRestore("gameplane", "world", &yes), ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := uploadDropTopFolder(tc.rs); got != tc.want {
				t.Errorf("uploadDropTopFolder = %q, want %q", got, tc.want)
			}
		})
	}
	noStatus := topFolderRestore("plain", "world", &yes)
	noStatus.Status.Upload = nil
	if got := uploadDropTopFolder(noStatus); got != "" {
		t.Errorf("no status: uploadDropTopFolder = %q, want none", got)
	}
}

func copyPodEnv(pod *corev1.Pod, name string) (string, bool) {
	for _, c := range pod.Spec.Containers {
		for _, e := range c.Env {
			if e.Name == name {
				return e.Value, true
			}
		}
	}
	return "", false
}

func TestUploadCopyPodPassesTopFolderChoice(t *testing.T) {
	yes, no := true, false
	target := uploadTarget{
		gs:      &gameplanev1alpha1.GameServer{ObjectMeta: metav1.ObjectMeta{Name: "smp", Namespace: "games"}},
		tmpl:    secBackupTemplate(nil),
		volumes: []uploadVolume{{LogicalName: uploadPrimaryLogicalName, ClaimName: "data-smp-0"}},
	}
	r := RestoreReconciler{AgentImage: "agent:test"}

	pod := r.buildUploadCopyPod(topFolderRestore("plain", "world", &yes), "copy", target, "plain", nil, nil)
	if got, ok := copyPodEnv(pod, "ARCHIVE_COPY_DROP_TOP_FOLDER"); !ok || got != "world" {
		t.Errorf("ARCHIVE_COPY_DROP_TOP_FOLDER = %q (set %v), want world", got, ok)
	}
	if got, _ := copyPodEnv(pod, "ARCHIVE_COPY_VOLUMES"); got != uploadPlainLogicalName {
		t.Errorf("ARCHIVE_COPY_VOLUMES = %q, want %q", got, uploadPlainLogicalName)
	}

	for name, rs := range map[string]*gameplanev1alpha1.Restore{
		"keep":      topFolderRestore("plain", "world", &no),
		"no choice": topFolderRestore("plain", "world", nil),
	} {
		pod := r.buildUploadCopyPod(rs, "copy", target, "plain", nil, nil)
		if got, ok := copyPodEnv(pod, "ARCHIVE_COPY_DROP_TOP_FOLDER"); ok {
			t.Errorf("%s: ARCHIVE_COPY_DROP_TOP_FOLDER = %q, want it unset", name, got)
		}
	}
}
