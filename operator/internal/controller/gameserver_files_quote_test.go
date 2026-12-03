package controller

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func TestShellSingleQuote(t *testing.T) {
	for in, want := range map[string]string{
		"/data/":           `'/data/'`,
		"/data/My Games/":  `'/data/My Games/'`,
		"/it's/":           `'/it'\''s/'`,
		"/a'; touch x; '/": `'/a'\''; touch x; '\''/'`,
	} {
		if got := shellSingleQuote(in); got != want {
			t.Errorf("shellSingleQuote(%q) = %s, want %s", in, got, want)
		}
	}
}

// A template mount path holding a single quote must stay one shell word:
// config-init copies into that directory and runs nothing from the path.
func TestBuildConfigInitContainer_MountPathQuoteIsNotExecuted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("config-init runs in Linux containers")
	}
	dir := t.TempDir()
	staging := filepath.Join(dir, "staging")
	marker := filepath.Join(dir, "injected")
	// Pasted between single quotes, this directory name closes the quoting,
	// runs touch in the working directory and reopens the quoting.
	data := filepath.Join(dir, "x'; touch "+filepath.Base(marker)+"; '")
	for _, path := range []string{staging, data} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(staging, "server.cfg"), []byte("cfg"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, withGroup := range []bool{false, true} {
		tmpl := &gameplanev1alpha1.GameTemplate{}
		tmpl.Spec.Storage.MountPath = data
		if withGroup {
			tmpl.Spec.Security = &gameplanev1alpha1.GameSecuritySpec{FSGroup: ptrTo(int64(os.Getgid()))}
		}
		c := buildConfigInitContainer("", tmpl)
		script := strings.ReplaceAll(c.Args[0], configFilesStagingPath, "'"+staging+"'")
		command := exec.CommandContext(t.Context(), "/bin/sh", "-c", script)
		command.Dir = dir
		if out, err := command.CombinedOutput(); err != nil {
			t.Fatalf("withGroup=%v: config-init: %v %s", withGroup, err, out)
		}
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatalf("withGroup=%v: the mount path was executed as shell (stat err %v)", withGroup, err)
		}
		if got, err := os.ReadFile(filepath.Join(data, "server.cfg")); err != nil || string(got) != "cfg" {
			t.Fatalf("withGroup=%v: config not copied into the quoted path: %q %v", withGroup, got, err)
		}
		if err := os.Remove(filepath.Join(data, "server.cfg")); err != nil {
			t.Fatal(err)
		}
	}
}
