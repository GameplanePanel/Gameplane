package archive

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A plain archive whose files all sit in one folder keeps that folder and
// names it, so the user can choose at review what to do with it.
func TestUnpackPlainKeepsAndReportsTopFolder(t *testing.T) {
	ents := []tarEnt{
		{name: "world/", typ: tar.TypeDir},
		{name: "world/level.dat", body: "level"},
		{name: "world/region/r.0.0.mca", body: "region"},
	}
	root, res, err := unpackTar(t, ents, UnpackOptions{})
	if err != nil {
		t.Fatalf("Unpack: %v", err)
	}
	if res.Kind != kindPlain || res.TopFolder != "world" {
		t.Errorf("Kind = %q, TopFolder = %q, want plain and world", res.Kind, res.TopFolder)
	}
	for _, rel := range []string{"world/level.dat", "world/region/r.0.0.mca"} {
		if _, err := os.Stat(filepath.Join(root, "volumes", "data", filepath.FromSlash(rel))); err != nil {
			t.Errorf("%s not kept under the top folder: %v", rel, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "volumes", "data", "level.dat")); !os.IsNotExist(err) {
		t.Errorf("top folder was dropped while unpacking: %v", err)
	}
	if len(res.Volumes) != 1 || res.Volumes[0] != "data" {
		t.Errorf("Volumes = %v, want [data]", res.Volumes)
	}
}

func TestUnpackReportsNoTopFolder(t *testing.T) {
	t.Run("mixed top level", func(t *testing.T) {
		_, res, err := unpackTar(t, []tarEnt{{name: "world/a", body: "a"}, {name: "server.properties", body: "p"}}, UnpackOptions{})
		if err != nil {
			t.Fatalf("Unpack: %v", err)
		}
		if res.TopFolder != "" {
			t.Errorf("TopFolder = %q, want none", res.TopFolder)
		}
	})
	t.Run("single top-level file", func(t *testing.T) {
		_, res, err := unpackTar(t, []tarEnt{{name: "level.dat", body: "a"}}, UnpackOptions{})
		if err != nil {
			t.Fatalf("Unpack: %v", err)
		}
		if res.TopFolder != "" {
			t.Errorf("TopFolder = %q, want none", res.TopFolder)
		}
	})
	t.Run("gameplane archive", func(t *testing.T) {
		// One folder holds every file, as in a plain archive with a top folder.
		ents := []tarEnt{
			{name: ManifestName, body: gameplaneManifestDataLegacy},
			{name: "data/", typ: tar.TypeDir},
			{name: "data/level.dat", body: "lvl"},
		}
		_, res, err := unpackTar(t, ents, UnpackOptions{})
		if err != nil {
			t.Fatalf("Unpack: %v", err)
		}
		if res.Kind != kindGameplane || res.TopFolder != "" {
			t.Errorf("Kind = %q, TopFolder = %q, want gameplane and none", res.Kind, res.TopFolder)
		}
	})
}

func TestCopyConfigDropTopFolder(t *testing.T) {
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	cfg, err := copyConfigFromEnv(env(map[string]string{"ARCHIVE_COPY_VOLUMES": "data", "ARCHIVE_COPY_DROP_TOP_FOLDER": "world"}))
	if err != nil {
		t.Fatalf("copyConfigFromEnv: %v", err)
	}
	if cfg.DropTopFolder != "world" {
		t.Errorf("DropTopFolder = %q, want world", cfg.DropTopFolder)
	}
	if _, err := copyConfigFromEnv(env(map[string]string{"ARCHIVE_COPY_VOLUMES": "data,mods", "ARCHIVE_COPY_DROP_TOP_FOLDER": "world"})); err == nil {
		t.Error("two volumes with a top folder: want error")
	}
	for _, bad := range []string{".", "..", "a/b", `a\b`, "a\x00b", "../etc"} {
		if _, err := copyConfigFromEnv(env(map[string]string{"ARCHIVE_COPY_VOLUMES": "data", "ARCHIVE_COPY_DROP_TOP_FOLDER": bad})); err == nil {
			t.Errorf("folder %q: want error", bad)
		}
	}
}

// stagedTopFolder builds <staging>/unpacked/volumes/data/world with files and
// returns the staging directory.
func stagedTopFolder(t *testing.T) string {
	t.Helper()
	staging := t.TempDir()
	world := filepath.Join(staging, "unpacked", "volumes", "data", "world")
	if err := os.MkdirAll(filepath.Join(world, "region"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(world, "level.dat"), []byte("level"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(world, "region", "r.mca"), []byte("region"), 0o600); err != nil {
		t.Fatal(err)
	}
	return staging
}

func copyTargets(t *testing.T) (string, string) {
	t.Helper()
	targets := t.TempDir()
	data := filepath.Join(targets, "data")
	if err := os.Mkdir(data, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "old.txt"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	return targets, data
}

func TestRunCopyDropsTopFolder(t *testing.T) {
	staging := stagedTopFolder(t)
	targets, data := copyTargets(t)
	term := filepath.Join(t.TempDir(), "termination-log")
	var stderr bytes.Buffer
	code := runCopy(Options{TerminationLog: term}, gapEnv(map[string]string{
		"ARCHIVE_COPY_VOLUMES":         "data",
		"ARCHIVE_STAGING_DIR":          staging,
		"ARCHIVE_COPY_DROP_TOP_FOLDER": "world",
	}), &stderr, targets)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr %q", code, stderr.String())
	}
	if b, err := os.ReadFile(filepath.Join(data, "level.dat")); err != nil || string(b) != "level" {
		t.Errorf("level.dat at the top = %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(data, "region", "r.mca")); err != nil {
		t.Errorf("region/r.mca missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(data, "world")); !os.IsNotExist(err) {
		t.Errorf("top folder was copied too: %v", err)
	}
	if _, err := os.Stat(filepath.Join(data, "old.txt")); !os.IsNotExist(err) {
		t.Errorf("old contents were kept: %v", err)
	}
	raw, err := os.ReadFile(term)
	if err != nil {
		t.Fatal(err)
	}
	var res copyResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("termination message is not JSON: %v", err)
	}
	if res.Error != "" || len(res.CopiedVolumes) != 1 || res.CopiedVolumes[0] != "data" {
		t.Errorf("termination = %+v", res)
	}
}

func TestRunCopyKeepsTopFolderByDefault(t *testing.T) {
	staging := stagedTopFolder(t)
	targets, data := copyTargets(t)
	var stderr bytes.Buffer
	code := runCopy(Options{TerminationLog: filepath.Join(t.TempDir(), "termination-log")}, gapEnv(map[string]string{
		"ARCHIVE_COPY_VOLUMES": "data",
		"ARCHIVE_STAGING_DIR":  staging,
	}), &stderr, targets)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr %q", code, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(data, "world", "level.dat")); err != nil {
		t.Errorf("world/level.dat missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(data, "level.dat")); !os.IsNotExist(err) {
		t.Errorf("top folder was dropped without the choice: %v", err)
	}
}

func TestCopyTopFolderContentsRefusesBadSource(t *testing.T) {
	t.Run("missing folder", func(t *testing.T) {
		staging := stagedTopFolder(t)
		targets, data := copyTargets(t)
		copied, err := copyTopFolderContents(filepath.Join(staging, "unpacked"), targets, "data", "gone")
		if err == nil || !strings.Contains(err.Error(), `volume "data"`) || len(copied) != 0 {
			t.Fatalf("copied = %v, err = %v, want a failure for data", copied, err)
		}
		if _, err := os.Stat(filepath.Join(data, "old.txt")); err != nil {
			t.Errorf("target was changed before the source was checked: %v", err)
		}
	})
	t.Run("symlink", func(t *testing.T) {
		staging := stagedTopFolder(t)
		targets, _ := copyTargets(t)
		vol := filepath.Join(staging, "unpacked", "volumes", "data")
		if err := os.Symlink("world", filepath.Join(vol, "link")); err != nil {
			t.Fatal(err)
		}
		if _, err := copyTopFolderContents(filepath.Join(staging, "unpacked"), targets, "data", "link"); err == nil {
			t.Fatal("a symlinked top folder was copied")
		}
	})
	t.Run("regular file", func(t *testing.T) {
		staging := stagedTopFolder(t)
		targets, _ := copyTargets(t)
		vol := filepath.Join(staging, "unpacked", "volumes", "data")
		if err := os.WriteFile(filepath.Join(vol, "file"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := copyTopFolderContents(filepath.Join(staging, "unpacked"), targets, "data", "file"); err == nil {
			t.Fatal("a regular file was copied as the top folder")
		}
	})
}

func TestReceiveSummaryCarriesTopFolder(t *testing.T) {
	raw, err := json.Marshal(receiveSummary{Kind: kindPlain, TopFolder: "world"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"topFolder":"world"`) {
		t.Errorf("summary = %s, want topFolder", raw)
	}
	raw, err = json.Marshal(receiveSummary{Kind: kindPlain})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "topFolder") {
		t.Errorf("summary = %s, want no topFolder", raw)
	}
}
