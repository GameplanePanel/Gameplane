package main

import (
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/handlers"
)

// latestAPIVersion is the newest version of the API that has an address. Raise
// it when the first route gets its own newer version, not earlier: a client must
// not use a version that has nothing of its own yet (docs/api-versioning.md).
const latestAPIVersion = 1

// versionedPath serves /api/v<n>/<route> as <route>, for every version up to
// latest, and records the version for the handlers. A route without a newer
// behaviour ignores it, so a later version runs the same code as v1.
// Permission, audit, timeout and body-limit code match on the raw paths, so the
// prefix is removed before any of it runs. Addresses that never get a version,
// and anything else, pass through unchanged, so the router answers them as it
// always has.
func versionedPath(latest int) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			version, prefix := requestedVersion(req.URL.Path, latest)
			if version == 0 {
				next.ServeHTTP(w, req)
				return
			}
			rest := req.URL.Path[len(prefix):]
			if versionless(rest) {
				next.ServeHTTP(w, req)
				return
			}
			rawRest := ""
			if raw := req.URL.RawPath; raw != "" {
				if !strings.HasPrefix(raw, prefix+"/") {
					next.ServeHTTP(w, req)
					return
				}
				rawRest = raw[len(prefix):]
			}
			// WithContext copies the request; copy the URL too, as
			// http.StripPrefix does, so the caller's keeps the versioned path.
			r2 := req.WithContext(handlers.WithAPIVersion(req.Context(), version))
			r2.URL = new(url.URL)
			*r2.URL = *req.URL
			r2.URL.Path = rest
			r2.URL.RawPath = rawRest
			next.ServeHTTP(w, r2)
		})
	}
}

// requestedVersion returns the version p asks for and its prefix, such as 1 and
// "/api/v1", or 0 when p names no version up to latest.
func requestedVersion(p string, latest int) (version int, prefix string) {
	for v := 1; v <= latest; v++ {
		if prefix := "/api/v" + strconv.Itoa(v); strings.HasPrefix(p, prefix+"/") {
			return v, prefix
		}
	}
	return 0, ""
}

// versionless reports whether p, the path after the version prefix, is an address that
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
