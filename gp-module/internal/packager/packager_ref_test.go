package packager

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The module name and the tag become part of the pushed reference, so both
// are checked before oras is looked up or run.
func TestPushOCI_RejectsUnsafeReferenceParts(t *testing.T) {
	for _, tc := range []struct {
		name, modName, version, tag, want string
	}{
		{"name with path", "evil/other-repo", "1.0.0", "", "module.yaml name"},
		{"name with tag", "game:latest", "1.0.0", "", "module.yaml name"},
		{"name with digest", "game@sha256", "1.0.0", "", "module.yaml name"},
		{"version with path", "game", "1.0.0/../x", "", "not a valid OCI tag"},
		{"flag tag with colon", "game", "1.0.0", "a:b", "not a valid OCI tag"},
		{"tag starting with dash", "game", "1.0.0", "-rf", "not a valid OCI tag"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			meta := "apiVersion: gameplane.local/module/v1\nname: \"" + tc.modName + "\"\nversion: \"" + tc.version + "\"\n"
			for file, content := range map[string]string{"module.yaml": meta, "template.yaml": "kind: GameTemplate\n", "README.md": "# Title\n"} {
				if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			// An empty PATH proves the refusal comes before the oras lookup.
			t.Setenv("PATH", "")
			_, err := PushOCI(PackageOptions{ModuleDir: dir, Registry: "localhost:5000", Tag: tc.tag})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("PushOCI err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestOCITagRegex(t *testing.T) {
	for tag, want := range map[string]bool{
		"1.0.0": true, "v1.2.3-rc.1": true, "latest": true, "_x": true,
		"": false, ".hidden": false, "a/b": false, "a:b": false, "a@b": false, "a b": false,
		strings.Repeat("a", 128): true, strings.Repeat("a", 129): false,
	} {
		if got := ociTagRegex.MatchString(tag); got != want {
			t.Errorf("ociTagRegex(%q) = %v, want %v", tag, got, want)
		}
	}
}
