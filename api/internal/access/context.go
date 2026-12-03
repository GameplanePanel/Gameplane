package access

import "context"

type runtimeKey struct{}
type bindingKey struct{}

// WithRuntime binds the installation resolver to an authenticated request.
func WithRuntime(ctx context.Context, rt *Runtime) context.Context {
	return context.WithValue(ctx, runtimeKey{}, rt)
}

// RuntimeFrom returns the resolver used by resource collections.
func RuntimeFrom(ctx context.Context) *Runtime {
	rt, _ := ctx.Value(runtimeKey{}).(*Runtime)
	return rt
}

// Binding is a request-scoped resolution. Revalidate loads new policy and a
// fresh workload identity; no stream authorization is copied between ticks.
type Binding struct {
	Server     Server
	Snapshot   Snapshot
	Revalidate func(context.Context, int64) bool
}

// WithBinding attaches the live target and its policy snapshot to a request.
func WithBinding(ctx context.Context, b Binding) context.Context {
	return context.WithValue(ctx, bindingKey{}, b)
}

// ServerFrom returns the immutable target bound by incoming middleware.
func ServerFrom(ctx context.Context) (Binding, bool) {
	b, ok := ctx.Value(bindingKey{}).(Binding)
	return b, ok
}
