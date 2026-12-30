package main

import (
	"net/http"
	"net/url"
	"path"
	"strings"
)

// apiV1Prefix is the version prefix. Every public route also answers under it;
// the unprefixed addresses stay and mean v1.
const apiV1Prefix = "/api/v1"

// versionedPath serves /api/v1/<route> as <route>. Permission, audit, timeout
// and body-limit code match on the raw paths, so the prefix is removed before
// any of it runs. Addresses that never get a version, and anything else, pass
// through unchanged, so the router answers them as it always has.
func versionedPath(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if !strings.HasPrefix(req.URL.Path, apiV1Prefix+"/") {
			next.ServeHTTP(w, req)
			return
		}
		rest := req.URL.Path[len(apiV1Prefix):]
		if versionless(rest) {
			next.ServeHTTP(w, req)
			return
		}
		rawRest := ""
		if raw := req.URL.RawPath; raw != "" {
			if !strings.HasPrefix(raw, apiV1Prefix+"/") {
				next.ServeHTTP(w, req)
				return
			}
			rawRest = raw[len(apiV1Prefix):]
		}
		// Copy the request and URL as http.StripPrefix does, so the caller's
		// request keeps the versioned path.
		r2 := new(http.Request)
		*r2 = *req
		r2.URL = new(url.URL)
		*r2.URL = *req.URL
		r2.URL.Path = rest
		r2.URL.RawPath = rawRest
		next.ServeHTTP(w, r2)
	})
}

// versionless reports whether p, the path after apiV1Prefix, is an address that
// never gets a version. The comparison uses the cleaned path, so a spelling such
// as //readyz or /x/../readyz cannot slip past it; the caller forwards the
// unclean path unchanged.
func versionless(p string) bool {
	clean := path.Clean(p)
	if clean == "/healthz" || clean == "/readyz" || clean == "/shares" ||
		clean == "/auth/oidc" || clean == "/sftp/v1" || clean == "/api" {
		return true
	}
	for _, prefix := range []string{"/readyz", "/shares", "/auth/oidc", "/sftp/v1", "/api"} {
		if strings.HasPrefix(clean, prefix+"/") {
			return true
		}
	}
	return false
}
