package addoninstall

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/GameplanePanel/gameplane/addon"
)

const (
	helmTimeout = 5 * time.Minute
	// stopDelay is what Helm gets to end by itself when the installer stops.
	stopDelay = 10 * time.Second
	// maxErrorBytes bounds the reason shown to the admin.
	maxErrorBytes = 1500
)

// Helm runs one install or upgrade of an add-on chart. attempt is unique to the
// call and is kept on the Helm revision it makes, as the label attemptLabel.
type Helm interface {
	Apply(ctx context.Context, n addon.Name, action addon.Action, attempt string, values map[string]any) error
}

// CLI runs the helm command on the charts of the installer's image, so the
// result is the release the documented command would have made.
type CLI struct {
	ChartsDir string
	Namespace string
	// NoWait returns once the objects exist, as the documented command does.
	// An upgrade of the main chart must not hang on one add-on's Pod.
	NoWait bool
}

// ChartFile is the packaged chart of an add-on below dir.
func ChartFile(dir string, n addon.Name) string {
	return filepath.Join(dir, addon.ChartName(n)+".tgz")
}

// Apply installs or upgrades the add-on and, unless NoWait is set, waits until
// its parts are ready.
func (c CLI) Apply(ctx context.Context, n addon.Name, action addon.Action, attempt string, values map[string]any) error {
	args := []string{
		"upgrade", addon.ChartName(n), ChartFile(c.ChartsDir, n),
		"--namespace", c.Namespace,
	}
	if !c.NoWait {
		args = append(args, "--wait", "--timeout", helmTimeout.String())
	}
	args = append(args, "--labels", attemptLabel+"="+attempt)
	if action == addon.ActionUpgrade {
		// The settings stay, and settings that are new in this version get
		// their default (FR-037).
		args = append(args, "--reset-then-reuse-values")
	} else {
		// "upgrade --install" also repeats a first install that failed.
		// The data an add-on takes over from the main release still carries the
		// labels of the program that wrote it. After Flux that is another one
		// than helm, and the API server then refuses the change unless it is
		// forced. Helm has checked before that the object is the add-on's.
		args = append(args, "--install", "--reset-values", "--values", "-", "--server-side=true", "--force-conflicts")
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		return fmt.Errorf("encode values: %w", err)
	}

	// The program is fixed and no shell is involved. The arguments are the
	// ones above: names from the list of add-ons and the installer's own
	// namespace. The admin's answers go in as values on standard input.
	cmd := exec.CommandContext(ctx, "helm")
	cmd.Args = append(cmd.Args, args...)
	cmd.Env = os.Environ()
	cmd.Stdin = bytes.NewReader(encoded)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = stopDelay
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("helm stopped: %w", ctx.Err())
		}
		if reason := helmReason(stderr.String()); reason != "" {
			return errors.New(reason)
		}
		return fmt.Errorf("run helm: %w", err)
	}
	return nil
}

// helmReason is Helm's own error without the warnings it logs before it.
func helmReason(stderr string) string {
	reason := strings.TrimSpace(stderr)
	if strings.HasPrefix(reason, "Error: ") {
		reason = strings.TrimPrefix(reason, "Error: ")
	} else if i := strings.LastIndex(reason, "\nError: "); i >= 0 {
		reason = reason[i+len("\nError: "):]
	}
	if len(reason) > maxErrorBytes {
		reason = strings.ToValidUTF8(reason[:maxErrorBytes], "") + "…"
	}
	return reason
}
