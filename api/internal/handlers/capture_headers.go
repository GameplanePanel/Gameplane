package handlers

import (
	"net/http"
)

// ---------- SSRF-safe agent proxy helpers (mirrors ws/dialer.go; kept
// unexported and duplicated here since dialer.go's equivalents are
// unexported and this package cannot import them) ----------

// isDNS1123Label reports whether name is a valid DNS-1123 label (valid
// Kubernetes resource name component). Namespace and pod names flow into a
// constructed proxy URL, so both are validated against this rule before use
// to prevent SSRF injection. A label must consist of lower-case alphanumerics
// and hyphens, start and end with an alphanumeric, and be at most 63
// characters long.
func isDNS1123Label(name string) bool {
	if len(name) == 0 || len(name) > 63 {
		return false
	}
	for i, r := range name {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
		if i == 0 || i == len(name)-1 {
			if r == '-' {
				return false
			}
		}
	}
	return true
}

// proxyHeaderAllowlist is the set of request headers forwarded from the
// dashboard-facing API to the in-cluster agent. Anything not in this
// set is dropped — most importantly Cookie, Authorization, and the CSRF
// header, which are user-session material the agent doesn't need.
var proxyHeaderAllowlist = map[string]bool{
	"Accept":            true,
	"Accept-Encoding":   true,
	"Range":             true,
	"If-None-Match":     true,
	"If-Modified-Since": true,
}

// responseHeaderDenylist strips hop-by-hop and auth-adjacent response
// headers from the agent before passing the body through to the browser.
var responseHeaderDenylist = map[string]bool{
	"Set-Cookie":         true,
	"Www-Authenticate":   true,
	"Proxy-Authenticate": true,
	"Connection":         true,
	"Keep-Alive":         true,
	"Transfer-Encoding":  true,
	"Upgrade":            true,
	// The API's own browser security headers (secureHeaders in cmd/main.go)
	// must survive the proxy: a misbehaving agent may not relax the CSP,
	// framing or sniffing rules, open CORS, or redirect the browser.
	"Content-Security-Policy":             true,
	"Content-Security-Policy-Report-Only": true,
	"X-Frame-Options":                     true,
	"X-Content-Type-Options":              true,
	"Strict-Transport-Security":           true,
	"Referrer-Policy":                     true,
	"Permissions-Policy":                  true,
	"Access-Control-Allow-Origin":         true,
	"Access-Control-Allow-Credentials":    true,
	"Access-Control-Allow-Headers":        true,
	"Access-Control-Allow-Methods":        true,
	"Access-Control-Expose-Headers":       true,
	"Location":                            true,
	"Refresh":                             true,
}

func copyProxyHeaders(dst, src http.Header) {
	for k, v := range src {
		if !proxyHeaderAllowlist[http.CanonicalHeaderKey(k)] {
			continue
		}
		dst[http.CanonicalHeaderKey(k)] = v
	}
}

func copyResponseHeaders(dst, src http.Header) {
	for k, v := range src {
		if responseHeaderDenylist[http.CanonicalHeaderKey(k)] {
			continue
		}
		dst[http.CanonicalHeaderKey(k)] = v
	}
}
