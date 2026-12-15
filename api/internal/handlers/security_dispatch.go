package handlers

import (
	"net/http"
	"reflect"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// The initial field checks precede provider reads and synchronous audit.
// Check the exact proposed override again at dispatch. A partial selection
// that would now preserve an omitted field cannot authorize its deletion.
func currentSecurityOverride(r *http.Request, k *kube.Client, desired, prior *unstructured.Unstructured) error {
	ctx := r.Context()
	rt := access.RuntimeFrom(ctx)
	if rt == nil || securityValuesEqual(securityBlock(desired), securityBlock(prior)) {
		return nil
	}
	forbidden := messages.New("server.security.forbidden", nil)
	if rt.Registry == nil || rt.Store == nil || k == nil || desired == nil || ctx.Err() != nil {
		return forbidden
	}
	cl, ns := scope.RequestedCluster(r), desired.GetNamespace()
	if err := validateSecurityRootRule(ctx, rt.Registry, cl, desired, prior); err != nil {
		return err
	}
	b, bound := access.ServerFrom(ctx)
	if prior != nil {
		if !bound {
			return forbidden
		}
		switch settingsWriteStatus(ctx, k, b, desired, prior) {
		case http.StatusOK:
			return nil
		case http.StatusConflict:
			return messages.New(httperr.IDConflictRetry, nil)
		default:
			return forbidden
		}
	}
	if bound && !settingsAuthorityCurrent(ctx, k, b) {
		return forbidden
	}
	actor, ok := currentPlacement(ctx, k, cl, desired)
	if !ok {
		return forbidden
	}
	checked := desired.DeepCopy()
	if err := validateSecurityOverride(auth.WithUser(ctx, actor), cl, ns, checked, nil); err != nil {
		return err
	}
	if !reflect.DeepEqual(checked.Object["spec"], desired.Object["spec"]) || ctx.Err() != nil {
		return forbidden
	}
	return nil
}
