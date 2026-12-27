package kube

import (
	"context"
	"errors"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

// WalkInventory visits each object in one namespaced or cluster-scoped
// collection. An empty namespace denotes cluster-scoped resources. A false
// result without an error means visit stopped the scan deliberately. Callers
// requiring a complete snapshot must discard all rows on any error.
func WalkInventory(ctx context.Context, namespace string, pageSize int64,
	list func(context.Context, metav1.ListOptions) (*unstructured.UnstructuredList, error),
	visit func(*unstructured.Unstructured) bool,
) (bool, error) {
	opts := metav1.ListOptions{Limit: pageSize}
	tokens, names := map[string]bool{}, map[string]bool{}
	uids := map[types.UID]bool{}
	var revision string
	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		page, err := list(ctx, opts)
		if err != nil {
			// A missing optional CRD is meaningful only on the first page.
			if opts.Continue != "" && apierrors.IsNotFound(err) {
				return false, errors.New("inventory changed during enumeration")
			}
			return false, err
		}
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if page == nil {
			return false, errors.New("inventory page missing")
		}
		if n := page.GetRemainingItemCount(); n != nil && (*n < 0 || *n != 0 && page.GetContinue() == "") {
			return false, errors.New("inventory incomplete")
		}
		if opts.Continue == "" {
			revision = page.GetResourceVersion()
		} else if page.GetResourceVersion() != revision {
			return false, errors.New("inventory changed during enumeration")
		}
		for i := range page.Items {
			row := &page.Items[i]
			name, uid := row.GetName(), row.GetUID()
			if row.GetNamespace() != namespace || name == "" || name == "*" || names[name] || uid != "" && uids[uid] {
				return false, errors.New("invalid inventory identity")
			}
			names[name], uids[uid] = true, true
			if !visit(row) {
				return false, nil
			}
		}
		opts.Continue = page.GetContinue()
		if opts.Continue == "" {
			return true, nil
		}
		if tokens[opts.Continue] {
			return false, errors.New("inventory did not progress")
		}
		tokens[opts.Continue] = true
	}
}
