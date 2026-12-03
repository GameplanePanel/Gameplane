package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

func TestApprovedModuleInstallAndIndependentSourceRights(t *testing.T) {
	src := newSource("games", []any{map[string]any{"name": "reviewed", "latestVersion": "2", "versions": []any{"1", "2"}}})
	src.SetUID("source-generation")
	k := fakeKubeClient(src, newModule("private-install", map[string]any{"name": "hidden-install"}))
	reg := clusterTestRegistry(k)
	rt := &access.Runtime{Registry: reg}
	u := &auth.User{ID: 17, Perms: map[string]map[string]map[string]struct{}{"local": {"*": {"modules:install": {}, "modules:installed:read": {}, "modules:catalog:read": {}}}}}
	router := rbac.MiddlewareWithServerAccess(rt, nil)(mountModulesRouter(k))
	call := func(method, path string, body any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		ctx := auth.WithUser(t.Context(), u)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, method, path, bytes.NewReader(raw)))
		return rec
	}
	if rr := call(http.MethodPost, "/modules", installRequest{Source: "games", Module: "reviewed", Version: "2"}); rr.Code != 201 {
		t.Fatalf("approved module: %d %s", rr.Code, rr.Body)
	}
	stored, err := k.Dynamic.Resource(kube.GVRModule).Get(t.Context(), "reviewed", metav1.GetOptions{})
	if err != nil || stored.GetAnnotations()["gameplane.local/approved-source-uid"] != "source-generation" {
		t.Fatalf("source identity not pinned: %v %v", stored, err)
	}
	for _, q := range []struct {
		path string
		body any
	}{
		{"/modules", installRequest{Source: "games", Module: "missing"}}, {"/modules", installRequest{Source: "games", Module: "reviewed", Version: "3"}}, {"/modules/sources", map[string]string{"type": "upload", "name": "mine"}},
	} {
		if rr := call(http.MethodPost, q.path, q.body); rr.Code != 403 {
			t.Errorf("adjacent module or source mutation %s: %d %s", q.path, rr.Code, rr.Body)
		}
	}
	delete(u.Perms["local"]["*"], "modules:installed:read")
	if rr := call(http.MethodGet, "/modules/catalog", nil); rr.Code != 200 || bytes.Contains(rr.Body.Bytes(), []byte("hidden-install")) || !bytes.Contains(rr.Body.Bytes(), []byte("reviewed")) {
		t.Fatalf("catalog-only projection: %d %s", rr.Code, rr.Body)
	}
}

func TestProvisionerUsesOnlyReviewedTemplateUID(t *testing.T) {
	store := newTestStore(t)
	reg := bindingTestRegistry()
	admin := bindingTestAdmin(t, store)
	router, sessions := bindingTestRouter(t, store, admin, reg)
	ns := scope.DefaultNamespace
	query := "?cluster=remote&namespace=" + ns
	k, _ := reg.Get("remote")
	tmpl := newTemplateObj("approved", nil, nil)
	tmpl.SetUID("approved-uid")
	if _, err := k.Dynamic.Resource(kube.GVRs["templates"]).Create(t.Context(), tmpl, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	other := tmpl.DeepCopy()
	other.SetName("unapproved")
	other.SetUID("other-uid")
	if _, err := k.Dynamic.Resource(kube.GVRs["templates"]).Create(t.Context(), other, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	role := "provisioner"
	body := map[string]any{"permissions": []string{"servers:create", "templates:use"}, "selections": map[string][]string{"templates:use": {"approved-uid"}}}
	commitScopeRole(t, router, "create", role, query, body)
	user := seedUser(t, store, "provisioner", "", "")
	path := "/users/" + strconv.FormatInt(user, 10) + "/bindings"
	if r := remoteBindingRequest(t, router, http.MethodPost, path, addBindingReq{RoleName: role, Namespace: ns, Cluster: "remote"}); r.Code != 201 {
		t.Fatalf("binding %d %s", r.Code, r.Body)
	}
	perms, err := sessions.LoadPerms(t.Context(), user)
	if err != nil {
		t.Fatal(err)
	}
	ctx := auth.WithUser(t.Context(), &auth.User{ID: user, Perms: perms})
	rt := &access.Runtime{Registry: reg, Store: store}
	ctx = access.WithRuntime(ctx, rt)
	obj := &unstructured.Unstructured{Object: map[string]any{"metadata": map[string]any{"name": "new"}, "spec": map[string]any{"templateRef": map[string]any{"name": "approved"}}}}
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/servers"+query, nil)
	if err := permitProvision(req, k, ns, obj); err != nil {
		t.Fatal(err)
	}
	rr := httptest.NewRecorder()
	(fleetHandler{reg: reg, store: store}).placements(rr, httptest.NewRequestWithContext(ctx, http.MethodGet, "/fleet/placements"+query, nil))
	var result fleetResult[fleetPlacement]
	if err := json.Unmarshal(rr.Body.Bytes(), &result); err != nil || len(result.Items) != 1 || len(result.Items[0].Templates) != 1 || result.Items[0].Templates[0].GetName() != "approved" {
		t.Fatalf("placement response %d %s", rr.Code, rr.Body)
	}
	_ = unstructured.SetNestedField(obj.Object, "unapproved", "spec", "templateRef", "name")
	obj.SetAnnotations(nil)
	if err := permitProvision(req, k, ns, obj); err == nil {
		t.Fatal("unapproved template permitted")
	}
	_ = unstructured.SetNestedField(obj.Object, "approved", "spec", "templateRef", "name")
	tmpl.SetUID("replacement")
	if _, err := k.Dynamic.Resource(kube.GVRs["templates"]).Update(ctx, tmpl, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := permitProvision(req, k, ns, obj); err == nil {
		t.Fatal("replacement template permitted")
	}
}

func TestDestinationCreateAndCredentialRotationAreIndependent(t *testing.T) {
	ns := scope.DefaultNamespace
	s := newDestSecret(ns, "existing")
	s.UID = "repo-uid"
	k := fakeKubeClient()
	k.Typed = kubefake.NewClientset(s)
	reg := clusterTestRegistry(k)
	router := rbac.MiddlewareWithServerAccess(&access.Runtime{Registry: reg}, nil)(mountDestRouter(k))
	send := func(verb string, body destinationCreate) *httptest.ResponseRecorder {
		u := &auth.User{ID: 12, Perms: map[string]map[string]map[string]struct{}{"local": {ns: {"destinations:read": {}, verb: {}}}}}
		raw, _ := json.Marshal(body)
		req := httptest.NewRequestWithContext(auth.WithUser(t.Context(), u), http.MethodPost, "/backup-destinations", bytes.NewReader(raw))
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)
		return rr
	}
	if rr := send("destinations:create", destinationCreate{Name: "fresh", URL: "s3:approved", Password: "initial"}); rr.Code != 200 || bytes.Contains(rr.Body.Bytes(), []byte("initial")) {
		t.Fatalf("create: %d %s", rr.Code, rr.Body)
	}
	if rr := send("destinations:create", destinationCreate{Name: s.Name, URL: "s3:changed", Password: "changed"}); rr.Code != 403 {
		t.Fatalf("create overwrote existing credential: %d", rr.Code)
	}
	if rr := send("destinations:edit", destinationCreate{Name: s.Name, URL: "s3:changed"}); rr.Code != 403 {
		t.Fatalf("editor redirected retained credential: %d", rr.Code)
	}
	if rr := send("destinations:replaceCredential", destinationCreate{Name: s.Name, Password: "rotation-test-value"}); rr.Code != 200 || bytes.Contains(rr.Body.Bytes(), []byte("rotation-test-value")) {
		t.Fatalf("redacted rotation: %d %s", rr.Code, rr.Body)
	}
}

func TestScopeAuditFiltersBeforeTotalAndPage(t *testing.T) {
	store := newTestStore(t)
	reg := bindingTestRegistry()
	person := bindingTestAdmin(t, store)
	r, _ := bindingTestRouter(t, store, person, reg)
	write := func(id scope.WorkloadIdentity, subject string) {
		h := audit.Middleware(audit.New(store))(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			audit.Attribute(req.Context(), id, "example", subject)
			w.WriteHeader(204)
		}))
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/synthetic", nil))
	}
	id, err := reg.ResolveWorkloadScope(t.Context(), "remote", scope.DefaultNamespace)
	if err != nil {
		t.Fatal(err)
	}
	write(id, "match")
	other := id
	other.NamespaceUID = "recreated"
	write(other, "hidden")
	other = id
	other.RegistrationUID = "former-registration"
	write(other, "also-hidden")
	write(scope.WorkloadIdentity{}, "unknown")
	rr := rawBindingRequest(t, r, http.MethodGet, "/scope-audit?cluster=remote&namespace="+scope.DefaultNamespace+"&limit=1", nil)
	var page struct {
		Total int
		Items []scopedAuditEvent
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &page); err != nil || page.Total != 1 || len(page.Items) != 1 || page.Items[0].Subject != "match" {
		t.Fatalf("scope audit %d %s", rr.Code, rr.Body)
	}
}
