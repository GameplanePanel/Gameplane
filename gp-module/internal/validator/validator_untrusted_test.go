package validator

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/gp-module/internal/scaffold"
)

func scaffoldModule(t *testing.T) string {
	t.Helper()
	modDir := filepath.Join(t.TempDir(), "my-game")
	if _, err := scaffold.Scaffold(scaffold.Options{Name: "my-game", DisplayName: "My Game", Archetype: "steamcmd", OutputDir: modDir}); err != nil {
		t.Fatalf("scaffold: %v", err)
	}
	return modDir
}

// validate runs in CI on modules from untrusted pull requests: a symbolic
// link must be refused, never followed to a file outside the module.
func TestValidateDirectory_RejectsSymlink(t *testing.T) {
	modDir := scaffoldModule(t)
	outside := filepath.Join(t.TempDir(), "secret.yaml")
	if err := os.WriteFile(outside, []byte("token: secret-value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(modDir, "template.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(modDir, "template.yaml")); err != nil {
		t.Skipf("symlink not supported on this platform: %v", err)
	}
	report, err := ValidateDirectory(modDir, ValidateOptions{})
	if err == nil || report != nil {
		t.Fatalf("ValidateDirectory = %+v, %v; want the symbolic link refused", report, err)
	}
	if !strings.Contains(err.Error(), "symbolic link") || strings.Contains(err.Error(), "secret-value") {
		t.Fatalf("error %q must name the link and never show the target's content", err)
	}
}

// A file over the read limit is refused instead of being loaded whole.
func TestValidateDirectory_RejectsOversizedFile(t *testing.T) {
	modDir := scaffoldModule(t)
	big, err := os.Create(filepath.Join(modDir, "notes.txt"))
	if err != nil {
		t.Fatal(err)
	}
	// A sparse file: the size is over the limit without writing the bytes.
	if err := big.Truncate(maxModuleFileSize + 1); err != nil {
		t.Fatal(err)
	}
	if err := big.Close(); err != nil {
		t.Fatal(err)
	}
	if report, err := ValidateDirectory(modDir, ValidateOptions{}); err == nil || report != nil {
		t.Fatalf("ValidateDirectory = %+v, %v; want the oversized file refused", report, err)
	}
}

// homepage is shown as a link: only https without credentials is accepted.
func TestValidateDirectory_HomepageScheme(t *testing.T) {
	homepageLine := regexp.MustCompile(`(?m)^homepage:.*\n`)
	for homepage, wantFinding := range map[string]bool{
		"https://example.com/game":             false,
		"http://example.com/game":              true,
		"javascript://example.com/%0Aalert(1)": true,
		"file://host/etc/passwd":               true,
		"https://user:pass@example.com/":       true,
	} {
		t.Run(homepage, func(t *testing.T) {
			modDir := scaffoldModule(t)
			path := filepath.Join(modDir, "module.yaml")
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			text := homepageLine.ReplaceAllString(string(data), "") + "homepage: \"" + homepage + "\"\n"
			if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
			report, err := ValidateDirectory(modDir, ValidateOptions{})
			if err != nil {
				t.Fatalf("ValidateDirectory: %v", err)
			}
			found := false
			for _, f := range report.Findings {
				if f.Field == "homepage" && f.Level == SeverityError {
					found = true
				}
			}
			if found != wantFinding {
				t.Fatalf("homepage %q: error finding = %v, want %v (findings %+v)", homepage, found, wantFinding, report.Findings)
			}
		})
	}
}
