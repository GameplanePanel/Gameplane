package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strconv"
	"testing"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func mountNamespacesRouter(t *testing.T, k *kube.Client) *chi.Mux {
	t.Helper()
	reg := kube.NewRegistry(scope.DefaultCluster)
	reg.Set(scope.DefaultCluster, k)
	r := liveClusterTestRouter(t, reg, nil)
	MountNamespaces(r, reg)
	return r
}

// withAllowedNamespaces temporarily overrides scope.AllowedNamespaces for the
// duration of the test, following the pattern in scope_test.go.
func withAllowedNamespaces(t *testing.T, ns []string) {
	t.Helper()
	saved := scope.AllowedNamespaces
	t.Cleanup(func() { scope.AllowedNamespaces = saved })
	scope.AllowedNamespaces = ns
}

func namespacesPermSet(perms ...string) map[string]struct{} {
	set := make(map[string]struct{}, len(perms))
	for _, p := range perms {
		set[p] = struct{}{}
	}
	return set
}

func doNamespaces(t *testing.T, h http.Handler, u *auth.User, query string) *httptest.ResponseRecorder {
	t.Helper()
	path := "/namespaces"
	if query != "" {
		path += "?" + query
	}
	ctx := t.Context()
	if u != nil {
		ctx = auth.WithUser(ctx, u)
	}
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func decodeNamespaces(t *testing.T, rr *httptest.ResponseRecorder) []string {
	t.Helper()
	var body namespacesResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v, body=%s", err, rr.Body.String())
	}
	sort.Strings(body.Namespaces)
	return body.Namespaces
}

func TestNamespaces_FiltersToPermittedNamespaces(t *testing.T) {
	withAllowedNamespaces(t, []string{scope.DefaultNamespace, "extra-a", "extra-b"})
	k := fakeKubeClient()
	r := mountNamespacesRouter(t, k)

	u := &auth.User{ID: 1, Perms: map[string]map[string]map[string]struct{}{
		scope.DefaultCluster: {
			scope.DefaultNamespace: namespacesPermSet("servers:read"),
			"extra-a":              namespacesPermSet("servers:read"),
			// extra-b: no binding at all.
		},
	}}

	rr := doNamespaces(t, r, u, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("got %d %s", rr.Code, rr.Body)
	}
	got := decodeNamespaces(t, rr)
	want := []string{"extra-a", scope.DefaultNamespace}
	sort.Strings(want)
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestNamespaces_ForbiddenNamespacesLeftOut(t *testing.T) {
	withAllowedNamespaces(t, []string{scope.DefaultNamespace, "secret-ns"})
	k := fakeKubeClient()
	r := mountNamespacesRouter(t, k)

	// No binding at all for secret-ns: it must never appear, even though
	// it's on the server-side allow-list.
	u := &auth.User{ID: 2, Perms: map[string]map[string]map[string]struct{}{
		scope.DefaultCluster: {
			scope.DefaultNamespace: namespacesPermSet("servers:read"),
		},
	}}

	rr := doNamespaces(t, r, u, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("got %d %s", rr.Code, rr.Body)
	}
	got := decodeNamespaces(t, rr)
	if len(got) != 1 || got[0] != scope.DefaultNamespace {
		t.Fatalf("got %v, want only %q", got, scope.DefaultNamespace)
	}
}

func TestNamespaces_ClusterWideBindingGrantsAll(t *testing.T) {
	withAllowedNamespaces(t, []string{scope.DefaultNamespace, "extra-a", "extra-b"})
	k := fakeKubeClient()
	r := mountNamespacesRouter(t, k)

	u := &auth.User{ID: 3, Role: "admin", Perms: map[string]map[string]map[string]struct{}{
		scope.DefaultCluster: {"*": namespacesPermSet("*")},
	}}

	rr := doNamespaces(t, r, u, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("got %d %s", rr.Code, rr.Body)
	}
	got := decodeNamespaces(t, rr)
	want := []string{"extra-a", "extra-b", scope.DefaultNamespace}
	sort.Strings(want)
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestNamespaces_BindingOnAnotherClusterDoesNotLeak(t *testing.T) {
	withAllowedNamespaces(t, []string{scope.DefaultNamespace, "extra-a"})
	k := fakeKubeClient()
	r := mountNamespacesRouter(t, k)

	// A cluster-wide binding on a DIFFERENT cluster must not grant
	// namespaced servers:read on scope.DefaultCluster (cross-cluster
	// privilege escalation guard mirrored from rbac.Middleware).
	u := &auth.User{ID: 4, Perms: map[string]map[string]map[string]struct{}{
		"other-cluster": {"*": namespacesPermSet("servers:read")},
	}}

	rr := doNamespaces(t, r, u, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("got %d %s", rr.Code, rr.Body)
	}
	got := decodeNamespaces(t, rr)
	if len(got) != 0 {
		t.Fatalf("got %v, want none", got)
	}
}

func TestNamespaces_RequiresAuthentication(t *testing.T) {
	withAllowedNamespaces(t, []string{scope.DefaultNamespace})
	reg := clusterTestRegistry(fakeKubeClient())
	rr := doNamespaces(t, listNamespacesHandler(reg), nil, "")
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated discovery answered %d", rr.Code)
	}

	r := mountNamespacesRouter(t, reg.Default())
	rr = doNamespaces(t, r, &auth.User{ID: 5}, "")
	if rr.Code != http.StatusOK || len(decodeNamespaces(t, rr)) != 0 {
		t.Fatalf("authenticated caller without servers got %d %s", rr.Code, rr.Body)
	}
	// The handler builds the slice with make([]string, 0, ...) so the
	// authoritative "no namespaces" answer serializes as [], not null —
	// callers can range over it without a nil check.
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(rr.Body.Bytes(), &raw); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if string(raw["namespaces"]) != "[]" {
		t.Fatalf("namespaces = %s, want []", raw["namespaces"])
	}
}

func TestNamespaces_ResponseShape(t *testing.T) {
	withAllowedNamespaces(t, []string{scope.DefaultNamespace})
	k := fakeKubeClient()
	r := mountNamespacesRouter(t, k)

	u := &auth.User{ID: 5, Perms: map[string]map[string]map[string]struct{}{
		scope.DefaultCluster: {scope.DefaultNamespace: namespacesPermSet("servers:read")},
	}}
	rr := doNamespaces(t, r, u, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("got %d %s", rr.Code, rr.Body)
	}
	var raw map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &raw); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if _, ok := raw["namespaces"]; !ok {
		t.Fatalf("response missing \"namespaces\" key: %s", rr.Body.String())
	}
}

func TestNamespaces_UnknownClusterRejected(t *testing.T) {
	withAllowedNamespaces(t, []string{scope.DefaultNamespace})
	k := fakeKubeClient()
	r := mountNamespacesRouter(t, k)

	// A local wildcard cannot stand in for a primary administrator.
	rr := doNamespaces(t, r, &auth.User{ID: 6, Role: "admin"}, "cluster=does-not-exist")
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("admin got %d, want 400 for an unregistered cluster", rr.Code)
	}
}

func TestNamespaceDiscoveryConcealsUnknownRegistrationFromBrowser(t *testing.T) {
	withAllowedNamespaces(t, []string{scope.DefaultNamespace})
	reg := bindingTestRegistry()
	r := liveClusterTestRouter(t, reg, nil)
	MountNamespaces(r, reg)
	for _, permissions := range [][]string{{"*"}, {"servers:read"}, nil} {
		u := &auth.User{ID: 6, Perms: map[string]map[string]map[string]struct{}{
			scope.DefaultCluster: {"*": namespacesPermSet(permissions...)},
		}}
		hidden := doNamespaces(t, r, u, "cluster=remote")
		missing := doNamespaces(t, r, u, "cluster=does-not-exist")
		got := decodeNamespaces(t, hidden)
		if hidden.Code != http.StatusOK || missing.Code != hidden.Code || hidden.Body.String() != missing.Body.String() ||
			got == nil || len(got) != 0 {
			t.Fatalf("permissions %v: hidden %d %s, missing %d %s", permissions, hidden.Code, hidden.Body, missing.Code, missing.Body)
		}
	}
}

func TestNamespaceDiscoveryOnlyConfirmsVisibleServers(t *testing.T) {
	ns := scope.DefaultNamespace
	withAllowedNamespaces(t, []string{ns})
	store := newTestStore(t)
	owner := &auth.User{ID: seedUser(t, store, "arena-owner", assignedServersOnly, "")}
	reg := bindingTestRegistry()
	k, _ := reg.Get("remote")
	rt := &access.Runtime{Store: store, Registry: reg}
	dyn := k.Dynamic.(*dynamicfake.FakeDynamicClient)
	listed := fleetObject("GameServer", ns, "arena", "arena-uid")
	listed.SetAnnotations(map[string]string{"gameplane.local/owner-id": strconv.FormatInt(owner.ID, 10)})
	current := listed.DeepCopy()
	var pages, gets []string
	var duringConfirmation *unstructured.Unstructured
	var repeatTail, cycle bool
	dyn.PrependReactor("list", "gameservers", func(action ktesting.Action) (bool, runtime.Object, error) {
		opts := action.(interface{ GetListOptions() metav1.ListOptions }).GetListOptions()
		if opts.Limit <= 0 {
			t.Fatal("unbounded namespace inventory")
		}
		pages = append(pages, opts.Continue)
		page := &unstructured.UnstructuredList{}
		switch opts.Continue {
		case "":
			page.Items = []unstructured.Unstructured{*fleetObject("GameServer", ns, "hidden", "hidden-uid")}
			page.SetContinue("second")
		case "second":
			page.Items = []unstructured.Unstructured{*listed}
			page.SetContinue("tail")
		case "tail":
			if repeatTail {
				page.SetContinue("tail")
				repeatTail = false
			} else if cycle {
				page.SetContinue("second")
				cycle = false
			}
		default:
			t.Fatalf("unexpected continuation %q", opts.Continue)
		}
		return true, page, nil
	})
	dyn.PrependReactor("get", "gameservers", func(action ktesting.Action) (bool, runtime.Object, error) {
		gets = append(gets, action.(ktesting.GetAction).GetName())
		if len(gets) == 2 && duringConfirmation != nil {
			return true, duringConfirmation, nil
		}
		return true, current, nil
	})
	router := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		listNamespacesHandler(reg)(w, r.WithContext(access.WithRuntime(r.Context(), rt)))
	})
	check := func(want []string, wantPages, wantGets []string) {
		t.Helper()
		pages, gets = nil, nil
		rr := doNamespaces(t, router, owner, "cluster=remote")
		if got := decodeNamespaces(t, rr); rr.Code != http.StatusOK || !slices.Equal(got, want) {
			t.Fatalf("HTTP %d namespaces %v, want %v", rr.Code, got, want)
		}
		if !slices.Equal(pages, wantPages) || !slices.Equal(gets, wantGets) {
			t.Fatalf("LIST pages %q, GET servers %q; want %q and %q", pages, gets, wantPages, wantGets)
		}
	}
	// The first GET confirms a visible LIST candidate. The final GET
	// detects ownership or identity changes before the policy snapshot.
	// Neither reads the hidden server.
	check([]string{ns}, []string{"", "second"}, []string{"arena", "arena"})
	duringConfirmation = listed.DeepCopy()
	duringConfirmation.SetAnnotations(nil)
	check(nil, []string{"", "second"}, []string{"arena", "arena"})
	duringConfirmation = listed.DeepCopy()
	duringConfirmation.SetUID("replacement")
	check(nil, []string{"", "second"}, []string{"arena", "arena"})
	duringConfirmation = nil
	current.SetAnnotations(nil)
	check(nil, []string{"", "second", "tail"}, []string{"arena"})
	current = listed.DeepCopy()
	current.SetUID("replacement")
	check(nil, []string{"", "second", "tail"}, []string{"arena"})
	current = listed.DeepCopy()
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO access_blocks
		(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
		VALUES('hide-arena',?,'remote','remote-generation',?,?,'arena','arena-uid','server.view','[]')`, owner.ID, ns, "uid-"+ns); err != nil {
		t.Fatal(err)
	}
	check(nil, []string{"", "second", "tail"}, nil)
	repeatTail = true
	check(nil, []string{"", "second", "tail"}, nil)
	cycle = true
	check(nil, []string{"", "second", "tail"}, nil)
}

func TestNamespacedDiscoveryRechecksFleetAuthority(t *testing.T) {
	const ns = scope.DefaultNamespace
	withAllowedNamespaces(t, []string{ns})
	store, reg := newTestStore(t), bindingTestRegistry()
	seedRole(t, store, "discovery-reader", "servers:read")
	id := seedUser(t, store, "reader", "discovery-reader", "")
	pgBind(t, store, id, "discovery-reader")
	caller := loadedBindingUser(t, auth.NewSessionStore(store), id)
	rt := &access.Runtime{Store: store, Registry: reg}
	router := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		listNamespacesHandler(reg)(w, r.WithContext(access.WithRuntime(r.Context(), rt)))
	})
	check := func(want []string) {
		t.Helper()
		rr := doNamespaces(t, router, caller, "")
		if got := decodeNamespaces(t, rr); rr.Code != http.StatusOK || !slices.Equal(got, want) {
			t.Fatalf("HTTP %d namespaces %v, want %v", rr.Code, got, want)
		}
	}
	check([]string{ns})
	if _, err := store.DB.ExecContext(t.Context(), "DELETE FROM role_permissions WHERE role_name='discovery-reader'"); err != nil {
		t.Fatal(err)
	}
	// A request authenticated before the change cannot borrow that old grant.
	check(nil)
	k, _ := reg.Get("local")
	server := fleetObject("GameServer", ns, "assigned", "current")
	server.SetAnnotations(map[string]string{"gameplane.local/owner-id": strconv.FormatInt(id, 10)})
	if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Create(t.Context(), server, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	check([]string{ns})
}

func TestInventoryDiscoveryRequiresLiveHTTPVisibility(t *testing.T) {
	const ns = scope.DefaultNamespace
	withAllowedNamespaces(t, []string{ns, "empty"})
	store, reg := newTestStore(t), bindingTestRegistry()
	seedRole(t, store, "inventory", "servers:inventory")
	caller := &auth.User{ID: seedUser(t, store, "reader", "inventory", "")}
	bindAccountActor(t, store, caller, "inventory")
	rt := &access.Runtime{Store: store, Registry: reg}
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	MountNamespaces(r, reg)
	check := func(want []string) {
		t.Helper()
		rr := doNamespaces(t, r, caller, "")
		if got := decodeNamespaces(t, rr); rr.Code != 200 || !slices.Equal(got, want) {
			t.Fatalf("namespaces %d %v want %v", rr.Code, got, want)
		}
	}
	check(nil)
	k, _ := reg.Get("local")
	resource := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns)
	gs := fleetObject("GameServer", ns, "arena", "server-uid")
	if _, err := resource.Create(t.Context(), gs, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	check([]string{ns})
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
		VALUES('view',?,'local','local-generation',?,?,'arena','server-uid','server.view','[]')`, caller.ID, ns, "uid-"+ns); err != nil {
		t.Fatal(err)
	}
	check(nil)
	if err := resource.Delete(t.Context(), gs.GetName(), metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	gs.SetUID("replacement")
	if _, err := resource.Create(t.Context(), gs, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	// Only the restricted name is held pending primary-admin review.
	// A different name can still make the namespace discoverable.
	check(nil)
	sibling := fleetObject("GameServer", ns, "sibling", "sibling-uid")
	if _, err := resource.Create(t.Context(), sibling, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	check([]string{ns})
	if err := resource.Delete(t.Context(), sibling.GetName(), metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	check(nil)
	// A hold never retargets the stored rule. Releasing that exact
	// rule restores the independent inventory grant for the new UID.
	result, err := store.DB.ExecContext(t.Context(), "DELETE FROM access_blocks WHERE id='view' AND server_uid='server-uid'")
	if err != nil {
		t.Fatal(err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		t.Fatalf("original Block changed: %d rows, %v", n, err)
	}
	check([]string{ns})
}
