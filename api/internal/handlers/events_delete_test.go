package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/watch"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"
)

// Delete the object only after the subscriber has received its live projection.
type deleteOnFlush struct {
	*httptest.ResponseRecorder
	afterFirst func()
}

func (w *deleteOnFlush) Flush() {
	w.ResponseRecorder.Flush()
	if w.afterFirst != nil {
		w.afterFirst()
		w.afterFirst = nil
	}
}

func TestEvents_DeletedObjectProjection(t *testing.T) {
	const ns = scope.DefaultNamespace
	for _, tc := range []struct {
		path, kind string
		revoke     bool
	}{
		{"servers", "GameServer", false}, {"backups", "Backup", false},
		{"schedules", "BackupSchedule", false}, {"restores", "Restore", false},
		{"servers", "GameServer", true}, {"schedules", "BackupSchedule", true},
	} {
		name := tc.path
		if tc.revoke {
			name += "/revoked"
		}
		t.Run(name, func(t *testing.T) {
			store := newTestStore(t)
			caller := seedUser(t, store, "subscriber", assignedServersOnly, "")
			server := fleetObject("GameServer", ns, "world", "server-uid")
			server.SetResourceVersion("1")
			reused := fleetObject("GameServer", ns, "reused", "replacement-uid")
			obj := server
			k := fleetTestClient(server, reused)
			if tc.path != "servers" {
				obj = fleetObject(tc.kind, ns, "nightly", "child-uid")
				obj.SetResourceVersion("1")
				obj.SetAnnotations(map[string]string{access.RecoveryServerUID: string(server.GetUID())})
				obj.Object["spec"] = map[string]any{"serverRef": map[string]any{"name": server.GetName()}}
				k = fleetTestClient(server, reused, obj)
			}
			reg := bindingTestRegistry()
			local, _ := reg.Get("local")
			k.Typed = local.Typed
			reg.Set("local", k)
			ctx := access.WithRuntime(auth.WithUser(t.Context(), &auth.User{ID: caller}), &access.Runtime{Registry: reg, Store: store})
			for _, target := range []*unstructured.Unstructured{server, reused} {
				if _, err := store.DB.ExecContext(ctx, `INSERT INTO server_access_memberships(user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants)
					VALUES(?,'local',?,?,'local-generation',?,?,'[{"action":"server.view"},{"action":"backups.view"},{"action":"schedules.view"},{"action":"restores.view"}]')`, caller, ns, target.GetName(), "uid-"+ns, string(target.GetUID())); err != nil {
					t.Fatal(err)
				}
			}

			fw := watch.NewFakeWithChanSize(7, false)
			if tc.revoke {
				fw.Add(obj)
			}
			deleted := obj.DeepCopy()
			deleted.SetResourceVersion("42")
			deleted.SetLabels(map[string]string{"private": "tombstone-only"})
			deleted.Object["status"] = map[string]any{"message": "tombstone-only"}
			fw.Delete(deleted)
			// The subscriber can view the current "reused" server. A watch event
			// for its predecessor must never borrow the replacement's access.
			stale := deleted.DeepCopy()
			stale.SetName("reused")
			stale.SetUID("old-uid")
			if tc.path != "servers" {
				stale.SetAnnotations(map[string]string{access.RecoveryServerUID: "previous-parent-uid"})
				stale.Object["spec"] = map[string]any{"serverRef": map[string]any{"name": reused.GetName()}}
			}
			fw.Delete(stale)
			otherNamespace := deleted.DeepCopy()
			otherNamespace.SetNamespace("other")
			fw.Delete(otherNamespace)
			wrongKind := deleted.DeepCopy()
			wrongKind.SetKind("GameTemplate")
			fw.Delete(wrongKind)
			malformed := deleted.DeepCopy()
			malformed.SetAPIVersion("")
			fw.Delete(malformed)
			fw.Error(deleted)
			fw.Stop()
			gvr := kube.GVRs[tc.path]
			k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependWatchReactor("*", func(a clienttesting.Action) (bool, watch.Interface, error) {
				if a.GetResource() == gvr {
					return true, fw, nil
				}
				return true, watch.NewEmptyWatch(), nil
			})
			remove := func() {
				if err := k.Dynamic.Resource(gvr).Namespace(ns).Delete(ctx, obj.GetName(), metav1.DeleteOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			w := &deleteOnFlush{ResponseRecorder: httptest.NewRecorder()}
			if tc.revoke {
				w.afterFirst = func() {
					remove()
					if _, err := store.DB.ExecContext(ctx, "DELETE FROM server_access_memberships WHERE user_id=?", caller); err != nil {
						t.Fatal(err)
					}
				}
			} else {
				// Preexisting objects have no ADDED frame on a watch started
				// at the list's current resourceVersion.
				remove()
			}
			eventsHandler(reg)(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "/events", nil))
			body := w.Body.String()
			if strings.Contains(body, `"eventType":"ERROR"`) || tc.revoke && strings.Count(body, `"eventType":"ADDED"`) != 1 {
				t.Fatalf("expected one live projection before revocation: %s", body)
			}
			deletes := 0
			for frame := range strings.SplitSeq(body, "\n\n") {
				if !strings.Contains(frame, `"eventType":"DELETED"`) {
					continue
				}
				deletes++
				var wire struct {
					Kind   string
					Object map[string]any
				}
				if err := json.Unmarshal([]byte(strings.TrimPrefix(frame, "data: ")), &wire); err != nil {
					t.Fatal(err)
				}
				got := &unstructured.Unstructured{Object: wire.Object}
				if wire.Kind != tc.path || got.GetName() != obj.GetName() || got.GetUID() != obj.GetUID() || got.GetNamespace() != ns || len(wire.Object) != 1 || strings.Contains(frame, "tombstone-only") {
					t.Fatalf("wrong deletion projection: %s", frame)
				}
			}
			if tc.revoke && deletes != 0 || !tc.revoke && deletes != 1 {
				t.Fatalf("unexpected deletion count %d (revoked=%t): %s", deletes, tc.revoke, body)
			}
		})
	}
}
