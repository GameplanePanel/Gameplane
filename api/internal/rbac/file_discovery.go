package rbac

import (
	"context"
	"fmt"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// fileDiscoveryProof ties the projected name, UID and write bit to the
// permission sources and exact workload client used by the single scan.
type fileDiscoveryProof struct {
	snapshot access.Snapshot
	registry *kube.Registry
	pin      kube.WorkloadClientPin
}

// CheckSFTPPolicy is the SQL-only handoff check for a targeted login.
// Current only reads the local bindings under the registry lock.
func (ref ServerRef) CheckSFTPPolicy(ctx context.Context, q db.Reader, userID int64, cluster, uid string) error {
	p := ref.proof
	if p == nil || p.snapshot.UserID != userID || ref.Cluster != cluster {
		return ErrFileAccessDenied
	}
	t := p.snapshot.Target
	if t.Cluster != cluster || t.RegistrationUID != uid || t.Namespace != ref.Namespace || t.Name != ref.Name || t.UID != ref.UID {
		return ErrFileAccessDenied
	}
	live, err := access.LoadIn(ctx, q, userID, t)
	if err != nil {
		return fmt.Errorf("recheck sftp server access: %w", err)
	}
	if !p.pin.Current(p.registry, cluster) || !p.snapshot.SameAuthority(live) {
		return ErrFileAccessDenied
	}
	return nil
}

// Both a targeted login and a root listing need the same reachable path,
// transport and server visibility. Write is a hint for the client only.
func (c *FileChecker) projectSFTPServer(ctx context.Context, pin kube.WorkloadClientPin, srv access.Server, snap access.Snapshot) (ServerRef, bool) {
	policy, ok := snap.FilePolicy(ctx, srv, true)
	if !ok {
		return ServerRef{}, false
	}
	t := snap.Target
	return ServerRef{UID: t.UID, Cluster: t.Cluster, Namespace: t.Namespace, Name: t.Name,
		CanUpload: policy.Reachable("files.upload", ".") && (policy.Reachable("files.create", ".") || policy.Reachable("files.write", ".")),
		proof:     &fileDiscoveryProof{snapshot: snap, registry: c.Runtime.Registry, pin: pin}}, true
}

// SFTPLoginTarget inspects only the exact namespace and server from the login.
// It never searches other namespaces if the default target is inaccessible.
func (c *FileChecker) SFTPLoginTarget(ctx context.Context, user *auth.User, cluster, ns, name string) (*ServerRef, error) {
	if user == nil || !scope.Allowed(ns) || name == "" || name == "*" {
		return nil, ErrFileAccessDenied
	}
	rt := c.Runtime
	if rt == nil {
		refs, err := c.VisibleServers(ctx, user, cluster)
		if err != nil {
			return nil, err
		}
		for i := range refs {
			if refs[i].Namespace == ns && refs[i].Name == name {
				return &refs[i], nil
			}
		}
		return nil, ErrFileAccessDenied
	}
	if rt.Registry == nil || rt.Store == nil {
		return nil, ErrFileAccessDenied
	}
	pin := rt.Registry.PinWorkloadClient(cluster)
	srv, err := rt.Resolve(ctx, cluster, ns, name)
	if err != nil || !pin.Current(rt.Registry, cluster) {
		return nil, ErrFileAccessDenied
	}
	snap, err := access.Load(ctx, rt.Store, user.ID, srv.Target)
	if err != nil {
		return nil, fmt.Errorf("load sftp login target: %w", err)
	}
	ref, ok := c.projectSFTPServer(ctx, pin, srv, snap)
	if !ok || !pin.Current(rt.Registry, cluster) {
		return nil, ErrFileAccessDenied
	}
	return &ref, nil
}

// One live GET per row catches deletion and replacement after LIST. Capture
// the exact scope before enumeration for the handoff check in visibleFileServers.
func (c *FileChecker) inspectSFTPInventory(ctx context.Context, pin kube.WorkloadClientPin, cluster string, scopes map[string]scope.WorkloadIdentity) ([]access.Server, error) {
	rt := c.Runtime
	var servers []access.Server
	for _, ns := range scope.AllowedNamespaces {
		id, err := rt.Registry.ResolveWorkloadScope(ctx, cluster, ns)
		if err != nil || !pin.Current(rt.Registry, cluster) {
			continue
		}
		scopes[ns] = id
		items, err := c.list.ListServers(ctx, cluster, ns)
		if err != nil {
			return nil, fmt.Errorf("list servers in %s: %w", ns, err)
		}
		for i := range items {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			srv, err := rt.InspectPinned(ctx, pin, id, &items[i])
			if err == nil {
				servers = append(servers, srv)
			}
		}
	}
	return servers, ctx.Err()
}

func (c *FileChecker) visibleFileServers(ctx context.Context, user *auth.User, cluster string) ([]ServerRef, error) {
	rt := c.Runtime
	if rt.Registry == nil || rt.Store == nil {
		return nil, ErrFileAccessDenied
	}
	pin := rt.Registry.PinWorkloadClient(cluster)
	if !pin.Current(rt.Registry, cluster) || pin.Client().Typed == nil || pin.Client().Dynamic == nil {
		return nil, scope.ErrForbiddenCluster
	}
	scopes := map[string]scope.WorkloadIdentity{}
	servers, err := c.inspectSFTPInventory(ctx, pin, cluster, scopes)
	if err != nil {
		return nil, err
	}
	targets := make([]access.Target, len(servers))
	for i := range servers {
		targets[i] = servers[i].Target
	}
	var snapshots []access.Snapshot
	if len(targets) > 0 && pin.Current(rt.Registry, cluster) {
		err = auth.ReadSFTPDiscovery(ctx, rt.Store, func(ctx context.Context, q db.Reader) error {
			items, err := access.LoadInventoryIn(ctx, q, user.ID, targets)
			if err != nil {
				return err
			}
			snapshots = items
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	// Recheck each inspected namespace after the first policy pass and
	// before using any result, including template suspensions.
	for ns, id := range scopes {
		current, err := rt.Registry.ResolveWorkloadScope(ctx, cluster, ns)
		if err != nil || current != id {
			delete(scopes, ns)
		}
	}
	var refs []ServerRef
	visible := targets[:0]
	for i, snap := range snapshots {
		if _, ok := scopes[snap.Target.Namespace]; !ok || !pin.Current(rt.Registry, cluster) {
			continue
		}
		if len(snap.Mismatches) > 0 {
			if err := snap.PersistSuspensions(ctx, rt.Store.DB); err != nil {
				return nil, err
			}
		}
		if ref, ok := c.projectSFTPServer(ctx, pin, servers[i], snap); ok {
			refs = append(refs, ref)
			visible = append(visible, snap.Target)
		}
	}

	// Reload only visible UIDs in the very same snapshot as the session.
	if caller, ok := auth.SFTPCallerFromContext(ctx); ok && caller.SessionID != 0 {
		err = auth.RevalidateSFTPDiscovery(ctx, func(ctx context.Context, q db.Reader, userID int64, cl, uid string) error {
			if userID != user.ID || cl != cluster {
				return auth.ErrCredentialSessionChanged
			}
			live, err := access.LoadInventoryIn(ctx, q, userID, visible)
			if err != nil {
				return err
			}
			kept := refs[:0]
			for i, ref := range refs {
				if live[i].Target.RegistrationUID == uid && ref.proof.snapshot.SameAuthority(live[i]) {
					kept = append(kept, ref)
				}
			}
			refs = kept
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	if !pin.Current(rt.Registry, cluster) {
		return nil, nil
	}
	return refs, nil
}
