package handlers

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// Each watch receives a real object with the same identity and version as
// the store. Invalid generic probes would all be dropped before projection.
func eventObjects() (*kube.Client, map[string]*unstructured.Unstructured) {
	const ns = scope.DefaultNamespace
	server := fleetObject("GameServer", ns, "world", "server-uid")
	rows := map[string]*unstructured.Unstructured{
		"servers":   server,
		"templates": fleetObject("GameTemplate", "", "catalog", "template-uid"),
	}
	for path, kind := range map[string]string{"backups": "Backup", "schedules": "BackupSchedule", "restores": "Restore"} {
		child := fleetObject(kind, ns, path, path+"-uid")
		child.SetAnnotations(map[string]string{access.RecoveryServerUID: string(server.GetUID())})
		child.Object["spec"] = map[string]any{"serverRef": map[string]any{"name": server.GetName()}}
		rows[path] = child
	}
	objects := make([]runtime.Object, 0, len(rows))
	byResource := make(map[string]*unstructured.Unstructured, len(rows))
	for path, row := range rows {
		row.SetResourceVersion("1")
		objects = append(objects, row)
		byResource[kube.GVRs[path].Resource] = row
	}
	return fleetTestClient(objects...), byResource
}

func eventsPermSet(perms ...string) map[string]struct{} {
	set := map[string]struct{}{}
	for _, p := range perms {
		set[p] = struct{}{}
	}
	return set
}

// Shared server and recovery watches must stay in the requested namespace
// and project each UID. Catalog watches require a grant on this cluster.
func TestEvents_StreamsOnlyReadableKinds(t *testing.T) {
	type permMap = map[string]map[string]map[string]struct{}
	cases := []struct {
		name  string
		perms permMap
		want  []string // kube.GVRs keys the stream may carry
	}{
		{
			name:  "servers:read only",
			perms: permMap{scope.DefaultCluster: {"*": eventsPermSet("servers:read")}},
			want:  []string{"servers"},
		},
		{
			name:  "namespace binding with servers:read and backups:read",
			perms: permMap{scope.DefaultCluster: {scope.DefaultNamespace: eventsPermSet("servers:read", "backups:read")}},
			want:  []string{"backups", "restores", "servers"},
		},
		{
			name:  "cluster-wide servers:read and templates:read",
			perms: permMap{scope.DefaultCluster: {"*": eventsPermSet("servers:read", "templates:read")}},
			want:  []string{"servers", "templates"},
		},
		{
			// Templates, like namespaced workload kinds, require permission
			// on the selected cluster.
			name:  "bindings on another cluster only",
			perms: permMap{"other": {"*": eventsPermSet("servers:read", "backups:read", "schedules:read", "templates:read")}},
			want:  []string{},
		},
		{
			name: "local server reader cannot stream another cluster's templates",
			perms: permMap{
				scope.DefaultCluster: {"*": eventsPermSet("servers:read")},
				"other":              {"*": eventsPermSet("templates:read")},
			},
			want: []string{"servers"},
		},
		{
			name:  "admin",
			perms: permMap{scope.DefaultCluster: {"*": eventsPermSet("*")}},
			want:  []string{"backups", "restores", "schedules", "servers", "templates"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			k, rows := eventObjects()
			reg := clusterTestRegistry(k)
			reg.Set("other", fleetTestClient())
			watched := map[string]bool{}
			k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependWatchReactor("*", func(a clienttesting.Action) (bool, watch.Interface, error) {
				res := a.GetResource().Resource
				row := rows[res]
				if row == nil || a.GetNamespace() != row.GetNamespace() {
					t.Fatalf("unexpected watch on %s in %q", res, a.GetNamespace())
				}
				watched[res] = true
				fw := watch.NewFakeWithChanSize(1, false)
				fw.Add(row.DeepCopy())
				fw.Stop()
				return true, fw, nil
			})
			caller := &auth.User{ID: 9, Username: "events-reader", Perms: tc.perms}
			if tc.name == "admin" {
				caller = testAdminUser()
			}
			w := do(t, eventFixture(t, reg, caller), http.MethodGet, "/events", nil)
			if len(tc.want) == 0 {
				if w.Code != http.StatusBadRequest || len(watched) != 0 {
					t.Fatalf("unauthorized stream: %d, watches %v", w.Code, watched)
				}
				return
			}
			body := w.Body.String()
			if w.Code != http.StatusOK || strings.Count(body, "data: ") != len(tc.want) {
				t.Fatalf("want %v, got %d %s", tc.want, w.Code, body)
			}
			if watched[kube.GVRs["templates"].Resource] != slices.Contains(tc.want, "templates") {
				t.Fatalf("unexpected catalog watch: %v", watched)
			}
			for k := range kube.GVRs {
				sent := strings.Contains(body, `"kind":"`+k+`"`)
				if want := slices.Contains(tc.want, k); sent != want {
					t.Errorf("kind %q sent=%v, want %v; body=%s", k, sent, want, body)
				}
			}
		})
	}
}

// TestEvents_WatchesFromListResourceVersion pins that /events lists each
// kind first and watches from the list's resourceVersion, so opening the
// stream does not replay every existing object as a synthetic ADDED event.
func TestEvents_WatchesFromListResourceVersion(t *testing.T) {
	k := fleetTestClient()
	dyn := k.Dynamic.(*dynamicfake.FakeDynamicClient)
	dyn.PrependReactor("list", "*", func(clienttesting.Action) (bool, runtime.Object, error) {
		l := &unstructured.UnstructuredList{}
		l.SetResourceVersion("4242")
		return true, l, nil
	})
	rvs := map[string]string{}
	dyn.PrependWatchReactor("*", func(action clienttesting.Action) (bool, watch.Interface, error) {
		if wa, ok := action.(clienttesting.WatchAction); ok {
			rvs[action.GetResource().Resource] = wa.GetWatchRestrictions().ResourceVersion
		}
		return true, watch.NewEmptyWatch(), nil
	})
	r := eventFixture(t, clusterTestRegistry(k), testAdminUser())
	if w := do(t, r, "GET", "/events", nil); w.Code != http.StatusOK {
		t.Fatalf("watch failed: %d %s", w.Code, w.Body)
	}
	for _, gvr := range kube.GVRs {
		if got := rvs[gvr.Resource]; got != "4242" {
			t.Errorf("watch %s resourceVersion = %q, want %q (from the list)", gvr.Resource, got, "4242")
		}
	}
}
