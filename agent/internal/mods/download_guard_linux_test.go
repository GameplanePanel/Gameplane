package mods

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

const (
	guardURL     = "https://example.com/file.jar"
	guardPayload = "approved mod"
)

type guardBody struct {
	io.Reader
	closed bool
}

func (b *guardBody) Close() error {
	b.closed = true
	return nil
}

type guardReply struct {
	status int
	header http.Header
	url    string
	err    error
	cookie bool
	onGET  func()
}

func (r guardReply) requestURL() string {
	if r.url != "" {
		return r.url
	}
	return guardURL
}

func newGuardPublication(t *testing.T) modPublication {
	t.Helper()
	return modPublication{root: secRoot(t), name: "file.jar", exclusive: true}
}

func checkGuardFiles(t *testing.T, p modPublication, want string) {
	t.Helper()
	entries, err := fs.ReadDir(p.root.FS(), ".")
	if err != nil {
		t.Fatal(err)
	}
	if want == "" {
		if len(entries) != 0 {
			t.Fatalf("unexpected staged or published files: %v", entries)
		}
		return
	}
	if len(entries) != 1 || entries[0].Name() != p.name {
		t.Fatalf("expected only %s, found %v", p.name, entries)
	}
	got, err := p.root.ReadFile(p.name)
	if err != nil || string(got) != want {
		t.Fatalf("published bytes = %q, want %q (err %v)", got, want, err)
	}
}

// Each scripted reply permits exactly one GET. A retry must start with the
// previous response closed, no staged files, and the original deadline.
func guardDownloader(t *testing.T, p modPublication, replies ...guardReply) *handler {
	t.Helper()
	start := time.Now()
	calls := 0
	var previous *guardBody
	t.Cleanup(func() {
		if calls != len(replies) {
			t.Errorf("got %d GETs, want %d", calls, len(replies))
		}
		if previous != nil && !previous.closed {
			t.Error("last response body was not closed")
		}
	})
	transport := modTransportFunc(func(req *http.Request) (*http.Response, error) {
		if calls >= len(replies) {
			t.Fatalf("unexpected request %d", calls+1)
		}
		reply := replies[calls]
		calls++
		if previous != nil && !previous.closed {
			t.Fatal("previous response was left open across requests")
		}
		checkGuardFiles(t, p, "")
		if reply.cookie && req.Header.Get("Cookie") == "" {
			t.Fatal("expected a credentialed GET with a session cookie")
		}
		if req.Method != http.MethodGet || req.URL.String() != reply.requestURL() {
			t.Fatalf("request %d changed the expected GET or URL", calls)
		}
		if deadline, ok := req.Context().Deadline(); !ok || !deadline.Equal(start.Add(time.Minute)) {
			t.Fatalf("request %d lost the original download deadline", calls)
		}
		if reply.err != nil {
			return nil, reply.err
		}
		if reply.onGET != nil {
			reply.onGET()
		}
		content := "upstream error body"
		if reply.status == http.StatusOK {
			content = guardPayload
		}
		previous = &guardBody{Reader: strings.NewReader(content)}
		return &http.Response{Request: req, StatusCode: reply.status, Body: previous, Header: reply.header}, nil
	})
	return &handler{
		allowed: []string{"example.com"}, maxBytes: 1024,
		client: &http.Client{Timeout: time.Minute, Transport: transport},
	}
}

func TestModDownloadRetriesAnonymousGatewayFailure(t *testing.T) {
	for _, status := range []int{http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := newGuardPublication(t)
				h := guardDownloader(t, p, guardReply{status: status}, guardReply{status: http.StatusOK})
				start := time.Now()
				n, err := h.downloadInto(t.Context(), p, guardURL)
				if err != nil || n != int64(len(guardPayload)) {
					t.Fatalf("download returned %d bytes, err %v", n, err)
				}
				if elapsed := time.Since(start); elapsed != 250*time.Millisecond {
					t.Fatalf("retry elapsed %v, want 250ms", elapsed)
				}
				checkGuardFiles(t, p, guardPayload)
			})
		})
	}
}

func TestModDownloadRejectsWithoutPublishing(t *testing.T) {
	busy := guardReply{status: http.StatusServiceUnavailable}
	const redirected = "https://example.com/other.jar"
	for _, tc := range []struct {
		name    string
		replies []guardReply
	}{
		{name: "persistent", replies: []guardReply{busy, busy}},
		{name: "forbidden", replies: []guardReply{{status: http.StatusForbidden}}},
		{name: "missing", replies: []guardReply{{status: http.StatusNotFound}}},
		{name: "server error", replies: []guardReply{{status: http.StatusInternalServerError}}},
		{name: "rate limited", replies: []guardReply{{status: http.StatusTooManyRequests}}},
		{name: "insecure scheme", replies: []guardReply{{status: busy.status, url: "http://example.com/file.jar"}}},
		{name: "empty query", replies: []guardReply{{status: busy.status, url: guardURL + "?"}}},
		{name: "fragment", replies: []guardReply{{status: busy.status, url: guardURL + "#ref"}}},
		{name: "expired credential", replies: []guardReply{{status: http.StatusUnauthorized, url: guardURL + "?token=expired"}}},
		{name: "redirect to original URL", replies: []guardReply{
			{status: http.StatusFound, header: http.Header{"Location": {guardURL}}},
			busy,
		}},
		{name: "credentials", replies: []guardReply{{status: busy.status, url: "https://user:pass@example.com/file.jar"}}},
		{name: "query", replies: []guardReply{{status: busy.status, url: guardURL + "?token=private"}}},
		{name: "cookie", replies: []guardReply{{status: busy.status, cookie: true}}},
		{name: "retry after", replies: []guardReply{{status: busy.status, header: http.Header{"Retry-After": {"1"}}}}},
		{name: "redirect", replies: []guardReply{
			{status: http.StatusFound, header: http.Header{"Location": {redirected}}},
			{status: busy.status, url: redirected},
		}},
		{name: "transport", replies: []guardReply{{err: errors.New("connection failed")}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := newGuardPublication(t)
				h := guardDownloader(t, p, tc.replies...)
				rawURL := tc.replies[0].requestURL()
				if tc.replies[0].cookie {
					jar, err := cookiejar.New(nil)
					if err != nil {
						t.Fatal(err)
					}
					u, err := url.Parse(rawURL)
					if err != nil {
						t.Fatal(err)
					}
					jar.SetCookies(u, []*http.Cookie{{Name: "session", Value: "private"}})
					h.client.Jar = jar
				}
				if _, err := h.downloadInto(t.Context(), p, rawURL); err == nil {
					t.Fatal("download unexpectedly succeeded")
				}
				checkGuardFiles(t, p, "")
			})
		})
	}
}

func TestModDownloadCancelDuringBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newGuardPublication(t)
		h := guardDownloader(t, p, guardReply{status: http.StatusServiceUnavailable})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		start := time.Now()
		time.AfterFunc(125*time.Millisecond, cancel)
		if _, err := h.downloadInto(ctx, p, guardURL); !errors.Is(err, context.Canceled) {
			t.Fatalf("download during cancellation returned %v", err)
		}
		if elapsed := time.Since(start); elapsed != 125*time.Millisecond {
			t.Fatalf("download did not stop at cancellation, elapsed %v", elapsed)
		}
		checkGuardFiles(t, p, "")
	})
}

func TestModDownloadExclusiveDestination(t *testing.T) {
	for _, when := range []string{"preexisting", "during GET"} {
		t.Run(when, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := newGuardPublication(t)
				compete := func() {
					if err := p.root.WriteFile(p.name, []byte("other writer"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				var replies []guardReply
				if when == "preexisting" {
					compete()
				} else {
					replies = []guardReply{{status: http.StatusOK, onGET: compete}}
				}
				h := guardDownloader(t, p, replies...)
				if _, err := h.downloadInto(t.Context(), p, guardURL); !errors.Is(err, os.ErrExist) {
					t.Fatalf("exclusive download returned %v, want os.ErrExist", err)
				}
				checkGuardFiles(t, p, "other writer")
			})
		})
	}
}

func TestModDownloadSkipsAuthenticatedRequests(t *testing.T) {
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, guardURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp := &http.Response{StatusCode: http.StatusBadGateway, Request: req}
	if !retryModDownload(req.URL, resp) {
		t.Fatal("expected an anonymous GET to be eligible for retry")
	}
	for header, value := range map[string]string{"Cookie": "session=private", "Authorization": "Bearer private"} {
		req.Header.Set(header, value)
		if retryModDownload(req.URL, resp) {
			t.Errorf("GET with %s must not be retried", header)
		}
		req.Header.Del(header)
	}
}
