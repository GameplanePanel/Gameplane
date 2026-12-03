package main

import (
	"errors"
	"io"
	"net/http"
	"time"
)

const (
	// bodyReadTimeout is how long a client has to send the whole body of an
	// ordinary request. It matches the 60 s request timeout: those bodies are
	// capped at 1 MiB by bodyLimit.
	bodyReadTimeout = 60 * time.Second
	// bodyIdleTimeout is the longest pause allowed between two reads of a large
	// upload's body. It matches nginx's client_body_timeout in front of the API,
	// and bounds a stalled client without limiting how long a transfer may take.
	bodyIdleTimeout = 60 * time.Second
)

// bodyReadDeadline bounds how long a client may take to send a request body,
// so a slow or stalled sender cannot hold a connection open for ever when the
// API is reached without a proxy that enforces its own body timeout.
// http.Server.ReadTimeout cannot do this: it is one deadline for the whole
// request, which would cut every large upload.
//
// Ordinary requests get total for the whole body. Large transfers
// (isLargeTransferPath) get idle between reads instead, renewed on every read,
// so an upload may take as long as it needs while data keeps arriving. Requests
// without a body (every WebSocket, the SSE feed, downloads) are left alone.
//
// The deadline is cleared once the body is fully read. net/http then watches
// the connection for a disconnect, and a deadline expiring during that watch
// would cancel the request context of a handler that is still working.
func bodyReadDeadline(total, idle time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Body == nil || req.Body == http.NoBody {
				next.ServeHTTP(w, req)
				return
			}
			body := &deadlineBody{ReadCloser: req.Body, rc: http.NewResponseController(w)}
			first := total
			if isLargeTransferPath(req.Method, req.URL.Path) {
				body.idle = idle
				first = idle
			}
			// Also bounds net/http's drain of a body the handler never read
			// (a request refused before its body, for example). A writer that
			// cannot set deadlines leaves the request unbounded, as before.
			_ = body.rc.SetReadDeadline(time.Now().Add(first))
			req.Body = body
			next.ServeHTTP(w, req)
		})
	}
}

// deadlineBody is a request body whose reads run under the connection's read
// deadline (see bodyReadDeadline).
type deadlineBody struct {
	io.ReadCloser
	rc *http.ResponseController
	// idle, when set, is renewed before every read; otherwise the deadline set
	// by bodyReadDeadline covers the whole body.
	idle time.Duration
	// err is the error that ended the body. It is returned again without a new
	// deadline, so a timed-out body stays timed out and the connection closes.
	err error
}

func (b *deadlineBody) Read(p []byte) (int, error) {
	if b.err != nil {
		return 0, b.err
	}
	if b.idle > 0 {
		_ = b.rc.SetReadDeadline(time.Now().Add(b.idle))
	}
	n, err := b.ReadCloser.Read(p)
	if err != nil {
		b.err = err
		if errors.Is(err, io.EOF) {
			_ = b.rc.SetReadDeadline(time.Time{})
		}
	}
	return n, err
}
