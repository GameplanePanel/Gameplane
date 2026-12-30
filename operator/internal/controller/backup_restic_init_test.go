package controller

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestResticInitScript runs the script of the restic-init container against a
// stand-in restic that logs its calls and answers with the given exit codes.
func TestResticInitScript(t *testing.T) {
	const s3, sftp = "s3:https://s3.example.com/bucket/path", "sftp:user@host:/repo"
	tests := []struct {
		name, repo, init, cat string
		code                  int
		calls                 string
	}{
		{"new S3 bucket is created without reading it", s3, "0", "1", 0, "init"},
		{"existing S3 repository is opened", s3, "1", "0", 0, "init cat"},
		{"wrong password on S3 keeps its code", s3, "1", "12", 12, "init cat"},
		{"unusable S3 storage fails", s3, "1", "1", 1, "init cat init"},
		{"existing repository elsewhere is only read", sftp, "1", "0", 0, "cat"},
		{"missing repository elsewhere is created", sftp, "0", "10", 0, "cat init"},
		{"wrong password elsewhere keeps its code", sftp, "0", "12", 12, "cat"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			log := filepath.Join(dir, "calls")
			fake := "#!/bin/sh\necho \"$1\" >> \"$CALLS\"\ncase \"$1\" in init) exit " + tt.init + " ;; cat) exit " + tt.cat + " ;; esac\n"
			if err := os.WriteFile(filepath.Join(dir, "restic"), []byte(fake), 0o755); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", resticInitScript)
			cmd.Env = []string{"PATH=" + dir + ":" + os.Getenv("PATH"), "RESTIC_REPOSITORY=" + tt.repo, "CALLS=" + log}
			code := 0
			if out, err := cmd.CombinedOutput(); err != nil {
				var exit *exec.ExitError
				if !errors.As(err, &exit) {
					t.Fatalf("run: %v\n%s", err, out)
				}
				code = exit.ExitCode()
			}
			calls, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(strings.Fields(string(calls)), " "); code != tt.code || got != tt.calls {
				t.Fatalf("exit %d after %q, want %d after %q", code, got, tt.code, tt.calls)
			}
		})
	}
}
