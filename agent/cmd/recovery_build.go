package main

import (
	"fmt"
	"io"
	"os"

	"github.com/GameplanePanel/gameplane/agent/internal/recoverybuild"
)

func recoveryBuild(args []string, stdout, stderr io.Writer, reportDir string) int {
	capture := len(args) == 2 && args[0] == "--capture-termination-log"
	terminationLog := capture || (len(args) == 2 && args[0] == "--termination-log")
	if !terminationLog && len(args) != 1 {
		_, _ = fmt.Fprintln(stderr, "usage: /agent recovery-build [--termination-log|--capture-termination-log] <primary-mount>")
		return 2
	}
	id, err := recoverybuild.Inspect(args[len(args)-1])
	if capture && err != nil {
		// A damaged install still needs a backup. Store no untrusted file
		// contents or guessed identity. Restore and live inspections report
		// inspection failures to their caller before any approval.
		_, _ = fmt.Fprintln(stderr, "installed game build unavailable at capture:", err)
		err = writeRecoveryReport(reportDir, "v1 unavailable")
	} else if err == nil && terminationLog {
		report := "v1"
		if id != "" {
			report += " " + id
		}
		err = writeRecoveryReport(reportDir, report)
	} else if err == nil && id != "" {
		_, err = fmt.Fprintln(stdout, id)
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func writeRecoveryReport(dir, report string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return root.WriteFile("termination-log", []byte(report+"\n"), 0o600)
}
