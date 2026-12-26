package audit

import (
	"context"
	"sync"

	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// Attribution is set from a resolved subject and an exact operation at the
// dispatch site. Multiple scopes or subjects make the event ineligible.
type Attribution struct {
	Scope              scope.WorkloadIdentity
	Operation, Subject string
	ServerUID          string
}
type attributionKey struct{}
type attributionHolder struct {
	mu        sync.Mutex
	value     Attribution
	ambiguous bool
}

func withAttribution(ctx context.Context) context.Context {
	return context.WithValue(ctx, attributionKey{}, &attributionHolder{})
}

// Attribute records a trusted scope for the audit middleware and synchronous writes.
func Attribute(ctx context.Context, id scope.WorkloadIdentity, operation, subject string) {
	attribute(ctx, Attribution{Scope: id, Operation: operation, Subject: subject})
}

// AttributeServer records a single verified GameServer UID for a redacted activity entry.
func AttributeServer(ctx context.Context, id scope.WorkloadIdentity, operation, subject, uid string) {
	if uid != "" {
		attribute(ctx, Attribution{Scope: id, Operation: operation, Subject: subject, ServerUID: uid})
	}
}

func attribute(ctx context.Context, next Attribution) {
	h, _ := ctx.Value(attributionKey{}).(*attributionHolder)
	if h == nil || !next.Scope.Verified() || next.Operation == "" || next.Subject == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.value.Operation != "" && h.value != next {
		h.ambiguous = true
	}
	h.value = next
}
func currentAttribution(ctx context.Context) Attribution {
	h, _ := ctx.Value(attributionKey{}).(*attributionHolder)
	if h == nil {
		return Attribution{}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ambiguous {
		return Attribution{}
	}
	return h.value
}
