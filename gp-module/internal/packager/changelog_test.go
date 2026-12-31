package packager

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/modulenotes"
)

func writeChangelog(t *testing.T, dir string) {
	t.Helper()
	data, err := modulenotes.Render([]modulenotes.Release{{Version: "1.0.0", Notes: "First version."}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, modulenotes.FileName), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCreateArchiveFromDirCarriesChangelog(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeModuleBase(t, dir)
	writeChangelog(t, dir)
	data, _, err := CreateArchiveFromDir(dir, PackageLimits{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"module.yaml", "template.yaml", "README.md", "changelog.yaml"}
	if got := archiveNames(t, data); !slices.Equal(got, want) {
		t.Fatalf("entries = %v, want %v", got, want)
	}
}

// TestPushOCI_PushesChangelogLayer records the arguments a stand-in oras gets.
func TestPushOCI_PushesChangelogLayer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in oras is a shell script")
	}
	bin, out := t.TempDir(), filepath.Join(t.TempDir(), "args")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + out + "'\n"
	if err := os.WriteFile(filepath.Join(bin, "oras"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	dir := t.TempDir()
	writeModuleBase(t, dir)
	if err := os.WriteFile(filepath.Join(dir, "module.yaml"), []byte("name: demo\nversion: 1.0.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeChangelog(t, dir)
	if _, err := PushOCI(PackageOptions{ModuleDir: dir, Registry: "localhost:5001"}); err != nil {
		t.Fatal(err)
	}
	args, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if want := "changelog.yaml:application/vnd.gameplane.module.changelog.v1+yaml"; !slices.Contains(strings.Split(string(args), "\n"), want) {
		t.Errorf("oras arguments have no %q:\n%s", want, args)
	}
}
