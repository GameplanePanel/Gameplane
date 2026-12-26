package kube

import (
	"context"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// Wait briefly inside the existing tick deadline. Only waiters present
// BEFORE the live read begins may use its result. Joining an in-flight GET
// could otherwise reuse an observation from before a stream's current tick.
const streamScopeWindow = 25 * time.Millisecond

// Final event checks can queue behind other frames, so keep this window
// shorter than the periodic scope check window.
const eventScopeWindow = time.Millisecond

type streamScopeKey struct {
	pin       WorkloadClientPin
	namespace string
	window    time.Duration
}

type streamScopeBatch struct {
	key     streamScopeKey
	waiters int
	cancel  context.CancelFunc
	done    chan struct{}
	id      scope.WorkloadIdentity
}

// CurrentStreamScope checks the registration and namespace for a periodic
// stream check. Callers still reload their own session, server and grants.
// Admissions, ordinary requests and SQL transactions never join a batch.
func (p WorkloadClientPin) CurrentStreamScope(ctx context.Context, id scope.WorkloadIdentity) bool {
	return p.currentStreamScope(ctx, id, streamScopeWindow)
}

// CurrentEventScope lets concurrent SSE recipients await the same final
// scope lookup. Each recipient still rechecks its own policy and credentials.
func (p WorkloadClientPin) CurrentEventScope(ctx context.Context, id scope.WorkloadIdentity) bool {
	return p.currentStreamScope(ctx, id, eventScopeWindow)
}

func (p WorkloadClientPin) currentStreamScope(ctx context.Context, id scope.WorkloadIdentity, window time.Duration) bool {
	r := p.registry
	if ctx.Err() != nil || !id.Verified() || id.Namespace == "*" || !p.Current(r, id.Cluster) || r.streamLifetime.Err() != nil {
		return false
	}
	key := streamScopeKey{pin: p, namespace: id.Namespace, window: window}
	r.mu.Lock()
	b := r.streamScopes[key]
	if b == nil {
		b = &streamScopeBatch{key: key, done: make(chan struct{})}
		r.streamScopes[key] = b
		time.AfterFunc(window, b.check)
	}
	b.waiters++
	r.mu.Unlock()

	select {
	case <-b.done:
		return ctx.Err() == nil && r.streamLifetime.Err() == nil && b.id == id && p.Current(r, id.Cluster)
	case <-ctx.Done():
	case <-r.streamLifetime.Done():
	}
	r.mu.Lock()
	b.waiters--
	if b.waiters == 0 {
		if r.streamScopes[key] == b {
			delete(r.streamScopes, key)
		}
		if b.cancel != nil {
			b.cancel()
		}
	}
	r.mu.Unlock()
	return false
}

// The timer starts one service-owned read after enrollment closes.
// A group abandoned before then never allocates a lookup context.
func (b *streamScopeBatch) check() {
	key := b.key
	r := key.pin.registry
	defer close(b.done)
	r.mu.Lock()
	if r.streamScopes[key] != b {
		r.mu.Unlock()
		return
	}
	delete(r.streamScopes, key)
	ctx, cancel := context.WithCancel(r.streamLifetime)
	b.cancel = cancel
	r.mu.Unlock()
	defer cancel()
	if ctx.Err() != nil || !key.pin.Current(r, key.pin.cluster) {
		return
	}
	id, err := r.ResolveWorkloadScope(ctx, key.pin.cluster, key.namespace)
	if err == nil {
		b.id = id
	}
}
