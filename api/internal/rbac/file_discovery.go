package rbac

import (
	"context"
	"errors"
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
	client   *kube.Client
}

// CheckSFTPPolicy is a SQL-only handoff check for discovery and targeted
// login. Registry.Get only reads the local client pointer under its lock.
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
	current, ok := p.registry.Get(cluster)
	if !ok || current != p.client || !p.snapshot.SameAuthority(live) {
		return ErrFileAccessDenied
	}
	return nil
}

func (c *FileChecker) visibleFileServers(ctx context.Context, user *auth.User, cluster string) ([]ServerRef, error) {
	rt := c.Runtime
	if rt.Registry == nil || rt.Store == nil {
		return nil, ErrFileAccessDenied
	}
	k, ok := rt.Registry.Get(cluster)
	if !ok || k == nil || k.Typed == nil || k.Dynamic == nil {
		return nil, scope.ErrForbiddenCluster
	}
	var refs []ServerRef
	var registration string
	scopes := map[string]scope.WorkloadIdentity{}
	for _, ns := range scope.AllowedNamespaces {
		id, err := rt.Registry.ResolveWorkloadScope(ctx, cluster, ns)
		if err != nil {
			continue
		}
		if registration == "" {
			registration = id.RegistrationUID
		}
		if id.RegistrationUID != registration {
			continue
		}
		items, err := c.list.ListServers(ctx, cluster, ns)
		if err != nil {
			return nil, fmt.Errorf("list servers in %s: %w", ns, err)
		}
		for i := range items {
			obj := &items[i]
			if obj.GetDeletionTimestamp() != nil {
				continue
			}
			srv, err := rt.Inspect(ctx, cluster, ns, obj)
			if err != nil || srv.Target.RegistrationUID != id.RegistrationUID || srv.Target.NamespaceUID != id.NamespaceUID {
				continue
			}
			snap, err := access.Load(ctx, rt.Store, user.ID, srv.Target)
			if err != nil {
				return nil, fmt.Errorf("load file permissions for %s/%s: %w", ns, obj.GetName(), err)
			}
			policy, ok := snap.FilePolicy(ctx, srv, true)
			if !ok {
				continue
			}
			scopes[ns] = id
			refs = append(refs, ServerRef{UID: srv.Target.UID, Cluster: cluster, Namespace: ns, Name: obj.GetName(),
				CanUpload: policy.Reachable("files.upload", ".") && (policy.Reachable("files.create", ".") || policy.Reachable("files.write", ".")),
				proof:     &fileDiscoveryProof{snapshot: snap, registry: rt.Registry, client: k}})
		}
	}

	// Pin once per contributing namespace after the entire inventory has
	// been scanned. Never perform workload lookups inside a SQL transaction.
	for ns, id := range scopes {
		current, err := rt.Registry.ResolveWorkloadScope(ctx, cluster, ns)
		if err != nil || current != id {
			delete(scopes, ns)
		}
	}
	filter := func(ctx context.Context, q db.Reader, userID int64, cl, uid string) error {
		kept := refs[:0]
		for _, ref := range refs {
			if _, ok := scopes[ref.Namespace]; !ok {
				continue
			}
			if err := ref.CheckSFTPPolicy(ctx, q, userID, cl, uid); err != nil {
				if errors.Is(err, ErrFileAccessDenied) {
					continue
				}
				return err
			}
			kept = append(kept, ref)
		}
		refs = kept
		return nil
	}

	var err error
	if caller, ok := auth.SFTPCallerFromContext(ctx); ok && caller.SessionID != 0 {
		err = auth.RevalidateSFTPDiscovery(ctx, filter)
	} else {
		err = auth.ReadSFTPDiscovery(ctx, rt.Store, func(ctx context.Context, q db.Reader) error {
			return filter(ctx, q, user.ID, cluster, registration)
		})
	}
	if err != nil {
		return nil, err
	}
	if current, ok := rt.Registry.Get(cluster); !ok || current != k {
		return nil, nil
	}
	return refs, nil
}
