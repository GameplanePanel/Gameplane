package handlers

import (
	"context"
	"net/http"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// A handler and the middleware must use the same policy store and clients.
func mountedAccessRuntime(ctx context.Context, reg *kube.Registry, store *db.Store) *access.Runtime {
	rt := access.RuntimeFrom(ctx)
	u := auth.UserFromContext(ctx)
	if !accessRuntimeReady(rt) || rt.Registry != reg || rt.Store != store || u == nil || u.ID <= 0 || ctx.Err() != nil {
		return nil
	}
	return rt
}

// Verify the session before performing even the first discovery lookup.
func collectionAuthorized(w http.ResponseWriter, req *http.Request, reg *kube.Registry, store *db.Store) bool {
	ctx := req.Context()
	if auth.UserFromContext(ctx) == nil {
		httperr.WriteMessage(w, req, messages.New("server.common.unauthenticated", nil))
		return false
	}
	if mountedAccessRuntime(ctx, reg, store) == nil {
		return accountDenied(w, req)
	}
	if _, err := auth.WorkloadCredentialRole(ctx, store.DB); err != nil {
		return accountDenied(w, req)
	}
	return true
}

// A listing can span many pages or workloads. Keep the identity from before
// the first read and the authority used for each visible server. Multiple
// recoveries on one server share a single final policy check.
type collectionRead struct {
	rt    *access.Runtime
	k     *kube.Client
	pin   kube.WorkloadClientPin
	id    scope.WorkloadIdentity
	seen  map[string]access.Snapshot
	stale map[string]bool
	rows  map[string]string
}

func beginCollection(ctx context.Context, rt *access.Runtime, k *kube.Client, cl, ns string) *collectionRead {
	if k == nil || k.Dynamic == nil {
		return nil
	}
	return beginTypedCollection(ctx, rt, k, cl, ns)
}

// Fleet inventory can verify registration and typed resources even when
// a storage source is unavailable. Only a live reader of the verified
// scope may receive the corresponding availability issue.
func beginTypedCollection(ctx context.Context, rt *access.Runtime, k *kube.Client, cl, ns string) *collectionRead {
	if !accessRuntimeReady(rt) || k == nil || k.Typed == nil {
		return nil
	}
	pin := rt.Registry.PinWorkloadClient(cl)
	id, err := rt.Registry.ResolveWorkloadScope(ctx, cl, ns)
	if err != nil || pin.Client() != k || !pin.Current(rt.Registry, cl) || !id.Verified() || id.Cluster != cl || id.Namespace != ns {
		return nil
	}
	return &collectionRead{rt: rt, k: k, pin: pin, id: id, seen: map[string]access.Snapshot{}, stale: map[string]bool{}, rows: map[string]string{}}
}

// Bind the row internally even for failed restores whose server identity must
// never be shown. A contradictory second projection invalidates both versions.
func (c *collectionRead) record(obj *unstructured.Unstructured, s access.Snapshot) bool {
	if c == nil {
		return true
	} // Single-object or event projection.
	t := s.Target
	if obj == nil || obj.GetUID() == "" || t.UID == "" || t.Cluster != c.id.Cluster || t.Namespace != c.id.Namespace ||
		t.RegistrationUID != c.id.RegistrationUID || t.NamespaceUID != c.id.NamespaceUID {
		return false
	}
	row := string(obj.GetUID())
	if old := c.rows[row]; old != "" && old != t.UID {
		c.stale[old], c.stale[t.UID] = true, true
	}
	c.rows[row] = t.UID
	if old, ok := c.seen[t.UID]; ok && !old.SameAuthority(s) {
		c.stale[t.UID] = true
	}
	c.seen[t.UID] = s
	return !c.stale[t.UID]
}

func (c *collectionRead) current(ctx context.Context) (*auth.User, bool) {
	caller := auth.UserFromContext(ctx)
	if c == nil || caller == nil || !c.pin.Current(c.rt.Registry, c.id.Cluster) {
		return nil, false
	}
	actor, err := currentWorkloadRead(ctx, c.rt, c.k, c.id.Cluster, c.id.Namespace, workloadReadCheck{verify: func(target scope.WorkloadIdentity, q db.Reader) error {
		if target != c.id {
			return errScopeChanged
		}
		targets := make([]access.Target, 0, len(c.seen))
		for _, prior := range c.seen {
			targets = append(targets, prior.Target)
		}
		live, err := access.LoadInventoryIn(ctx, q, caller.ID, targets)
		if err != nil {
			return err
		}
		for _, s := range live {
			if !c.seen[s.Target.UID].SameAuthority(s) {
				c.stale[s.Target.UID] = true
			}
		}
		return nil
	}})
	return actor, err == nil && ctx.Err() == nil && c.pin.Current(c.rt.Registry, c.id.Cluster)
}

func (c *collectionRead) visible(uid string) bool {
	parent := c.rows[uid]
	return parent != "" && !c.stale[parent]
}

func (c *collectionRead) finish(ctx context.Context, list *unstructured.UnstructuredList) {
	// Kubernetes pagination metadata counts entries from the broader collection.
	list.SetRemainingItemCount(nil)
	list.SetContinue("")
	if _, ok := c.current(ctx); !ok {
		list.Items = []unstructured.Unstructured{}
		return
	}
	list.Items = slices.DeleteFunc(list.Items, func(obj unstructured.Unstructured) bool { return !c.visible(string(obj.GetUID())) })
}
