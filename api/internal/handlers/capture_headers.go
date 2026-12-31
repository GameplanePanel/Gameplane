package handlers

import (
	"net/http"

	"k8s.io/apimachinery/pkg/util/validation"
)

// isDNS1123Label reports whether name is a valid DNS-1123 label (valid
// Kubernetes resource name component). Namespace and pod names flow into a
// constructed proxy URL, so both are validated against this rule before use
// to prevent SSRF injection.
func isDNS1123Label(name string) bool {
	return len(validation.IsDNS1123Label(name)) == 0
}

// proxyHeaderAllowlist is the set of request headers forwarded from the
// dashboard-facing API to the in-cluster agent for a capture
// download. Anything not in this set is dropped — most importantly Cookie,
// Authorization, and the CSRF header, which are user-session material the
// agent doesn't need.
var proxyHeaderAllowlist = map[string]bool{
	"Accept":            true,
	"Accept-Encoding":   true,
	"Range":             true,
	"If-None-Match":     true,
	"If-Modified-Since": true,
}

func copyProxyHeaders(dst, src http.Header) {
	for k, v := range src {
		if !proxyHeaderAllowlist[http.CanonicalHeaderKey(k)] {
			continue
		}
		dst[http.CanonicalHeaderKey(k)] = v
	}
}
