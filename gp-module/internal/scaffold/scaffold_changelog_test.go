package scaffold

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/GameplanePanel/gameplane/modulenotes"
)

func TestScaffold_WritesFirstReleaseNote(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "my-game")
	res, err := Scaffold(Options{Name: "my-game", OutputDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, modulenotes.FileName))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != res.Files.ChangelogYAML {
		t.Error("the file and the returned contents differ")
	}
	log, err := modulenotes.Parse(data, "1.0.0")
	if err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	if !log.Has("1.0.0") || log.Releases[0].Important {
		t.Errorf("releases = %+v", log.Releases)
	}
}
