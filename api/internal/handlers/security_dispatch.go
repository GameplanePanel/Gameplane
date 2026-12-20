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
	cl := scope.RequestedCluster(r)
	forbidden := messages.New("server.security.forbidden", nil)
	pin, ok := pinPanelWorkload(ctx, k, cl)
	if !ok || desired == nil {
		return forbidden
	}
	ns := desired.GetNamespace()
	before, _ := securityOverrideValue(prior)
	after, _ := securityOverrideValue(desired)
	if securityValuesEqual(before, after) {
		return nil
	}
	b, bound := access.ServerFrom(ctx)
	if prior != nil {
		b, bound = boundWorkload(r, rt.Registry, k, ns, desired.GetName())
		if !bound || prior.GetName() != desired.GetName() || prior.GetNamespace() != ns ||
			prior.GetUID() != b.Server.Object.GetUID() || desired.GetUID() != prior.GetUID() {
			return forbidden
		}
	}
	if err := validateSecurityRootRule(ctx, rt.Registry, cl, desired, prior); err != nil {
		return err
	}
	if !pin.Current(rt.Registry, cl) {
		return forbidden
	}
	if prior != nil {
		switch settingsWriteStatus(ctx, k, b, desired, prior) {
		case http.StatusOK:
			if !pin.Current(rt.Registry, cl) {
				return forbidden
			}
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
	if !reflect.DeepEqual(checked.Object["spec"], desired.Object["spec"]) || !pin.Current(rt.Registry, cl) || ctx.Err() != nil {
		return forbidden
	}
	return nil
}
