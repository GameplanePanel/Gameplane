package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRecoveryBuildReportModes(t *testing.T) {
	for _, tc := range []struct {
		name, mode, marker, stdout, report string
		exit                               int
	}{
		{"live marker", "", "game-83", "marker:game-83\n", "", 0},
		{"live unsupported", "", "", "", "", 0},
		{"capture marker", "--capture-termination-log", "game-83", "", "v1 marker:game-83\n", 0},
		{"restore unsupported", "--termination-log", "", "", "v1\n", 0},
		{"capture unreadable", "--capture-termination-log", "invalid contents", "", "v1 unavailable\n", 0},
		{"restore unreadable", "--termination-log", "invalid contents", "", "", 1},
		{"live unreadable", "", "invalid contents", "", "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if tc.marker != "" {
				if err := os.WriteFile(filepath.Join(root, ".gameplane-build-id"), []byte(tc.marker), 0600); err != nil {
					t.Fatal(err)
				}
			}
			args := []string{root}
			if tc.mode != "" {
				args = append([]string{tc.mode}, args...)
			}
			reportDir := t.TempDir()
			var out, diag bytes.Buffer
			got := recoveryBuild(args, &out, &diag, reportDir)
			data, err := os.ReadFile(filepath.Join(reportDir, "termination-log"))
			if got != tc.exit || out.String() != tc.stdout || string(data) != tc.report || (err != nil && !os.IsNotExist(err)) {
				t.Fatalf("exit=%d, stdout=%q, report=%q (%v), stderr=%q", got, out.String(), data, err, diag.String())
			}
			if tc.marker == "invalid contents" && (diag.Len() == 0 || strings.Contains(diag.String(), tc.marker)) {
				t.Fatalf("unexpected diagnostic %q", diag.String())
			}
		})
	}
}
