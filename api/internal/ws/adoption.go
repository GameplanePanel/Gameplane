package ws

import (
	"context"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// AdoptionSource identifies one namespace scanned by the startup leader.
// The sweep pins this scope before listing candidates, then checks it again
// before reading a manifest and committing each adoption.
type AdoptionSource struct {
	Registry *kube.Registry
	Pin      kube.WorkloadClientPin
	Workload scope.WorkloadIdentity
}

// Current excludes request credentials, stale registrations and replacements.
func (s AdoptionSource) Current(ctx context.Context) bool {
	id := s.Workload
	_, mcp := auth.MCPTokenFromContext(ctx)
	_, sftp := auth.SFTPCallerFromContext(ctx)
	_, bound := rbac.BoundServerIdentity(ctx)
	if ctx.Err() != nil || auth.UserFromContext(ctx) != nil || mcp || sftp || bound || access.RuntimeFrom(ctx) != nil ||
		s.Registry == nil || !id.Verified() || id.Namespace == "*" || !s.Pin.Current(s.Registry, id.Cluster) {
		return false
	}
	now, err := s.Registry.ResolveWorkloadScope(ctx, id.Cluster, id.Namespace)
	return err == nil && now == id && s.Pin.Current(s.Registry, id.Cluster)
}

// AdoptionManifestLimit permits one lookahead byte to reject oversized files.
const AdoptionManifestLimit = (64 << 10) + 1

// ReadAdoptionManifest is the leader's only file operation. A request with
// missing middleware never acquires this authority through ordinary reads.
func (c *AgentClient) ReadAdoptionManifest(ctx context.Context, source AdoptionSource, name, uid, path string) ([]byte, error) {
	if uid == "" || c.gateway == nil || c.gateway.registry != source.Registry || !source.Current(ctx) {
		return nil, rbac.ErrServerIdentityChanged
	}
	read := agentRead{
		target:  agentTarget{name: name, namespace: source.Workload.Namespace, uid: uid},
		cluster: source.Workload.Cluster, registration: source.Workload.RegistrationUID,
		client: source.Pin.Client(), current: source.Current,
	}
	return c.readFile(ctx, read, path, AdoptionManifestLimit)
}
