package netguard

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"testing"
	"time"
)

// ErrNotHTTPS is returned for a URL that carries credentials but does not use
// https. The error never contains the URL: webhook paths, kubeconfig servers
// and issuer URLs can embed capability tokens.
var ErrNotHTTPS = errors.New("netguard: URL must use https")

// RequireHTTPS refuses every URL that is not an absolute https URL with a
// host. It is the shared rule for URLs an administrator enters that carry
// credentials (OIDC issuers, notification sinks, remote kubeconfig servers,
// the S3 audit endpoint): plain http is refused, with no opt-in.
//
// The only exception exists for in-package unit tests: inside a Go test
// binary (testing.Testing), http to a loopback IP literal is accepted so
// httptest.NewServer fakes keep working. A production binary always reports
// testing.Testing() == false, so it never takes that branch, and an http URL
// to any other host is refused in test binaries too.
func RequireHTTPS(raw string) error {
	return requireHTTPS(raw, testing.Testing())
}

func requireHTTPS(raw string, testBinary bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.Hostname() == "" {
		return ErrNotHTTPS
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if testBinary {
			if ip := net.ParseIP(u.Hostname()); ip != nil && ip.IsLoopback() {
				return nil
			}
		}
	}
	return ErrNotHTTPS
}

// HTTPSOnly wraps next so that every request, redirect hops and URLs learned
// from a remote document (OIDC discovery) included, must pass RequireHTTPS.
// A nil next uses http.DefaultTransport.
func HTTPSOnly(next http.RoundTripper) http.RoundTripper {
	if next == nil {
		next = http.DefaultTransport
	}
	return httpsOnly{next: next}
}

type httpsOnly struct{ next http.RoundTripper }

func (t httpsOnly) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL == nil {
		return nil, ErrNotHTTPS
	}
	if err := RequireHTTPS(req.URL.String()); err != nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, err
	}
	// The inner transport's error is returned as is, so callers that test
	// for netguard.ErrBlockedAddr or timeouts see the same error as before.
	return t.next.RoundTrip(req)
}

// HTTPSClient is HTTPClient whose transport also refuses any request that is
// not https (see HTTPSOnly). Use it for every client that sends credentials
// to an administrator-entered URL.
func HTTPSClient(timeout time.Duration, allow func(net.IP) bool) *http.Client {
	c := HTTPClient(timeout, allow)
	c.Transport = HTTPSOnly(c.Transport)
	return c
}
