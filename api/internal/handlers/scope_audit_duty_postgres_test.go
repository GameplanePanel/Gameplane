//go:build postgres

package handlers

import (
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/audit"
)

func TestPostgresAuditDutyAndLargeCursors(t *testing.T) {
	store := newPostgresHandlerStore(t)
	// PostgreSQL infers an int4 parameter for the zero check unless it
	// is typed explicitly. Exercise real generated IDs beyond that range.
	if _, err := store.DB.ExecContext(t.Context(), "ALTER TABLE audit_events ALTER COLUMN id RESTART WITH 2147483648"); err != nil {
		t.Fatal(err)
	}
	auditDutyCases(t, store)

	// Panel review and scoped review have separate pagination queries.
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/admin/audit", nil)
	panel := audit.New(store)
	var before int64
	for range 2 {
		rows, err := panel.Page(req, 1, before)
		if err != nil || len(rows) != 1 || rows[0].ID <= math.MaxInt32 || (before != 0 && rows[0].ID >= before) {
			t.Fatalf("panel audit before %d: rows %+v, error %v", before, rows, err)
		}
		before = rows[0].ID
	}
}
