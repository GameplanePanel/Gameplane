package handlers

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestScopePreviewWithControllerStatusBetweenListAndGet(t *testing.T) {
	store := newTestStore(t)
	reg := bindingTestRegistry()
	remote, _ := reg.Get("remote")
	ns := scope.DefaultNamespace
	obj := fleetObject("GameServer", ns, "studio", "original")
	obj.SetResourceVersion("1")
	if _, err := remote.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Create(t.Context(), obj, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	readVersion, uid := 1, obj.GetUID()
	advance := false
	remote.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("get", "gameservers", func(_ ktesting.Action) (bool, runtime.Object, error) {
		if !advance {
			return false, nil, nil
		}
		readVersion++
		live := obj.DeepCopy()
		live.SetUID(uid)
		live.SetResourceVersion(strconv.Itoa(readVersion))
		live.Object["status"] = map[string]any{"message": strconv.Itoa(readVersion)}
		return true, live, nil
	})
	admin := bindingTestAdmin(t, store)
	user := seedUser(t, store, "viewer", assignedServersOnly, "")
	routes, _ := bindingTestRouter(t, store, admin, reg)
	rt := &access.Runtime{Registry: reg, Store: store}
	router := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		routes.ServeHTTP(w, r.WithContext(access.WithRuntime(r.Context(), rt)))
	})
	query := "?cluster=remote&namespace=" + ns
	create := map[string]any{"name": "status-reader", "operation": "create", "permissions": []string{"servers:read"}}
	preview := func(path string, body any) string {
		t.Helper()
		w := rawBindingRequest(t, router, "POST", path, body)
		var p struct {
			Preview  string
			Coverage []scopeCoverage
			Partial  bool
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &p) != nil || p.Preview == "" || p.Partial || len(p.Coverage) != 1 || p.Coverage[0].UID != "original" {
			t.Fatalf("preview %d %s", w.Code, w.Body)
		}
		return p.Preview
	}
	create["preview"] = preview("/scope-roles/preview"+query, create)
	advance = true
	if w := rawBindingRequest(t, router, "POST", "/scope-roles"+query, create); w.Code != 201 {
		t.Fatalf("create with newer status: %d %s", w.Code, w.Body)
	}
	path := "/users/" + strconv.FormatInt(user, 10) + "/bindings"
	body := addBindingReq{RoleName: "status-reader", Namespace: ns, Cluster: "remote", Kind: "workload"}
	if w := remoteBindingRequest(t, router, "POST", path, body); w.Code != 201 {
		t.Fatalf("grant: %d %s", w.Code, w.Body)
	}
	body.Operation = "revoke"
	token := preview(path+"/preview", body)
	revoke := path + "/status-reader/" + ns + "?kind=workload&cluster=remote&preview="
	// A policy writer between preview and confirm must invalidate the receipt
	// even though harmless controller heartbeats leave it stable.
	commitScopeRole(t, router, "create", "second-reader", query, map[string]any{"permissions": []string{"servers:inventory"}})
	if w := rawBindingRequest(t, router, "DELETE", revoke+token, nil); w.Code != http.StatusConflict {
		t.Fatalf("accepted revoke after concurrent policy change: %d %s", w.Code, w.Body)
	}
	fresh := preview(path+"/preview", body)
	if fresh == token || preview(path+"/preview", body) != fresh {
		t.Fatal("receipt did not distinguish a policy change from status updates")
	}
	route := revoke + fresh
	uid = types.UID("replacement")
	if w := rawBindingRequest(t, router, "DELETE", route, nil); w.Code != 409 {
		t.Fatalf("replaced UID accepted: %d", w.Code)
	}
	uid = obj.GetUID()
	if w := rawBindingRequest(t, router, "DELETE", route, nil); w.Code != 204 {
		t.Fatalf("revoke with newer status: %d %s", w.Code, w.Body)
	}
}
