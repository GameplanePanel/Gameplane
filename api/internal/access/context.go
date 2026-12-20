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
	// ReadCurrent returns the exact server revision and policy rechecked for
	// detail and ownership candidate reads. Other routes check at dispatch.
	ReadCurrent func(context.Context) (Binding, bool)
}

// ServerView evaluates the caller's current visibility on the resolved server.
func (rt Runtime) ServerView(ctx context.Context, actor int64, s Server) (Binding, bool) {
	snap, err := Load(ctx, rt.Store, actor, s.Target)
	if err != nil {
		return Binding{}, false
	}
	return Binding{Server: s, Snapshot: snap}, snap.canViewServer(ctx, s)
}

func (s Snapshot) canViewServer(ctx context.Context, server Server) bool {
	view := Request{Action: "server.view", Operation: Projection("server.view")}
	return s.Decide(view, server.Gates(ctx)).Status == Permitted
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
