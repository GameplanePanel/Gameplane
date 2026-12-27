// Package workerconn sends the first request to a freshly started archive
// worker (spec 041). The operator reports a worker ready as soon as its Pod
// is Ready, but the worker's ClusterIP Service only routes to it once its
// endpoints are published and programmed on the node. Do briefly retries
// failed dials while DNS and the Service catch up.
package workerconn

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	// RetryWindow bounds the interval for starting another dial.
	RetryWindow = 15 * time.Second
	// DialTimeout is the dial timeout for a transport handed to Do: a dropped
	// dial then fails early enough to be retried inside RetryWindow instead
	// of hanging for the kernel's connect timeout (about two minutes).
	DialTimeout = 5 * time.Second
	// RetryInterval is the pause between two attempts.
	RetryInterval = 250 * time.Millisecond
)

// ErrBuildRequest marks an error from newRequest: no request was sent.
var ErrBuildRequest = errors.New("build worker request")

// Do sends the request newRequest builds with ctx. It retries transient DNS
// lookup errors, refused connections and dial timeouts for up to RetryWindow.
// It reuses body only until the first byte has been read, so an upload
// is never sent twice. It returns the final attempt's error and wraps a
// request construction error in ErrBuildRequest.
func Do(
	ctx context.Context,
	send func(*http.Request) (*http.Response, error),
	newRequest func(ctx context.Context, body io.Reader) (*http.Request, error),
	body io.Reader,
) (*http.Response, error) {
	return do(ctx, send, newRequest, body, RetryWindow, RetryInterval)
}

func do(
	ctx context.Context,
	send func(*http.Request) (*http.Response, error),
	newRequest func(ctx context.Context, body io.Reader) (*http.Request, error),
	body io.Reader,
	window, interval time.Duration,
) (*http.Response, error) {
	var tracked *readTracker
	if body != nil {
		tracked = &readTracker{r: body}
	}
	deadline := time.Now().Add(window)
	for {
		var reqBody io.Reader
		if tracked != nil {
			reqBody = tracked
		}
		req, err := newRequest(ctx, reqBody)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrBuildRequest, err)
		}
		resp, err := send(req)
		if err == nil {
			return resp, nil
		}
		if !dialFailed(err) || (tracked != nil && tracked.read.Load()) || !time.Now().Add(interval).Before(deadline) {
			return nil, err
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, fmt.Errorf("%w (last attempt: %w)", ctx.Err(), err)
		case <-timer.C:
		}
	}
}

// A new Service can have a negative DNS entry or no endpoints yet. Never
// retry an error from an established connection, even if it wraps a DNS error.
func dialFailed(err error) bool {
	var op *net.OpError
	if errors.As(err, &op) {
		if op.Op != "dial" {
			return false
		}
		var dns *net.DNSError
		if op.Timeout() || (errors.As(op.Err, &dns) && (dns.IsNotFound || dns.IsTemporary)) {
			return true
		}
	}
	return errors.Is(err, syscall.ECONNREFUSED)
}

// readTracker records whether any byte of the body was read. It is not an
// io.Closer, so a failed attempt cannot close the caller's body.
type readTracker struct {
	r    io.Reader
	read atomic.Bool
}

func (t *readTracker) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if n > 0 {
		t.read.Store(true)
	}
	return n, err
}
