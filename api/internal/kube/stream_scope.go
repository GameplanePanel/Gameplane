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

type streamScopeKey struct {
	pin       WorkloadClientPin
	namespace string
}

type streamScopeBatch struct {
	waiters int
	cancel  context.CancelFunc
	done    chan struct{}
	id      scope.WorkloadIdentity
}

// CurrentStreamScope checks the registration and namespace for a periodic
// stream check. Callers still reload their own session, server and grants.
// Admissions, ordinary requests and SQL transactions never join a batch.
func (p WorkloadClientPin) CurrentStreamScope(ctx context.Context, id scope.WorkloadIdentity) bool {
	r := p.registry
	if ctx.Err() != nil || !id.Verified() || id.Namespace == "*" || !p.Current(r, id.Cluster) || r.streamLifetime.Err() != nil {
		return false
	}
	key := streamScopeKey{pin: p, namespace: id.Namespace}
	r.mu.Lock()
	b := r.streamScopes[key]
	if b == nil {
		b = r.startStreamScopeLocked(key)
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
		b.cancel()
	}
	r.mu.Unlock()
	return false
}

func (r *Registry) startStreamScopeLocked(key streamScopeKey) *streamScopeBatch {
	lookup, cancel := context.WithCancel(r.streamLifetime)
	b := &streamScopeBatch{cancel: cancel, done: make(chan struct{})}
	r.streamScopes[key] = b
	time.AfterFunc(streamScopeWindow, func() { r.checkStreamScope(lookup, key, b) })
	return b
}

func (r *Registry) checkStreamScope(ctx context.Context, key streamScopeKey, b *streamScopeBatch) {
	defer b.cancel()
	defer close(b.done)
	r.mu.Lock()
	if r.streamScopes[key] != b {
		r.mu.Unlock()
		return
	}
	delete(r.streamScopes, key)
	r.mu.Unlock()
	if ctx.Err() != nil || !key.pin.Current(r, key.pin.cluster) {
		return
	}
	id, err := r.ResolveWorkloadScope(ctx, key.pin.cluster, key.namespace)
	if err == nil {
		b.id = id
	}
}
