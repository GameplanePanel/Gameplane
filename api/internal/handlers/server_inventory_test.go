package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/GameplanePanel/gameplane/bundlefetch/provenance"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

func TestServerListBatchesOneHundredUIDs(t *testing.T) {
	rt, u, k, gs := inlineTestPlacement(t, "servers:read")
	r := mountedFleet(rt)
	for i := 1; i < 100; i++ {
		item := gs.DeepCopy()
		item.SetName(fmt.Sprintf("arena-%d", i))
		item.SetUID(types.UID("uid-" + item.GetName()))
		if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(gs.GetNamespace()).Create(t.Context(), item, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	dynamic := k.Dynamic.(*dynamicfake.FakeDynamicClient)
	typed := k.Typed.(*kubefake.Clientset)
	for _, path := range []string{"/servers", "/fleet/servers?cluster=local&namespace=" + scope.DefaultNamespace + "&limit=100"} {
		dynamic.ClearActions()
		typed.ClearActions()
		response := doWithUser(t, r, http.MethodGet, path, nil, u)
		var result struct{ Items []json.RawMessage }
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &result) != nil || len(result.Items) != 100 {
			t.Fatalf("%s returned status %d with %d items", path, response.Code, len(result.Items))
		}
		calls := map[string]int{}
		for _, a := range append(dynamic.Actions(), typed.Actions()...) {
			calls[a.GetVerb()+" "+a.GetResource().Resource]++
		}
		if calls["get gameservers"] != 0 || calls["list gameservers"] != 2 || calls["get gametemplates"] != 1 ||
			calls["get namespaces"] < 4 || calls["get namespaces"] > 12 {
			t.Fatalf("%s did not batch live server, catalog and scope reads: %v", path, calls)
		}
	}
}

func TestInventoryRefreshUsesLatestMatchingUIDAndIsolatesPinnedTemplates(t *testing.T) {
	rt, u, k, gs := inlineTestPlacement(t, "servers:read")
	ctx := auth.WithUser(t.Context(), u)
	ns := gs.GetNamespace()
	read := beginCollection(ctx, rt, k, "local", ns)
	if read == nil {
		t.Fatal("no collection identity")
	}
	list := &unstructured.UnstructuredList{}
	for _, name := range []string{"arena", "pinned", "changed", "gone", "foreign"} {
		item := gs.DeepCopy()
		item.SetName(name)
		if name != "arena" {
			item.SetUID(types.UID("uid-" + name))
		}
		list.Items = append(list.Items, *item)
	}
	current := list.DeepCopy()
	current.Items[0].SetResourceVersion("38")
	current.Items[1].SetAnnotations(map[string]string{kube.EffectiveTemplateRevisionAnnotation: strings.Repeat("1", 64)})
	current.Items[2].SetUID("replacement")
	now := metav1.Now()
	current.Items[3].SetDeletionTimestamp(&now)
	current.Items[4].SetNamespace("foreign")
	k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", "gameservers", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, current, nil
	})
	views := rt.InventoryViews(ctx, read.pin, read.id, access.ListedServers(list.Items), true)
	if len(views) != 2 || views[0].Server.Object == nil || views[0].Server.Object.GetResourceVersion() != "38" ||
		views[1].Server.Object == nil || views[1].Server.Target.UID != "uid-pinned" {
		t.Fatalf("wrong identities or stale version in %d rows", len(views))
	}
	reads := 0
	for _, a := range k.Typed.(*kubefake.Clientset).Actions() {
		if a.Matches("get", "configmaps") {
			reads++
		}
	}
	if reads != 1 || views[1].Server.ContentTemplate() != nil {
		t.Fatal("a missing pinned snapshot inherited the catalog")
	}
}

func TestInventoryPartialPageAndConcurrentAddition(t *testing.T) {
	rt, u, k, gs := inlineTestPlacement(t, "servers:read")
	ctx := auth.WithUser(t.Context(), u)
	read := beginCollection(ctx, rt, k, "local", gs.GetNamespace())
	if read == nil {
		t.Fatal("no collection identity")
	}
	// The current first page contains a new sibling. Do not add it to the
	// caller's page or omit an original UID that moved to a later page.
	listed := []unstructured.Unstructured{*gs, *fleetObject("GameServer", gs.GetNamespace(), "gone", "old-uid")}
	dyn := k.Dynamic.(*dynamicfake.FakeDynamicClient)
	dyn.PrependReactor("list", "gameservers", func(a clienttesting.Action) (bool, runtime.Object, error) {
		if opts := a.(interface{ GetListOptions() metav1.ListOptions }).GetListOptions(); opts.Limit != int64(len(listed)) {
			t.Errorf("unbounded inventory refresh: %+v", opts)
		}
		page := &unstructured.UnstructuredList{Items: []unstructured.Unstructured{
			*fleetObject("GameServer", gs.GetNamespace(), "added", "new-uid"),
			*fleetObject("GameServer", gs.GetNamespace(), "gone", "replacement"),
		}}
		page.SetContinue("next")
		return true, page, nil
	})
	for _, complete := range []bool{true, false} {
		dyn.ClearActions()
		views := rt.InventoryViews(ctx, read.pin, read.id, access.ListedServers(listed), complete)
		if len(views) != 1 || views[0].Server.Target.UID != string(gs.GetUID()) {
			t.Fatalf("complete=%v returned %d views, expected only arena", complete, len(views))
		}
		lists, gets := 0, 0
		for _, a := range dyn.Actions() {
			if a.Matches("list", "gameservers") {
				lists++
			}
			if a.Matches("get", "gameservers") {
				gets++
			}
		}
		if complete && (lists != 1 || gets != 1) || !complete && (lists != 0 || gets != 2) {
			t.Fatalf("complete=%v read %d pages and %d individual servers", complete, lists, gets)
		}
	}
}

func TestInventoryReadsSignedProofOncePerPage(t *testing.T) {
	rt, user, _, _ := inlineTestPlacement(t, "servers:read")
	k, tmpl := publicationClient(t, "local", "signed")
	rt.OperatorNamespace = publicationOperatorNS
	rt.Registry = kube.NewRegistry("local")
	rt.Registry.Set("local", k)
	ctx := auth.WithUser(t.Context(), user)
	read := beginCollection(ctx, rt, k, "local", scope.DefaultNamespace)
	if read == nil {
		t.Fatal("missing signed inventory scope")
	}
	// A different template UID cannot reuse an approved installation's proof.
	copied := tmpl.DeepCopy()
	copied.SetName("copy")
	copied.SetUID("copy-uid")
	if _, err := k.Dynamic.Resource(kube.GVRs["templates"]).Create(ctx, copied, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	servers := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(scope.DefaultNamespace)
	original, err := servers.Get(ctx, "arena", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	items := []unstructured.Unstructured{*original}
	for i := 1; i < 100; i++ {
		item := original.DeepCopy()
		item.SetName(fmt.Sprintf("match-%d", i))
		item.SetUID(types.UID(item.GetName()))
		var setErr error
		switch i {
		case 1:
			setErr = unstructured.SetNestedField(item.Object, "other/image", "spec", "image")
		case 2:
			setErr = unstructured.SetNestedField(item.Object, copied.GetName(), "spec", "templateRef", "name")
		}
		if setErr != nil {
			t.Fatal(setErr)
		}
		if _, err := servers.Create(ctx, item, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		items = append(items, *item)
	}
	typed := k.Typed.(*kubefake.Clientset)
	for _, present := range []bool{true, false} {
		if !present {
			name := tmpl.GetAnnotations()[provenance.ProofAnnotation]
			if err := typed.CoreV1().ConfigMaps(publicationOperatorNS).Delete(ctx, name, metav1.DeleteOptions{}); err != nil {
				t.Fatal(err)
			}
		}
		typed.ClearActions()
		views := rt.InventoryViews(ctx, read.pin, read.id, access.ListedServers(items), true)
		if len(views) != len(items) {
			t.Fatalf("servers:read saw %d of %d servers", len(views), len(items))
		}
		for i, view := range views {
			target := view.Server.Target
			if !present || i == 2 {
				if target.Template != "" || len(target.Definitions) != 0 {
					t.Fatalf("row %d inherited another server's proof", i)
				}
			} else if target.Template != publicationIdentity || target.Definitions["pause"] == "" {
				t.Fatalf("row %d lost its verified command", i)
			}
		}
		if present && views[0].Server.Target.Definitions["pause"] == views[1].Server.Target.Definitions["pause"] {
			t.Fatal("overridden image inherited another server's definition")
		}
		var gets int
		for _, a := range typed.Actions() {
			if a.Matches("get", "configmaps") {
				gets++
			}
		}
		if gets != 1 {
			t.Fatalf("proof present=%v, got %d ConfigMap reads for one proof on this page", present, gets)
		}
	}
}

func TestNamespaceDiscoverySkipsUnassignedTemplates(t *testing.T) {
	ns := scope.DefaultNamespace
	withAllowedNamespaces(t, []string{ns})
	store, reg := newTestStore(t), bindingTestRegistry()
	k, _ := reg.Get("remote")
	rt := &access.Runtime{Store: store, Registry: reg}
	caller := &auth.User{ID: seedUser(t, store, "discovery-member", assignedServersOnly, "")}
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO server_access_memberships
		(user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants)
		VALUES(?,'remote',?,'arena','remote-generation',?,'arena-uid','[{"action":"server.view"}]')`,
		caller.ID, ns, "uid-"+ns); err != nil {
		t.Fatal(err)
	}

	arena := fleetObject("GameServer", ns, "arena", "arena-uid")
	if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Create(t.Context(), arena, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	dyn := k.Dynamic.(*dynamicfake.FakeDynamicClient)
	typed := k.Typed.(*kubefake.Clientset)
	dyn.PrependReactor("list", "gameservers", func(action clienttesting.Action) (bool, runtime.Object, error) {
		opts := action.(interface{ GetListOptions() metav1.ListOptions }).GetListOptions()
		page := &unstructured.UnstructuredList{}
		switch opts.Continue {
		case "":
			// Both live and pinned templates are private on the first page.
			for i := range 200 {
				name := fmt.Sprintf("hidden-%d", i)
				row := fleetObject("GameServer", ns, name, name+"-uid")
				row.Object["spec"] = map[string]any{"templateRef": map[string]any{"name": "private"}}
				if i%2 != 0 {
					row.SetAnnotations(map[string]string{kube.EffectiveTemplateRevisionAnnotation: strings.Repeat("a", 64)})
				}
				page.Items = append(page.Items, *row)
			}
			page.SetContinue("second")
		case "second":
			page.Items = []unstructured.Unstructured{*arena}
		default:
			return true, nil, fmt.Errorf("unexpected gameserver continuation %q", opts.Continue)
		}
		return true, page, nil
	})
	router := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		listNamespacesHandler(reg)(w, r.WithContext(access.WithRuntime(r.Context(), rt)))
	})
	check := func(assigned bool) {
		t.Helper()
		dyn.ClearActions()
		typed.ClearActions()
		rr := doNamespaces(t, router, caller, "cluster=remote")
		if rr.Code != http.StatusOK {
			t.Fatalf("assigned=%v: namespace discovery status %d", assigned, rr.Code)
		}
		got := decodeNamespaces(t, rr)
		wantGets := 0
		if assigned {
			wantGets = 2
			if len(got) != 1 || got[0] != ns {
				t.Fatalf("assigned namespace list = %#v, want only %q", got, ns)
			}
		} else if got == nil || len(got) != 0 {
			t.Fatalf("namespace list after revocation = %#v, want []", got)
		}

		lists, gets := 0, 0
		for _, action := range append(dyn.Actions(), typed.Actions()...) {
			resource := action.GetResource().Resource
			if action.GetVerb() == "list" && resource == "gameservers" {
				lists++
			}
			if action.GetVerb() != "get" {
				continue
			}
			switch resource {
			case "gametemplates", "configmaps":
				t.Errorf("assigned=%v: unexpected %s GET", assigned, resource)
			case "gameservers":
				gets++
				if name := action.(clienttesting.GetAction).GetName(); name != "arena" || action.GetNamespace() != ns {
					t.Errorf("assigned=%v: unexpected GameServer GET %s/%s", assigned, action.GetNamespace(), name)
				}
			}
		}
		if lists != 2 || gets != wantGets {
			t.Fatalf("assigned=%v: got %d GameServer lists and %d gets, want 2 lists and %d gets", assigned, lists, gets, wantGets)
		}
	}
	check(true)
	if _, err := store.DB.ExecContext(t.Context(), "DELETE FROM server_access_memberships WHERE user_id=?", caller.ID); err != nil {
		t.Fatal(err)
	}
	check(false)
}

func TestInventoryReportsMissingEvidenceOnlyForVisibleServers(t *testing.T) {
	ctx := t.Context()
	const ns = scope.DefaultNamespace
	withAllowedNamespaces(t, []string{ns})
	rt, reader, k, arena := inlineTestPlacement(t, "servers:read")
	direct := &auth.User{ID: seedUser(t, rt.Store, "inventory-member", assignedServersOnly, ""), Role: assignedServersOnly}
	if _, err := rt.Store.DB.ExecContext(ctx, `INSERT INTO server_access_memberships
		(user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants)
		VALUES(?,'local',?,'stage','local-generation',?,'stage-uid','[{"action":"server.view"}]')`, direct.ID, ns, "uid-"+ns); err != nil {
		t.Fatal(err)
	}
	servers := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns)
	for _, name := range []string{"alpha", "stage"} {
		item := arena.DeepCopy()
		item.SetName(name)
		item.SetUID(types.UID(name + "-uid"))
		if name == "alpha" {
			item.SetAnnotations(map[string]string{"gameplane.local/owner-id": fmt.Sprint(direct.ID)})
		}
		if _, err := servers.Create(ctx, item, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	// Only the server between the owned and directly assigned rows has a broken pin.
	arena.SetAnnotations(map[string]string{kube.EffectiveTemplateRevisionAnnotation: strings.Repeat("1", 64)})
	if _, err := servers.Update(ctx, arena, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	typed := k.Typed.(*kubefake.Clientset)
	router := mountedFleet(rt)
	check := func(user *auth.User, partial bool, want ...string) {
		t.Helper()
		rr := doWithUser(t, router, http.MethodGet, "/fleet/servers?cluster=local&namespace="+ns, nil, user)
		var got fleetResult[fleetResource]
		if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &got) != nil || len(got.Items) != len(want) ||
			got.TotalReturned != len(want) || got.Partial != partial || !partial && len(got.Issues) != 0 ||
			partial && (len(got.Issues) != 1 || got.Issues[0].Code != "unavailable") {
			t.Fatalf("fleet for %d: %d %s", user.ID, rr.Code, rr.Body)
		}
		for i, name := range want {
			if got.Items[i].Target.Name != name {
				t.Fatalf("row %d: %s", i, rr.Body)
			}
		}
	}
	typed.ClearActions()
	check(direct, false, "alpha", "stage")
	rr := doWithUser(t, router, http.MethodGet, "/servers", nil, direct)
	var listed metav1.PartialObjectMetadataList
	if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &listed) != nil || len(listed.Items) != 2 {
		t.Fatalf("selected list: %d %s", rr.Code, rr.Body)
	}
	names := map[string]bool{listed.Items[0].Name: true, listed.Items[1].Name: true}
	if !names["alpha"] || !names["stage"] {
		t.Fatalf("unexpected visible names: %v", names)
	}
	for _, a := range typed.Actions() {
		if a.GetResource().Resource == "configmaps" {
			t.Fatalf("unassigned sibling caused a %s on ConfigMaps", a.GetVerb())
		}
	}
	check(reader, true, "alpha", "arena", "stage")
	// Apply a Block after resolving the row, before the final policy snapshot.
	sawPin, blocked := false, false
	typed.PrependReactor("get", "configmaps", func(clienttesting.Action) (bool, runtime.Object, error) {
		sawPin = true
		return false, nil, nil
	})
	typed.PrependReactor("get", "namespaces", func(clienttesting.Action) (bool, runtime.Object, error) {
		if sawPin && !blocked {
			if err := blockContentAction(ctx, rt, reader.ID, "server.view"); err != nil {
				t.Error(err)
			}
			blocked = true
		}
		return false, nil, nil
	})
	check(reader, false, "alpha", "stage")
	if !blocked {
		t.Fatal("did not exercise a mid-read Block")
	}
	check(reader, false, "alpha", "stage")
	if _, err := rt.Store.DB.ExecContext(ctx, "DELETE FROM server_access_memberships WHERE user_id=?", direct.ID); err != nil {
		t.Fatal(err)
	}
	check(direct, false, "alpha")
}
