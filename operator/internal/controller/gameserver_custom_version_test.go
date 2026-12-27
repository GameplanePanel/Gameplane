package controller

import (
	"errors"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/gameversion"
	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// mcCustomRule is a minecraft-java style customVersion block (spec 050):
// two loaders with their own env, release ranges with an open last entry
// and snapshot ranges.
func mcCustomRule() *gameplanev1alpha1.CustomVersionSpec {
	return &gameplanev1alpha1.CustomVersionSpec{
		DisplayName: "Custom version",
		Placeholder: "1.7.10",
		Pattern:     `^(1\.[0-9]{1,2}(\.[0-9]{1,2})?|[0-9]{2}w[0-9]{2}[a-z])$`,
		VersionEnv:  "VERSION",
		Loaders: []gameplanev1alpha1.CustomVersionLoader{
			{Loader: "vanilla", DisplayName: "Vanilla", Env: []corev1.EnvVar{{Name: "TYPE", Value: "VANILLA"}}},
			{Loader: "forge", DisplayName: "Forge", Env: []corev1.EnvVar{{Name: "TYPE", Value: "FORGE"}, {Name: "FORGE_VERSION", Value: "latest"}}},
		},
		Images: []gameplanev1alpha1.CustomVersionImage{
			{Below: "1.17", Image: "itzg/minecraft-server:java8"},
			{Below: "1.20.5", Image: "itzg/minecraft-server:java17"},
			{Image: "itzg/minecraft-server:java21"},
		},
		SnapshotImages: []gameplanev1alpha1.CustomVersionImage{
			{Below: "21w19", Image: "itzg/minecraft-server:java8"},
			{Image: "itzg/minecraft-server:java21"},
		},
	}
}

func mcCustomTemplate() *gameplanev1alpha1.GameTemplate {
	tmpl := mcModsTemplate()
	tmpl.Spec.CustomVersion = mcCustomRule()
	return tmpl
}

func customServer(version, loader string) *gameplanev1alpha1.GameServer {
	return &gameplanev1alpha1.GameServer{
		ObjectMeta: metav1.ObjectMeta{Name: "mc"},
		Spec: gameplanev1alpha1.GameServerSpec{
			CustomVersion: &gameplanev1alpha1.CustomVersionSelection{Version: version, Loader: loader},
		},
	}
}

func TestResolveVersion_Custom(t *testing.T) {
	ver, err := resolveVersion(customServer("1.7.10", "forge"), mcCustomTemplate())
	if err != nil {
		t.Fatalf("resolveVersion: %v", err)
	}
	if !ver.Custom {
		t.Error("Custom = false, want true")
	}
	if ver.ID != "1.7.10+forge" {
		t.Errorf("ID = %q, want 1.7.10+forge", ver.ID)
	}
	if ver.DisplayName != "1.7.10 · Forge" {
		t.Errorf("DisplayName = %q, want %q", ver.DisplayName, "1.7.10 · Forge")
	}
	if ver.Image != "itzg/minecraft-server:java8" {
		t.Errorf("Image = %q, want java8", ver.Image)
	}
	if ver.Loader != "forge" || ver.GameVersion != "1.7.10" {
		t.Errorf("Loader/GameVersion = %q/%q, want forge/1.7.10", ver.Loader, ver.GameVersion)
	}
	// The loader's env comes first, then <versionEnv>=<version>.
	want := []corev1.EnvVar{
		{Name: "TYPE", Value: "FORGE"},
		{Name: "FORGE_VERSION", Value: "latest"},
		{Name: "VERSION", Value: "1.7.10"},
	}
	if len(ver.Env) != len(want) {
		t.Fatalf("Env = %v, want %v", ver.Env, want)
	}
	for i := range want {
		if ver.Env[i].Name != want[i].Name || ver.Env[i].Value != want[i].Value {
			t.Errorf("Env[%d] = %s=%s, want %s=%s", i, ver.Env[i].Name, ver.Env[i].Value, want[i].Name, want[i].Value)
		}
	}
}

func TestResolveVersion_CustomDoesNotShareTemplateEnv(t *testing.T) {
	tmpl := mcCustomTemplate()
	ver, err := resolveVersion(customServer("1.12.2", "forge"), tmpl)
	if err != nil {
		t.Fatalf("resolveVersion: %v", err)
	}
	ver.Env[0].Value = "CHANGED"
	if got := tmpl.Spec.CustomVersion.Loaders[1].Env[0].Value; got != "FORGE" {
		t.Errorf("template loader env changed to %q; the entry must hold a copy", got)
	}
}

func TestResolveVersion_CustomImageRanges(t *testing.T) {
	tmpl := mcCustomTemplate()
	cases := []struct {
		version, image string
	}{
		{"1.16.5", "itzg/minecraft-server:java8"},
		{"1.17", "itzg/minecraft-server:java17"},
		{"1.20.4", "itzg/minecraft-server:java17"},
		{"1.20.5", "itzg/minecraft-server:java21"},
		{"1.21", "itzg/minecraft-server:java21"},
		{"20w45a", "itzg/minecraft-server:java8"},
		{"21w19a", "itzg/minecraft-server:java21"},
	}
	for _, c := range cases {
		t.Run(c.version, func(t *testing.T) {
			ver, err := resolveVersion(customServer(c.version, "vanilla"), tmpl)
			if err != nil {
				t.Fatalf("resolveVersion: %v", err)
			}
			if ver.Image != c.image {
				t.Errorf("Image = %q, want %q", ver.Image, c.image)
			}
		})
	}
}

func TestResolveVersion_CustomErrors(t *testing.T) {
	noSnapshots := mcCustomTemplate()
	noSnapshots.Spec.CustomVersion.SnapshotImages = nil
	boundedLast := mcCustomTemplate()
	boundedLast.Spec.CustomVersion.Images[2].Below = "2.0"
	noRule := mcModsTemplate()

	aliased := mcCustomTemplate()
	aliased.Spec.RCON = &gameplanev1alpha1.RCONSpec{PasswordEnv: "VERSION"}
	mixed := customServer("1.7.10", "forge")
	mixed.Spec.Version = "forge"

	cases := []struct {
		name    string
		tmpl    *gameplanev1alpha1.GameTemplate
		gs      *gameplanev1alpha1.GameServer
		wantErr error
	}{
		{"password alias", aliased, customServer("1.7.10", "forge"), gameversion.ErrInvalidRule},
		{"two selections", mcCustomTemplate(), mixed, gameversion.ErrInvalidRule},
		{"version off the pattern", mcCustomTemplate(), customServer("1.7.10-beta", "forge"), gameversion.ErrPattern},
		{"loader not offered", mcCustomTemplate(), customServer("1.7.10", "fabric"), gameversion.ErrLoader},
		{"snapshot with no snapshot images", noSnapshots, customServer("20w45a", "vanilla"), gameversion.ErrNoImage},
		{"last image range bounded", boundedLast, customServer("1.7.10", "forge"), gameversion.ErrInvalidRule},
		{"template has no rule", noRule, customServer("1.7.10", "forge"), gameversion.ErrNotSupported},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ver, err := resolveVersion(c.gs, c.tmpl)
			if !errors.Is(err, c.wantErr) {
				t.Fatalf("err = %v, want %v", err, c.wantErr)
			}
			if ver != nil {
				t.Errorf("ver = %+v, want nil on error", ver)
			}
			if !strings.Contains(err.Error(), c.gs.Spec.CustomVersion.Version) {
				t.Errorf("err %q does not name the typed version", err)
			}
		})
	}
}

func TestCustomVersionModVolumes(t *testing.T) {
	tmpl := mcCustomTemplate()
	gs := customServer("1.7.10", "forge")
	ver, err := resolveVersion(gs, tmpl)
	if err != nil {
		t.Fatalf("resolveVersion: %v", err)
	}
	key := gameversion.VolumeKey(gameversion.Selection{Version: "1.7.10", Loader: "forge"})
	if got := modVolumeKey(tmpl, ver); got != key {
		t.Fatalf("modVolumeKey = %q, want %q", got, key)
	}
	if got, want := modVolumeNameFor(tmpl, ver), "cmods-"+key; got != want {
		t.Errorf("modVolumeNameFor = %q, want %q", got, want)
	}
	if got, want := modPVCNameFor(gs, tmpl, ver), "mc-cmods-"+key; got != want {
		t.Errorf("modPVCNameFor = %q, want %q", got, want)
	}
	vol := modVolume(gs, tmpl, ver)
	if vol == nil || vol.PersistentVolumeClaim == nil || vol.PersistentVolumeClaim.ClaimName != "mc-cmods-"+key {
		t.Errorf("modVolume = %+v, want a claim on mc-cmods-%s", vol, key)
	}
	mount := modVolumeMount(tmpl, ver)
	if mount == nil || mount.MountPath != "/data/mods" || mount.Name != "cmods-"+key {
		t.Errorf("modVolumeMount = %+v, want cmods-%s at /data/mods", mount, key)
	}

	// A catalog entry with the same loader keeps its mods-<id> volume, so a
	// custom entry never reuses a catalog entry's mods.
	cat, err := resolveVersion(&gameplanev1alpha1.GameServer{
		ObjectMeta: metav1.ObjectMeta{Name: "mc"},
		Spec:       gameplanev1alpha1.GameServerSpec{Version: "1.21.4-forge"},
	}, tmpl)
	if err != nil {
		t.Fatalf("resolveVersion catalog: %v", err)
	}
	if got := modVolumeNameFor(tmpl, cat); got != "mods-1-21-4-forge" {
		t.Errorf("catalog modVolumeNameFor = %q, want mods-1-21-4-forge", got)
	}

	// Two custom versions get two volumes.
	other, err := resolveVersion(customServer("1.12.2", "forge"), tmpl)
	if err != nil {
		t.Fatalf("resolveVersion 1.12.2: %v", err)
	}
	if modVolumeNameFor(tmpl, other) == modVolumeNameFor(tmpl, ver) {
		t.Error("1.7.10+forge and 1.12.2+forge share a mod volume")
	}

	// A custom vanilla entry: the template's vanilla loader has a mods path,
	// so it gets a volume; drop it and there is none.
	noVanilla := mcCustomTemplate()
	delete(noVanilla.Spec.Capabilities.Mods.Loaders, "vanilla")
	van, err := resolveVersion(customServer("1.7.10", "vanilla"), noVanilla)
	if err != nil {
		t.Fatalf("resolveVersion vanilla: %v", err)
	}
	if got := modVolumeKey(noVanilla, van); got != "" {
		t.Errorf("modVolumeKey without a vanilla mods loader = %q, want empty", got)
	}
	if modVolume(gs, noVanilla, van) != nil {
		t.Error("modVolume without a vanilla mods loader is not nil")
	}
}

func TestArchiveGameVersionOlder_Custom(t *testing.T) {
	cases := []struct {
		archive, target string
		want            bool
	}{
		{"1.7.10+forge", "1.12.2+forge", true},
		{"1.12.2+forge", "1.7.10+forge", false},
		{"1.7.10+forge", "1.21.4-paper", true},
		{"1.21.4-paper", "1.21.4+forge", false},
		{"1.21.4+forge", "1.21.4-paper", false},
		{"1.7.10+neoforge", "1.7.10+forge", false},
		{"20w45a+vanilla", "1.21.4+vanilla", false},
		{"1.7.10+Forge", "1.12.2+forge", false},
	}
	for _, c := range cases {
		t.Run(c.archive+"_vs_"+c.target, func(t *testing.T) {
			if got := archiveGameVersionOlder(c.archive, c.target); got != c.want {
				t.Errorf("archiveGameVersionOlder(%q, %q) = %v, want %v", c.archive, c.target, got, c.want)
			}
		})
	}
}
