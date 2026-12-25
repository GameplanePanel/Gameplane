package archive

import (
	"archive/tar"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const absLinkManifest = `{"formatVersion":1,"volumes":[{"logicalName":"world","folder":"volumes/world"}]}`

// An archive Gameplane made comes back with the absolute links of its server;
// unpacking and copying both keep them.
func TestGameplaneArchiveKeepsAbsoluteSymlink(t *testing.T) {
	root, res, err := unpackTar(t, []tarEnt{
		{name: ManifestName, body: absLinkManifest},
		{name: "volumes/world/a.txt", body: "a"},
		{name: "volumes/world/abs", typ: tar.TypeSymlink, link: "/home/steam/.steam"},
	}, UnpackOptions{})
	if err != nil {
		t.Fatalf("Unpack: %v", err)
	}
	if res.Kind != kindGameplane {
		t.Fatalf("kind = %q, want %q", res.Kind, kindGameplane)
	}

	targets := t.TempDir()
	dst := filepath.Join(targets, "world")
	if err := os.Mkdir(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := copyVolumes(root, targets, []string{"world"}, withAbsoluteLinks(true)); err != nil {
		t.Fatalf("copyVolumes: %v", err)
	}
	if got, err := os.Readlink(filepath.Join(dst, "abs")); err != nil || got != "/home/steam/.steam" {
		t.Fatalf("link = %q, %v, want /home/steam/.steam", got, err)
	}
}

// A kept absolute link is never followed: an entry below it is refused and
// nothing is written where it points.
func TestGameplaneArchiveNeverWritesThroughAbsoluteSymlink(t *testing.T) {
	outside := t.TempDir()
	_, _, err := unpackTar(t, []tarEnt{
		{name: ManifestName, body: absLinkManifest},
		{name: "volumes/world/abs", typ: tar.TypeSymlink, link: outside},
		{name: "volumes/world/abs/x", body: "x"},
	}, UnpackOptions{})
	if err == nil {
		t.Fatal("Unpack succeeded, want refusal of an entry below a symlink")
	}
	left, err := os.ReadDir(outside)
	if err != nil || len(left) != 0 {
		t.Fatalf("target of the link holds %v, %v, want nothing", left, err)
	}
}

// The folders the copy worker opens by path can never be absolute links, even
// in an archive that carries a manifest.
func TestGameplaneArchiveRefusesAbsoluteVolumeFolder(t *testing.T) {
	for _, name := range []string{"volumes", "volumes/world"} {
		_, _, err := unpackTar(t, []tarEnt{
			{name: ManifestName, body: absLinkManifest},
			{name: name, typ: tar.TypeSymlink, link: "/etc"},
		}, UnpackOptions{})
		if err == nil || !strings.Contains(err.Error(), "must be a directory") {
			t.Errorf("%s: error = %v, want a refusal of a link in place of the folder", name, err)
		}
	}
}

func TestCopyConfigAbsoluteLinks(t *testing.T) {
	for value, want := range map[string]bool{"": false, "false": false, "true": true} {
		cfg, err := copyConfigFromEnv(func(k string) string {
			switch k {
			case "ARCHIVE_COPY_VOLUMES":
				return "world"
			case "ARCHIVE_COPY_ABSOLUTE_LINKS":
				return value
			}
			return ""
		})
		if err != nil {
			t.Fatalf("copyConfigFromEnv: %v", err)
		}
		if cfg.AbsoluteLinks != want {
			t.Errorf("ARCHIVE_COPY_ABSOLUTE_LINKS=%q: AbsoluteLinks = %v, want %v", value, cfg.AbsoluteLinks, want)
		}
	}
}
