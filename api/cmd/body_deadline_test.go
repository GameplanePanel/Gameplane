package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// Report GP-03 (2026-11-30): the public API server had no deadline on request
// bodies, so a client that stalled mid-body held its connection for ever when
// no proxy in front enforced a timeout. These tests use real TCP connections,
// because the deadline is set on the connection.

const (
	bodyTestTotal = 200 * time.Millisecond
	bodyTestIdle  = time.Second
)

// bodyTestResult is what the handler saw: how much body it read, and the error
// that ended the read or the wait that followed it.
type bodyTestResult struct {
	read int
	err  error
}

// newBodyTestServer serves every path with a handler that reads the whole
// body, then keeps working for wait, behind bodyReadDeadline. A request that
// declares no body is not read at all, like a WebSocket or the SSE feed.
func newBodyTestServer(t *testing.T, wait time.Duration) (addr string, results chan bodyTestResult) {
	t.Helper()
	results = make(chan bodyTestResult, 1)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/refused" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var (
			data []byte
			err  error
		)
		if r.ContentLength != 0 {
			data, err = io.ReadAll(r.Body)
		}
		if err == nil {
			select {
			case <-r.Context().Done():
				err = r.Context().Err()
			case <-time.After(wait):
			}
		}
		results <- bodyTestResult{read: len(data), err: err}
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	server := httptest.NewServer(bodyReadDeadline(bodyTestTotal, bodyTestIdle)(handler))
	t.Cleanup(server.Close)
	return server.Listener.Addr().String(), results
}

// startBodyRequest sends the request line and headers for a body of length
// bytes and returns the connection, ready for the body.
func startBodyRequest(t *testing.T, addr, method, path string, length int) net.Conn {
	t.Helper()
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := fmt.Fprintf(conn, "%s %s HTTP/1.1\r\nHost: api\r\nContent-Length: %d\r\n\r\n", method, path, length); err != nil {
		t.Fatal(err)
	}
	return conn
}

func awaitBodyResult(t *testing.T, results <-chan bodyTestResult) bodyTestResult {
	t.Helper()
	select {
	case got := <-results:
		return got
	case <-time.After(10 * time.Second):
		t.Fatal("handler is still waiting for the request body")
		return bodyTestResult{}
	}
}

func TestBodyReadDeadline_StalledBodyIsCut(t *testing.T) {
	for name, path := range map[string]string{
		"ordinary request": "/servers",
		"large upload":     "/servers/a/files/upload",
	} {
		t.Run(name, func(t *testing.T) {
			addr, results := newBodyTestServer(t, 0)
			conn := startBodyRequest(t, addr, http.MethodPost, path, 10)
			if _, err := conn.Write([]byte("abc")); err != nil {
				t.Fatal(err)
			}
			// The client now sends nothing more and keeps the connection open.
			got := awaitBodyResult(t, results)
			if !errors.Is(got.err, os.ErrDeadlineExceeded) {
				t.Fatalf("stalled body ended with %v after %d bytes, want a read deadline error", got.err, got.read)
			}
		})
	}
}

func TestBodyReadDeadline_SteadyUploadOutlastsBothLimits(t *testing.T) {
	addr, results := newBodyTestServer(t, 0)
	const chunks = 15
	conn := startBodyRequest(t, addr, http.MethodPost, "/servers/a/files/upload", chunks)
	// 1.5 s in all: longer than the 200 ms ordinary limit and the 1 s idle
	// limit, but never idle for more than 100 ms.
	for range chunks {
		if _, err := conn.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	got := awaitBodyResult(t, results)
	if got.err != nil || got.read != chunks {
		t.Fatalf("steady upload read %d bytes, err %v; want %d bytes and no error", got.read, got.err, chunks)
	}
}

func TestBodyReadDeadline_HandlerOutlivesDeadlineAfterBody(t *testing.T) {
	for name, tc := range map[string]struct {
		method, path, body string
	}{
		"body fully read": {http.MethodPost, "/servers", "abc"},
		"no body":         {http.MethodGet, "/events", ""},
	} {
		t.Run(name, func(t *testing.T) {
			// The handler works for three times the body deadline.
			addr, results := newBodyTestServer(t, 3*bodyTestTotal)
			conn := startBodyRequest(t, addr, tc.method, tc.path, len(tc.body))
			if _, err := conn.Write([]byte(tc.body)); err != nil {
				t.Fatal(err)
			}
			got := awaitBodyResult(t, results)
			if got.err != nil {
				t.Fatalf("handler was interrupted after its body was read: %v", got.err)
			}
			if err := conn.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
				t.Fatal(err)
			}
			resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusNoContent {
				t.Fatalf("status = %d, want 204", resp.StatusCode)
			}
		})
	}
}

func TestBodyReadDeadline_RefusedRequestWithStalledBodyIsClosed(t *testing.T) {
	addr, _ := newBodyTestServer(t, 0)
	conn := startBodyRequest(t, addr, http.MethodPost, "/refused", 10)
	if _, err := conn.Write([]byte("abc")); err != nil {
		t.Fatal(err)
	}
	// Without the deadline the server waits for the rest of the body for ever.
	if err := conn.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	status, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("no answer while the body was stalled: %v", err)
	}
	if !strings.Contains(status, "401") {
		t.Fatalf("status line = %q, want 401", status)
	}
	// The server gives up on the unsent body and closes the connection.
	if _, err := io.Copy(io.Discard, reader); err != nil {
		t.Fatalf("connection was not closed by the server: %v", err)
	}
}
