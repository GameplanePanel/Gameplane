package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// No preview can confirm a grant until the current immutable scope has been
// verified. Distinguish an unreachable Kubernetes API from an absent,
// forbidden or replaced target; none of those conditions implies an empty scope.
var errWorkloadUnreachable = errors.New("current server counts are unknown because the workload identity could not be verified")

func resolveReviewedScope(ctx context.Context, resolver scope.WorkloadResolver, cluster, namespace string) (scope.WorkloadIdentity, error) {
	id, err := resolver.ResolveWorkloadScope(ctx, cluster, namespace)
	var network net.Error
	if errors.As(err, &network) || errors.Is(err, context.DeadlineExceeded) || apierrors.IsServiceUnavailable(err) || apierrors.IsServerTimeout(err) || apierrors.IsTimeout(err) {
		return scope.WorkloadIdentity{}, errWorkloadUnreachable
	}
	if err == nil && (!id.Verified() || id.Cluster != cluster || id.Namespace != namespace) {
		return scope.WorkloadIdentity{}, errScopeChanged
	}
	return id, err
}

func writeUnreachableScope(w http.ResponseWriter, req *http.Request) {
	contentType := "application/json"
	if httperr.WantsProblem(req) {
		contentType = "application/problem+json"
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(http.StatusServiceUnavailable)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type": "about:blank", "title": http.StatusText(http.StatusServiceUnavailable), "status": http.StatusServiceUnavailable,
		"detail": errWorkloadUnreachable.Error(), "args": map[string]string{"scopeInventory": "unknown"},
		"counts": map[string]scopeCount{"servers": observed(0, true)},
	})
}
