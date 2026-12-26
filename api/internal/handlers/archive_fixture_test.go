package handlers

import (
	"context"
	"net/http"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// Archived children need a verifiable parent even when the test concerns
// only a receiver, worker or audit failure. Preserve explicit parent fixtures.
func archiveObjects(objects []runtime.Object) []runtime.Object {
	child := false
	for _, object := range objects {
		switch object.GetObjectKind().GroupVersionKind().Kind {
		case "GameServer":
			return objects
		case "Backup", "Restore":
			child = true
		}
	}
	if child {
		return append(objects, newUploadServerFixture(nil))
	}
	return objects
}

type archiveTestHandler struct {
	*backupArchiveHandler
	rt    *access.Runtime
	actor *auth.User
}

func archiveFixture(t *testing.T, store *db.Store, h *backupArchiveHandler) *archiveTestHandler {
	t.Helper()
	reg := h.reg
	if remote, ok := reg.Get("remote"); ok {
		reg.Set(scope.DefaultCluster, fleetTestClient(fleetObject("Cluster", "", "remote", "remote-generation")))
		reg.SetWithUID("remote", "remote-generation", remote)
	}
	for _, id := range reg.IDs() {
		k, _ := reg.Get(id)
		seedWorkloadNamespaces(t, k, id)
	}
	rt := &access.Runtime{Store: store, Registry: reg}
	return &archiveTestHandler{h, rt, workloadTestActor(t, store, "archive-operator", "admin")}
}

// These handler tests exercise validation and auditing before the worker is
// created. Bind the real policy and caller while retaining injected revocations.
// TestExportRevocationClosesWorkerAndRefusesReopen covers the authenticated stream middleware.
func (h *archiveTestHandler) authorized(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := access.WithRuntime(r.Context(), h.rt)
		u := auth.UserFromContext(ctx)
		if u == nil {
			u = h.actor
			ctx = auth.WithUser(ctx, u)
		}
		cl := scope.RequestedCluster(r)
		b, err := h.rt.RecoveryBinding(ctx, u.ID, cl, scope.DefaultNamespace, "alpha", "server-uid")
		if err == nil {
			prior, bound := access.ServerFrom(ctx)
			b.Revalidate = func(check context.Context, id int64) bool {
				s, err := access.ReloadForCaller(check, h.rt.Store, id, b.Server.Target)
				return err == nil && id == u.ID && s.SameAuthority(b.Snapshot) &&
					(!bound || prior.Revalidate != nil && prior.Revalidate(check, id))
			}
			ctx = access.WithBinding(ctx, b)
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
