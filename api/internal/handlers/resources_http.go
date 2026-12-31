package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	kubejson "sigs.k8s.io/json"

	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// resolveNS validates the namespace query parameter and writes a 403
// response when the caller is not permitted to use it. ok=false means
// the caller should stop processing and return.
func resolveNS(w http.ResponseWriter, req *http.Request) (string, bool) {
	ns, err := scope.Resolve(req)
	if err != nil {
		httperr.Write(w, req, err)
		return "", false
	}
	return ns, true
}

// resolveCluster validates the ?cluster= query param and returns the target
// cluster's client. ok=false means a response was already written; stop.
func resolveCluster(w http.ResponseWriter, req *http.Request, reg *kube.Registry) (*kube.Client, bool) {
	id, err := scope.ResolveCluster(req, reg)
	if err != nil {
		httperr.Write(w, req, err)
		return nil, false
	}
	c, ok := reg.Get(id)
	if !ok {
		httperr.Write(w, req, scope.ErrForbiddenCluster)
		return nil, false
	}
	return c, true
}

// rejectRemoteCluster answers 501 Not Implemented for a request carrying a
// non-local `?cluster=` selector, for handlers that hold a bare *kube.Client
// (the LOCAL/home cluster only) instead of a cluster-dispatch *kube.Registry —
// MountModIDs, MountModUpdates and MountRegistry. These routes serve only the
// home cluster until a cross-cluster agent exists to serve them on a remote
// cluster, so 501 (with a readable reason) is the honest answer.
//
// The guard must also stay in place for correctness: rbac.Middleware
// (api/internal/rbac/rbac.go) authorizes namespaced permissions against
// whatever `?cluster=` the caller supplies, so without it a user bound only
// to a registered REMOTE cluster could pass `?cluster=<remote>` to satisfy
// that check while still reaching the LOCAL cluster's same-named GameServer
// here. See ws.rejectRemoteCluster for the WS-side twin of this guard.
// Returns true if the request was rejected (caller must stop processing).
func rejectRemoteCluster(w http.ResponseWriter, req *http.Request) bool {
	if isRemoteCluster(req) {
		httperr.WriteRemoteClusterNotImplemented(w)
		return true
	}
	return false
}

// isRemoteCluster reports whether req carries a `?cluster=` selector naming
// a cluster other than the home cluster (scope.DefaultCluster). An absent or
// blank selector means the home cluster.
func isRemoteCluster(req *http.Request) bool {
	c := strings.TrimSpace(req.URL.Query().Get("cluster"))
	return c != "" && c != scope.DefaultCluster
}

func cluster(gvr schema.GroupVersionResource) bool {
	return gvr.Resource == "gametemplates"
}

// maxBodyBytes caps request body size in JSON decoders. CRD objects
// we accept are far smaller than this; exceeding it indicates abuse.
const maxBodyBytes = 1 << 20 // 1 MiB

func decode(r io.ReadCloser) (*unstructured.Unstructured, error) {
	defer func() { _ = r.Close() }()
	data, err := io.ReadAll(io.LimitReader(r, maxBodyBytes+1))
	if err != nil {
		var oversized *http.MaxBytesError
		if errors.As(err, &oversized) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, apierrors.NewBadRequest("invalid resource body")
		}
		return nil, fmt.Errorf("read resource: %w", err)
	}
	if len(data) > maxBodyBytes {
		return nil, apierrors.NewBadRequest("resource exceeds request size limit")
	}
	if !utf8.Valid(data) {
		return nil, apierrors.NewBadRequest("resource must be UTF-8 JSON")
	}
	// Match the dynamic client's integer representation. Decoding Kubernetes
	// generations and retention values as floats can lose identity or turn an
	// unchanged field into an apparent change to the pruning policy.
	var raw map[string]any
	problems, err := kubejson.UnmarshalStrict(data, &raw, kubejson.DisallowDuplicateFields)
	if err != nil {
		return nil, apierrors.NewBadRequest("invalid resource JSON")
	}
	if len(problems) != 0 {
		return nil, apierrors.NewBadRequest("a resource field was supplied more than once")
	}
	if raw == nil {
		return nil, apierrors.NewBadRequest("a resource object is required")
	}
	// GetAnnotations and GetLabels silently return nil for a malformed
	// entry. Reject it before normalizing protected keys or comparing
	// visible changes so a bad value cannot erase a whole field group.
	for _, field := range []string{"annotations", "labels"} {
		if _, _, err := unstructured.NestedStringMap(raw, "metadata", field); err != nil {
			return nil, apierrors.NewBadRequest("invalid resource metadata")
		}
	}
	return &unstructured.Unstructured{Object: raw}, nil
}

func writeOrErr(w http.ResponseWriter, req *http.Request, v any, err error) {
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	writeJSON(w, v)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// writeJSONCreated sets the JSON Content-Type header before writing a 201
// Created status code. net/http snapshots response headers at WriteHeader
// time, so Content-Type must be set first — calling WriteHeader directly
// and then writeJSON leaves the body sniffed as text/plain.
func writeJSONCreated(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(v)
}
