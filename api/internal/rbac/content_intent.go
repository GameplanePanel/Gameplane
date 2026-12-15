package rbac

import (
	"context"
	"sync/atomic"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

type contentIntentKey struct{}

// The stream validator starts before the handler parses the body. Publish the
// selected action once so every subsequent check uses the identical operation.
type contentIntent struct{ action atomic.Pointer[string] }

// BindContentIntent pins the operation selected by the install handler.
func BindContentIntent(ctx context.Context, action string) bool {
	switch action {
	case "content.install", "content.update", "content.installUrl":
	default:
		return false
	}
	intent, _ := ctx.Value(contentIntentKey{}).(*contentIntent)
	if intent == nil {
		return access.RuntimeFrom(ctx) == nil
	}
	return intent.action.CompareAndSwap(nil, &action)
}

func (intent *contentIntent) permits(ctx context.Context, prior, live access.Server, snap access.Snapshot) bool {
	action := intent.action.Load()
	if action == nil {
		return true
	}
	op := sa.Operation{Transport: "HTTP", Name: "POST /servers/{name}/mods/install"}
	b := access.Binding{Server: live, Snapshot: snap}
	return prior.SameContentPolicy(live) &&
		access.ContentDecision(ctx, b, *action, op, true, nil).Status == access.Permitted
}
