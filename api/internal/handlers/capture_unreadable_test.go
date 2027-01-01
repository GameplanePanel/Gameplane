package handlers

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

// A capture request whose server disappears or cannot be read leaves an audit
// row with the same status as its answer.
func TestCaptureServerUnreadableIsAuditedAndAnswered(t *testing.T) {
	const path = "/servers/alpha:capture-enable"
	for _, tc := range []struct {
		name, reason string
		err          error
		status       int
	}{
		{"server gone", "server_not_found", apierrors.NewNotFound(kube.GVRs["servers"].GroupResource(), "alpha"), http.StatusNotFound},
		{"read failed", "error", errors.New("connection refused"), http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newTestStore(t)
			h := &captureHandler{auditor: audit.New(store)}
			rr := httptest.NewRecorder()
			h.captureServerUnreadable(rr, httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, nil), path, "alpha", tc.err)
			if rr.Code != tc.status {
				t.Fatalf("status = %d, want %d; body=%s", rr.Code, tc.status, rr.Body)
			}
			var rows int
			if err := store.DB.QueryRowContext(t.Context(),
				`SELECT COUNT(*) FROM audit_events WHERE method='POST' AND path=? AND target='alpha' AND reason=? AND status=?`,
				path, tc.reason, tc.status).Scan(&rows); err != nil {
				t.Fatalf("read audit rows: %v", err)
			}
			if rows != 1 {
				t.Fatalf("audit rows = %d, want 1", rows)
			}
		})
	}
}
