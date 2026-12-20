package files

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// TestDeniedAtNamesBlockingEntry covers the delete refusal message: a
// permission error names the entry below the data root, the deepest entry
// wins, and other errors pass through unchanged.
func TestDeniedAtNamesBlockingEntry(t *testing.T) {
	inner := deniedAt(fmt.Errorf("open %q: %w", "playerdata", unix.EACCES), []string{"world"}, "playerdata")
	outer := deniedAt(inner, nil, "world")
	var d *deniedError
	if !errors.As(outer, &d) || d.path != "world/playerdata" {
		t.Fatalf("outer = %v, want the inner entry world/playerdata", outer)
	}
	if !errors.Is(outer, os.ErrPermission) {
		t.Error("deniedError must still be a permission error")
	}
	other := fmt.Errorf("stat: %w", unix.EIO)
	var wrapped *deniedError
	if got := deniedAt(other, nil, "world"); errors.As(got, &wrapped) || !errors.Is(got, unix.EIO) {
		t.Errorf("non-permission error wrapped: %v", got)
	}
	if deniedAt(nil, nil, "world") != nil {
		t.Error("nil error wrapped")
	}

	rec := httptest.NewRecorder()
	httpErr(rec, outer)
	if rec.Code != http.StatusForbidden || strings.TrimSpace(rec.Body.String()) != "permission denied: world/playerdata" {
		t.Errorf("response = %d %q", rec.Code, rec.Body.String())
	}
}
