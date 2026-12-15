package handlers

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/watch"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// Drive admission and projection through the same mounts as the browser. An
// inventory-only grant can discover the server over HTTP, but cannot turn
// an additional recovery subscription into a stream of server updates.
func TestEventStreamDoesNotRevealInaccessibleScopes(t *testing.T) {
	const ns = scope.DefaultNamespace
	withAllowedNamespaces(t, []string{ns})
	for _, tc := range []struct {
		name           string
		keys           []string
		grant          string
		empty, visible bool
		frames         []string
	}{
		{"unassigned", nil, "", false, false, nil},
		{"inventory", []string{"servers:inventory"}, "", false, false, nil},
		{"inventory empty", []string{"servers:inventory"}, "", true, false, nil},
		{"server collection", []string{"servers:read"}, "", true, true, nil},
		{"template collection", []string{"templates:read"}, "", true, true, nil},
		{"one UID", nil, `[{"action":"server.view"}]`, false, true, []string{"servers/staging"}},
		{"replaced UID", nil, `[{"action":"server.view"}]`, false, false, nil},
		{"recovery on one UID", []string{"servers:inventory"}, `[{"action":"backups.view"}]`, false, true, []string{"backups/nightly"}},
		{"recovery collection", []string{"servers:inventory", "backups:read"}, "", false, true, []string{"backups/nightly", "backups/other"}},
		{"recovery empty", []string{"servers:inventory", "schedules:read"}, "", true, true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, reg := newTestStore(t), bindingTestRegistry()
			seedRole(t, store, "event-reader", tc.keys...)
			caller := &auth.User{ID: seedUser(t, store, "reader", "event-reader", "")}
			bindAccountActor(t, store, caller, "event-reader")
			if tc.grant != "" {
				if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO server_access_memberships(user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants)
    VALUES(?,'local',?,'staging','local-generation',?,'stage-uid',?)`, caller.ID, ns, "uid-"+ns, tc.grant); err != nil {
					t.Fatal(err)
				}
			}
			stage := fleetObject("GameServer", ns, "staging", "stage-uid")
			if tc.name == "replaced UID" {
				stage.SetUID("new-stage-uid")
			}
			prod := fleetObject("GameServer", ns, "production", "prod-uid")
			backup := func(name string, parent *unstructured.Unstructured) *unstructured.Unstructured {
				obj := fleetObject("Backup", ns, name, name+"-uid")
				obj.SetAnnotations(map[string]string{access.RecoveryServerUID: string(parent.GetUID())})
				obj.Object["spec"] = map[string]any{"serverRef": map[string]any{"name": parent.GetName()}}
				return obj
			}
			nightly, other := backup("nightly", stage), backup("other", prod)
			for _, obj := range []*unstructured.Unstructured{stage, prod, nightly, other} {
				obj.SetResourceVersion("1")
				obj.Object["status"] = map[string]any{"message": "private status text"}
			}
			home, _ := reg.Get("local")
			k := fleetTestClient(stage, prod, nightly, other)
			if tc.empty {
				k = fleetTestClient()
			}
			k.Typed = home.Typed
			reg.Set("local", k)
			opened := 0
			k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependWatchReactor("*", func(a clienttesting.Action) (bool, watch.Interface, error) {
				opened++
				fw := watch.NewFakeWithChanSize(2, false)
				if !tc.empty {
					switch a.GetResource() {
					case kube.GVRs["servers"]:
						fw.Add(prod)
						fw.Add(stage)
					case kube.GVRs["backups"]:
						fw.Add(other)
						fw.Add(nightly)
					}
				}
				fw.Stop()
				return true, fw, nil
			})
			r := chi.NewRouter()
			r.Use(rbac.MiddlewareWithServerAccess(&access.Runtime{Registry: reg, Store: store}, nil))
			MountEvents(r, reg)
			unknown := inventoryRequest(t, r, caller, "GET", "/events?cluster=absent")
			if unknown.Code != http.StatusBadRequest || opened != 0 {
				t.Fatalf("unknown cluster %d %s", unknown.Code, unknown.Body)
			}
			rr := inventoryRequest(t, r, caller, "GET", "/events")
			if !tc.visible {
				if rr.Code != unknown.Code || rr.Body.String() != unknown.Body.String() || opened != 0 {
					t.Fatalf("hidden scope opened %d watches: %d %s", opened, rr.Code, rr.Body)
				}
				return
			}
			if rr.Code != 200 || opened == 0 || rr.Header().Get("Content-Type") != "text/event-stream" || strings.Contains(rr.Body.String(), "private status text") {
				t.Fatalf("opened %d watches: %d %s", opened, rr.Code, rr.Body)
			}
			var frames []string
			for line := range strings.SplitSeq(rr.Body.String(), "\n\n") {
				if line == "" {
					continue
				}
				var data struct {
					Kind   string
					Object map[string]any
				}
				if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &data); err != nil {
					t.Fatal(err)
				}
				obj := unstructured.Unstructured{Object: data.Object}
				frames = append(frames, data.Kind+"/"+obj.GetName())
			}
			slices.Sort(frames)
			if !slices.Equal(frames, tc.frames) {
				t.Fatalf("frames %v want %v", frames, tc.frames)
			}
		})
	}
}
