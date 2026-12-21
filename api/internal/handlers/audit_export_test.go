package handlers

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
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

func TestAuditExportLiteralCSV(t *testing.T) {
	a := audit.New(newTestStore(t))
	// Keep the actual middleware fallback to the request's name parameter.
	h := audit.Middleware(a)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	cases := []struct{ target, want string }{
		{"staging-2", "staging-2"},
		{"=total", "[text] =total"},
		{" +delta", "[text]  +delta"},
		{"-draft", "[text] -draft"},
		{"@player", "[text] @player"},
		{"\tname", "[text] \tname"},
		{"\rname", "[text] \rname"},
		{"\nname", "[text] \nname"},
		{"\ufeff\u00a0＝name", "[text] \ufeff\u00a0＝name"},
		{"＋name", "[text] ＋name"},
		{"－name", "[text] －name"},
		{"＠name", "[text] ＠name"},
		{"[text] =total", "[text] [text] =total"},
		{"one,\"two\"\n@three", "one,\"two\"\n@three"},
	}
	for _, tc := range cases {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/servers?name="+url.QueryEscape(tc.target), nil)
		h.ServeHTTP(httptest.NewRecorder(), req)
	}
	r := chi.NewRouter()
	MountAudit(r, a)
	download := func(format string) *bytes.Buffer {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/admin/audit/export?format="+format, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s export returned HTTP %d", format, w.Code)
		}
		return w.Body
	}
	rows, err := csv.NewReader(download("csv")).ReadAll()
	if err != nil || len(rows) != len(cases)+1 || len(rows[0]) != 9 {
		t.Fatalf("CSV rows = %d, error = %v", len(rows), err)
	}
	var events []audit.Event
	if err := json.NewDecoder(download("json")).Decode(&events); err != nil || len(events) != len(cases) {
		t.Fatalf("JSON events = %d, error = %v", len(events), err)
	}
	for i, tc := range cases {
		if row := rows[i+1]; row[5] != tc.want || row[6] != "403" || events[i].Target != tc.target {
			t.Fatalf("target %q: CSV row %q, JSON target %q", tc.target, row, events[i].Target)
		}
	}
}
