package controller

import (
	"reflect"
	"testing"

	corev1 "k8s.io/api/core/v1"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// markersFixture is a forge server with an applied FTB pack whose provider
// declares one install marker; modrinth declares none.
func markersFixture() (*gameplanev1alpha1.GameServer, *gameplanev1alpha1.GameTemplate, *gameplanev1alpha1.GameVersion) {
	tmpl := mcModsTemplate()
	tmpl.Spec.Capabilities.Mods.Registry = &gameplanev1alpha1.ModRegistrySpec{
		Providers: []gameplanev1alpha1.ModProvider{
			{Provider: "modrinth", Modpacks: &gameplanev1alpha1.ModpackSpec{RefEnv: "MODRINTH_MODPACK"}},
			{Provider: "ftb", Modpacks: &gameplanev1alpha1.ModpackSpec{
				RefEnv:         "FTB_MODPACK_ID",
				InstallMarkers: []string{".ftb-installed"},
			}},
		},
	}
	gs := &gameplanev1alpha1.GameServer{}
	gs.Status.Modpack = &gameplanev1alpha1.GameServerModpackStatus{
		Phase:   gameplanev1alpha1.ModpackPhaseApplied,
		Applied: &gameplanev1alpha1.ModpackRef{Provider: "ftb", Project: "135", Version: "100634"},
	}
	return gs, tmpl, &tmpl.Spec.Versions[1]
}

func TestModpackMarkersInit(t *testing.T) {
	t.Run("applied pack with markers renders the step", func(t *testing.T) {
		gs, tmpl, ver := markersFixture()
		c := modpackMarkersInit("", gs, tmpl, ver)
		if c == nil {
			t.Fatal("want a modpack-markers init container, got nil")
		}
		if c.Name != modpackMarkersInitName || c.Image != DefaultConfigInitImage {
			t.Errorf("name/image = %q/%q", c.Name, c.Image)
		}
		// Script, $0, then the mods mount and the marker under the data mount.
		if len(c.Args) != 4 {
			t.Fatalf("args = %q, want script, $0, mods mount and one marker", c.Args)
		}
		if got := c.Args[1:]; !reflect.DeepEqual(got, []string{modpackMarkersInitName, "/data/mods", "/data/.ftb-installed"}) {
			t.Errorf("positional args = %q", got)
		}
		wantMounts := []corev1.VolumeMount{
			{Name: "data", MountPath: "/data"},
			{Name: modVolumeName(ver.ID), MountPath: "/data/mods"},
		}
		if !reflect.DeepEqual(c.VolumeMounts, wantMounts) {
			t.Errorf("mounts = %+v, want %+v", c.VolumeMounts, wantMounts)
		}
	})

	t.Run("no step when nothing has to be cleared", func(t *testing.T) {
		quilt := &gameplanev1alpha1.GameVersion{ID: "1.21.4-quilt", Loader: "quilt"}
		cases := map[string]func(gs *gameplanev1alpha1.GameServer, ver **gameplanev1alpha1.GameVersion){
			"no modpack status": func(gs *gameplanev1alpha1.GameServer, _ **gameplanev1alpha1.GameVersion) {
				gs.Status.Modpack = nil
			},
			"pack removed": func(gs *gameplanev1alpha1.GameServer, _ **gameplanev1alpha1.GameVersion) {
				gs.Status.Modpack.Applied = nil
			},
			"provider without markers": func(gs *gameplanev1alpha1.GameServer, _ **gameplanev1alpha1.GameVersion) {
				gs.Status.Modpack.Applied.Provider = "modrinth"
			},
			"adopted server still on its old env": func(gs *gameplanev1alpha1.GameServer, _ **gameplanev1alpha1.GameVersion) {
				gs.Annotations = map[string]string{gameplanev1alpha1.ModpackAdoptedAnnotation: "true"}
				gs.Status.Modpack.Phase = gameplanev1alpha1.ModpackPhaseBackingUp
			},
			"version without a mods volume": func(_ *gameplanev1alpha1.GameServer, ver **gameplanev1alpha1.GameVersion) {
				*ver = quilt
			},
		}
		for name, mutate := range cases {
			t.Run(name, func(t *testing.T) {
				gs, tmpl, ver := markersFixture()
				mutate(gs, &ver)
				if c := modpackMarkersInit("", gs, tmpl, ver); c != nil {
					t.Errorf("want no init container, got %+v", c)
				}
			})
		}
	})
}
