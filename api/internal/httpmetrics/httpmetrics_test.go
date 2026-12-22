package httpmetrics

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	_ "modernc.org/sqlite"
)

func isUpgrade(req *http.Request) bool { return req.Header.Get("Upgrade") != "" }

func testRouter() *chi.Mux {
	r := chi.NewRouter()
	r.Use(Middleware(isUpgrade), middleware.Recoverer)
	ok := func(http.ResponseWriter, *http.Request) {}
	r.Get("/plain", ok)
	r.Get("/panic", func(http.ResponseWriter, *http.Request) { panic("boom") })
	r.Route("/items", func(r chi.Router) {
		r.Get("/", ok)
		r.Get("/{name}", ok)
		r.Get("/{name}/missing", func(w http.ResponseWriter, req *http.Request) { http.NotFound(w, req) })
		r.Route("/{name}/sub", func(r chi.Router) {
			r.Post("/act", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusAccepted) })
		})
	})
	r.HandleFunc("/wild/*", ok)
	return r
}

func TestMiddlewareLabels(t *testing.T) {
	tests := []struct {
		name, method, path  string
		wantMethod, wantRou string
		wantCode            string
	}{
		{"plain", http.MethodGet, "/plain", "GET", "/plain", "200"},
		{"param", http.MethodGet, "/items/abc", "GET", "/items/{name}", "200"},
		{"subrouter root", http.MethodGet, "/items", "GET", "/items", "200"},
		{"nested subrouter", http.MethodPost, "/items/abc/sub/act", "POST", "/items/{name}/sub/act", "202"},
		{"handler 404", http.MethodGet, "/items/abc/missing", "GET", "/items/{name}/missing", "404"},
		{"root not found", http.MethodGet, "/nope-123", "GET", unmatched, "404"},
		{"subrouter not found", http.MethodGet, "/items/a/b/c", "GET", unmatched, "404"},
		{"root wrong method", http.MethodDelete, "/plain", "DELETE", unmatched, "405"},
		{"subrouter wrong method", http.MethodDelete, "/items/abc", "DELETE", unmatched, "405"},
		{"unknown method", "BREW", "/plain", otherMethod, unmatched, "405"},
		{"wildcard handler", http.MethodGet, "/wild/a/b", "GET", "/wild/*", "200"},
		{"panic", http.MethodGet, "/panic", "GET", "/panic", "500"},
	}
	r := testRouter()
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := requests.WithLabelValues(tc.wantMethod, tc.wantRou, tc.wantCode)
			before := testutil.ToFloat64(c)
			r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil))
			if got := testutil.ToFloat64(c) - before; got != 1 {
				t.Errorf("requests{%s,%s,%s} delta = %v, want 1", tc.wantMethod, tc.wantRou, tc.wantCode, got)
			}
			if v := testutil.ToFloat64(inFlight); v != 0 {
				t.Errorf("in flight = %v, want 0", v)
			}
		})
	}
}

func TestMiddlewareAbortedHandler(t *testing.T) {
	r := chi.NewRouter()
	r.Use(Middleware(isUpgrade))
	r.Get("/abort", func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	c := requests.WithLabelValues("GET", "/abort", "500")
	before := testutil.ToFloat64(c)
	func() {
		defer func() {
			err, _ := recover().(error)
			if !errors.Is(err, http.ErrAbortHandler) {
				t.Errorf("recovered %v, want ErrAbortHandler", err)
			}
		}()
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/abort", nil))
	}()
	if got := testutil.ToFloat64(c) - before; got != 1 {
		t.Errorf("aborted request delta = %v, want 1", got)
	}
	if v := testutil.ToFloat64(inFlight); v != 0 {
		t.Errorf("in flight = %v, want 0", v)
	}
}

func TestMiddlewareKeepsDeadlineAndFlush(t *testing.T) {
	r := chi.NewRouter()
	r.Use(Middleware(isUpgrade))
	errs := make(chan error, 2)
	r.Get("/flush", func(w http.ResponseWriter, _ *http.Request) {
		rc := http.NewResponseController(w)
		errs <- rc.SetReadDeadline(time.Now().Add(time.Minute))
		errs <- rc.Flush()
	})
	srv := httptest.NewServer(r)
	defer srv.Close()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/flush", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	_ = resp.Body.Close()
	for range 2 {
		if err := <-errs; err != nil {
			t.Errorf("response controller: %v", err)
		}
	}
}

func TestMiddlewareWebSocket(t *testing.T) {
	r := chi.NewRouter()
	r.Use(Middleware(isUpgrade))
	open := make(chan float64, 1)
	r.Get("/ws/{name}", func(w http.ResponseWriter, req *http.Request) {
		conn, err := websocket.Accept(w, req, nil)
		if err != nil {
			return
		}
		open <- testutil.ToFloat64(openStreams)
		_ = conn.Close(websocket.StatusNormalClosure, "")
	})
	c := requests.WithLabelValues("GET", "/ws/{name}", "101")
	before := testutil.ToFloat64(c)
	histograms := testutil.CollectAndCount(duration)
	srv := httptest.NewServer(r)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/ws/a", nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	if resp.Body != nil {
		_ = resp.Body.Close()
	}
	_, _, _ = conn.Read(ctx) // returns once the server closes
	if v := <-open; v != 1 {
		t.Errorf("open streams while serving = %v, want 1", v)
	}
	// Close does not wait for hijacked connections, so poll for the count.
	srv.Close()
	for testutil.ToFloat64(c) == before && ctx.Err() == nil {
		time.Sleep(10 * time.Millisecond)
	}
	if got := testutil.ToFloat64(c) - before; got != 1 {
		t.Errorf("websocket requests delta = %v, want 1", got)
	}
	if v := testutil.ToFloat64(openStreams); v != 0 {
		t.Errorf("open streams after close = %v, want 0", v)
	}
	if got := testutil.CollectAndCount(duration); got != histograms {
		t.Errorf("duration series = %d, want %d: streams are excluded", got, histograms)
	}
}

func TestRegisterTwice(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = db.Close() }()
	reg := prometheus.NewRegistry()
	register(reg, db, "v1")
	register(reg, db, "v1")

	mfs, err := reg.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	got := map[string]bool{}
	for _, mf := range mfs {
		got[mf.GetName()] = true
	}
	for _, name := range []string{"gameplane_api_build_info", "go_sql_open_connections", "go_sql_max_open_connections"} {
		if !got[name] {
			t.Errorf("missing %s", name)
		}
	}
}
