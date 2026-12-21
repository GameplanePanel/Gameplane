package handlers

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/GameplanePanel/gameplane/api/internal/audit"
)

// Simulate a slow client. After accepting the first chunk, the transport
// cannot return until the handler interrupts its write.
type interruptedAuditDownload struct {
	http.ResponseWriter
	cancel    context.CancelFunc
	interrupt chan struct{}
}

func (w *interruptedAuditDownload) SetWriteDeadline(t time.Time) error {
	if !t.IsZero() && !t.After(time.Now()) {
		close(w.interrupt)
	}
	return nil
}

func (w *interruptedAuditDownload) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if err != nil {
		return n, err
	}
	if err := http.NewResponseController(w.ResponseWriter).Flush(); err != nil {
		return n, err
	}
	w.cancel()
	select {
	case <-w.interrupt:
		return n, nil
	case <-time.After(5 * time.Second):
		return n, errors.New("export failed to interrupt a stalled write")
	}
}

func TestAuditExportInterruptsStalledDownload(t *testing.T) {
	store := newTestStore(t)
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO audit_events(ts,actor,method,path,status,reason)
		VALUES ('2026-01-01T00:00:00Z','admin','POST','/servers',200,?)`,
		strings.Repeat("a", 24<<10)+"private-tail"); err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	a := audit.New(store)
	r.Use(middleware.Recoverer, audit.Middleware(a))
	MountAudit(r, a)
	for _, format := range []string{"csv", "json"} {
		t.Run(format, func(t *testing.T) {
			interrupt := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				ctx, cancel := context.WithCancel(req.Context())
				defer cancel()
				r.ServeHTTP(&interruptedAuditDownload{ResponseWriter: w, cancel: cancel, interrupt: interrupt}, req.WithContext(ctx))
			}))
			t.Cleanup(srv.Close)
			resp := auditGet(t, srv.URL+"/admin/audit/export?format="+format)
			defer resp.Body.Close()
			data, err := io.ReadAll(resp.Body)
			if !errors.Is(err, io.ErrUnexpectedEOF) || len(data) == 0 || bytes.Contains(data, []byte("private-tail")) {
				t.Fatalf("wanted an interrupted first chunk, got %d bytes and %v", len(data), err)
			}
			if !strings.Contains(resp.Header.Get("Cache-Control"), "no-store") {
				t.Fatal("audit download allowed caching")
			}
			select {
			case <-interrupt:
			default:
				t.Fatal("cancellation did not reach the response writer through audit middleware")
			}
		})
	}
}

func TestAuditExportFailsBeforeDownload(t *testing.T) {
	store := newTestStore(t)
	r := chi.NewRouter()
	MountAudit(r, audit.New(store))
	for _, key := range []string{"actor", "method", "status", "format"} {
		w := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/admin/audit/export?"+key+"=&"+key+"=other", nil)
		r.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest || w.Header().Get("Content-Disposition") != "" {
			t.Fatalf("duplicate %s started a download, HTTP %d", key, w.Code)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	for _, format := range []string{"csv", "json"} {
		w := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/admin/audit/export?format="+format, nil)
		r.ServeHTTP(w, req)
		if w.Code != http.StatusInternalServerError || w.Header().Get("Content-Disposition") != "" || strings.Contains(w.Body.String(), "database") {
			t.Fatalf("failed %s query started a download or leaked details: HTTP %d %q", format, w.Code, w.Body.String())
		}
	}
}
