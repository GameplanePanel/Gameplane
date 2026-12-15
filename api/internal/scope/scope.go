// Package scope centralizes namespace selection and validation for
// handlers that touch the Kubernetes API.
//
// Resolve answers one question: which namespace is this request for?
// It only validates that the requested namespace is on the configured
// allow-list (`gameplane-games` plus any `GAMEPLANE_EXTRA_NAMESPACES`).
// Whether the *caller* may act in that namespace is an authorization
// decision, made by the rbac middleware against the user's per-namespace
// permission bindings — not here.
//
// Never accept an un-validated namespace from a query string — that's
// CVE-bait. Everything goes through Resolve() or Allowed().
package scope

import (
	"errors"
	"net/http"
	"net/url"
	"os"
	"strings"
)

// DefaultNamespace is the primary namespace the API will operate in.
const DefaultNamespace = "gameplane-games"

// ControlPlaneNamespace is the namespace the operator runs in. Pods and
// Kubernetes events there are readable only by cluster administrators on the
// local cluster (see rbac.Middleware and handlers.MountPods). It is set once
// at startup by SetControlPlaneNamespace and is empty in tests that do not set it.
var ControlPlaneNamespace string

// SetControlPlaneNamespace records the operator's namespace. Call it once at
// startup, before the router serves requests.
func SetControlPlaneNamespace(ns string) {
	ControlPlaneNamespace = strings.TrimSpace(ns)
}

// AllowedNamespaces lists each configured namespace once, default first.
var AllowedNamespaces = configuredNamespaces(os.Getenv("GAMEPLANE_EXTRA_NAMESPACES"))

func configuredNamespaces(extra string) []string {
	out := []string{DefaultNamespace}
	for _, n := range strings.Split(extra, ",") {
		n = strings.TrimSpace(n)
		if n != "" && !contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// ErrForbiddenNamespace is returned when the requested namespace is
// not on the allow-list.
var ErrForbiddenNamespace = errors.New("namespace not permitted")

// ValidTargetQuery rejects ambiguous selectors before either authorization or
// dispatch. URL.Query silently discards malformed fields, which could turn a
// requested remote target into the default cluster or namespace.
func ValidTargetQuery(req *http.Request) bool {
	_, ok := targetQuery(req)
	return ok
}

func targetQuery(req *http.Request) (url.Values, bool) {
	if req == nil || req.URL == nil {
		return nil, false
	}
	q, err := url.ParseQuery(req.URL.RawQuery)
	if err != nil || len(q["cluster"]) > 1 || len(q["namespace"]) > 1 {
		return nil, false
	}
	for key := range q {
		if key != "cluster" && strings.EqualFold(key, "cluster") || key != "namespace" && strings.EqualFold(key, "namespace") {
			return nil, false
		}
	}
	return q, true
}

// OptionalVersion reads a single opaque selection. Only an absent header
// means the caller did not supply a precondition. A proxy can combine
// multiple fields into one comma-separated value, so refuse those too.
func OptionalVersion(req *http.Request, header string) (string, bool) {
	values := req.Header.Values(header)
	if len(values) == 0 {
		return "", true
	}
	if len(values) != 1 || values[0] == "" {
		return "", false
	}
	for _, c := range values[0] {
		if c < '!' || c > '~' || c == ',' {
			return "", false
		}
	}
	return values[0], true
}

// Resolve returns the namespace to use for this request. If the request
// has no `namespace` query param, DefaultNamespace is used. Any provided
// value must be on AllowedNamespaces. Per-caller authorization (which
// namespaces a user may act in) is enforced separately by the rbac
// middleware via the caller's permission bindings.
func Resolve(req *http.Request) (string, error) {
	q, ok := targetQuery(req)
	if !ok {
		return "", ErrForbiddenNamespace
	}
	requested := strings.TrimSpace(q.Get("namespace"))
	if requested == "" {
		return DefaultNamespace, nil
	}
	if !contains(AllowedNamespaces, requested) {
		return "", ErrForbiddenNamespace
	}
	return requested, nil
}

// Allowed reports whether ns is one of the namespaces the API will act
// in. Used when assigning per-namespace role bindings.
func Allowed(ns string) bool {
	return contains(AllowedNamespaces, ns)
}

func contains(ss []string, s string) bool {
	for _, v := range ss {
		if v == s {
			return true
		}
	}
	return false
}
