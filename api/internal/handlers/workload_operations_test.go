package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

func TestApprovedModuleInstallAndIndependentSourceRights(t *testing.T) {
	src := newSource("games", []any{map[string]any{"name": "reviewed", "latestVersion": "2", "versions": []any{"1", "2"}}})
	src.SetUID("source-generation")
	store, reg := newTestStore(t), bindingTestRegistry()
	k, _ := reg.Get(scope.DefaultCluster)
	if _, err := k.Dynamic.Resource(kube.GVRModuleSource).Create(t.Context(), src, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Dynamic.Resource(kube.GVRModule).Create(t.Context(), newModule("private-install", map[string]any{"name": "hidden-install"}), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	seedRole(t, store, "installer", "modules:install", "modules:installed:read", "modules:catalog:read")
	account := seedUser(t, store, "installer", "installer", "installer-fixture-password")
	pgBind(t, store, account, "installer")
	sessions := auth.NewSessionStore(store)
	sessions.SetWorkloadPolicy(reg, rbac.WorkloadPermissionAllowed)
	token, csrf, err := sessions.Create(t.Context(), account)
	if err != nil {
		t.Fatal(err)
	}
	rt := &access.Runtime{Registry: reg, Store: store}
	router := chi.NewRouter()
	router.Use(sessions.Authenticate, rbac.MiddlewareWithServerAccess(rt, nil))
	MountModulesWithRegistry(router, reg, "gameplane-system")
	call := func(method, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(t.Context(), method, path, bytes.NewReader(raw))
		req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: token})
		req.Header.Set("X-Gameplane-CSRF", csrf)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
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
	if _, err := store.DB.ExecContext(t.Context(), "DELETE FROM role_permissions WHERE role_name='installer' AND permission='modules:installed:read'"); err != nil {
		t.Fatal(err)
	}
	if rr := call(http.MethodGet, "/modules/catalog", nil); rr.Code != 200 || bytes.Contains(rr.Body.Bytes(), []byte("hidden-install")) || !bytes.Contains(rr.Body.Bytes(), []byte("reviewed")) {
		t.Fatalf("catalog-only projection: %d %s", rr.Code, rr.Body)
	}
}

func TestPlacementTemplateMarksContentOverridesWithoutEnvironmentDetails(t *testing.T) {
	ids := map[string]any{"env": "PRIVATE_IDS"}
	packs := map[string]any{"refEnv": "PRIVATE_REF", "apiKeyEnv": "PRIVATE_AUTH"}
	provider := map[string]any{"provider": "modrinth", "modpacks": packs}
	fields := []any{
		map[string]any{"name": "args", "envName": "PRIVATE_IDS", "contentControl": "modpack", "default": "-port=7777"},
		map[string]any{"name": "pack", "envName": "PRIVATE_REF", "default": "private-secret"},
		map[string]any{"name": "auth", "envName": "PRIVATE_AUTH", "type": "enum", "enum": []any{"private-secret"}, "default": "private-secret", "placeholder": "private-secret"},
		map[string]any{"name": "file", "envName": "PRIVATE_AUTH", "target": "file", "default": "ordinary", "contentControl": "mods"},
	}
	tmpl := fleetObject("GameTemplate", "", "game", "template-uid")
	tmpl.Object["spec"] = map[string]any{"configSchema": fields, "capabilities": map[string]any{"mods": map[string]any{
		"idList": ids, "registry": map[string]any{"providers": []any{provider}},
	}}}
	check := func(showArgs bool, controls ...string) {
		t.Helper()
		view := placementTemplate(*tmpl)
		raw, err := json.Marshal(view.Object)
		if err != nil || bytes.Contains(raw, []byte("PRIVATE_")) || bytes.Contains(raw, []byte("private-secret")) {
			t.Fatalf("environment details in placement: %s %v", raw, err)
		}
		schema, _, err := unstructured.NestedSlice(view.Object, "spec", "configSchema")
		if err != nil || len(schema) != len(controls) {
			t.Fatalf("placement schema: %s %v", raw, err)
		}
		if credential := schema[2].(map[string]any); credential["type"] != "password" || credential["enum"] != nil || credential["placeholder"] != nil {
			t.Fatalf("provider credential treated as a visible choice: %s", raw)
		}
		for i, want := range controls {
			got, set := schema[i].(map[string]any)["contentControl"]
			if set != (want != "") || set && got != want {
				t.Fatalf("schema[%d] expected %q: %s", i, want, raw)
			}
			v, hasDefault := schema[i].(map[string]any)["default"]
			if hasDefault != (i == 0 && showArgs || i == 3 && want == "") ||
				hasDefault && v != fields[i].(map[string]any)["default"] {
				t.Fatalf("unexpected default for schema[%d]: %s", i, raw)
			}
		}
	}
	check(false, "mods", "modpack", "protected", "")
	ids["mode"], ids["format"] = "append", " -mods={{ids}}"
	check(true, "appendMods", "modpack", "protected", "")
	fields[0].(map[string]any)["default"] = "-mods=private-secret"
	check(false, "appendMods", "modpack", "protected", "")
	packs["versionEnv"] = "PRIVATE_IDS"
	check(false, "protected", "modpack", "protected", "")
	ids["mode"] = "unknown"
	check(false, "protected", "protected", "protected", "protected")
	if fields[0].(map[string]any)["contentControl"] != "modpack" || fields[2].(map[string]any)["type"] != "enum" {
		t.Fatal("placement hints changed the original schema")
	}
}

func TestPlacementTemplateHidesConsolePasswordDefaults(t *testing.T) {
	tmpl := fleetObject("GameTemplate", "", "game", "template-uid")
	alias := map[string]any{"name": "console-access", "envName": "ADMIN_KEY", "type": "enum", "default": "sensitive", "enum": []any{"sensitive"}, "placeholder": "sensitive"}
	tmpl.Object["spec"] = map[string]any{
		"rcon": map[string]any{"passwordEnv": "ADMIN_KEY"},
		"configSchema": []any{alias, map[string]any{"name": "ADMIN_KEY", "default": "sensitive"}, map[string]any{"name": "other", "type": "string", "default": "unchanged"},
			map[string]any{"name": "token", "type": "password", "default": "sensitive"},
			map[string]any{"name": "tokenAlias", "envName": "token", "default": "sensitive"}},
	}
	view := placementTemplate(*tmpl)
	raw, err := json.Marshal(view.Object)
	if err != nil || bytes.Contains(raw, []byte("sensitive")) || bytes.Count(raw, []byte(`"type":"password"`)) != 4 ||
		!bytes.Contains(raw, []byte("unchanged")) || bytes.Contains(raw, []byte("contentControl")) || alias["type"] != "enum" {
		t.Fatalf("console password in placement or lost ordinary fields: %s %v", raw, err)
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
	tmpl := customTemplate("approved")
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
	user := seedUser(t, store, "provisioner", assignedServersOnly, "provisioner-fixture-password")
	pgBind(t, store, user, assignedServersOnly)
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
	existing := fleetObject("GameServer", ns, "existing", "unchanged-uid")
	existing.Object["spec"] = map[string]any{"templateRef": map[string]any{"name": "approved"}, "env": []any{map[string]any{"name": "PRIVATE", "value": "private-value"}}}
	existing.Object["status"] = map[string]any{"phase": "Running", "hidden": "private-status"}
	if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Create(ctx, existing, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	mounted := chi.NewRouter()
	mounted.Use(rbac.MiddlewareWithServerAccess(rt, rbac.NewFileAccess(reg, reg)))
	MountResources(mounted, reg, store)
	MountFleet(mounted, reg, store)
	callMounted := func(actor *auth.User, method, path string, body any, want int) string {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		r := httptest.NewRequestWithContext(auth.WithUser(ctx, actor), method, path+query, bytes.NewReader(raw))
		mounted.ServeHTTP(rec, r)
		if rec.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	provisioner := auth.UserFromContext(ctx)
	for _, version := range []any{"unknown", "1.7.10+forge", 17.0} {
		invalid := obj.DeepCopy()
		if err := unstructured.SetNestedField(invalid.Object, version, "spec", "version"); err != nil {
			t.Fatal(err)
		}
		if err := permitProvision(req, k, ns, invalid); !errors.Is(err, errScopeDenied) {
			t.Fatalf("undeclared catalog selection %v admitted: %v", version, err)
		}
	}
	for _, missing := range []struct {
		name   string
		ctx    context.Context
		client *kube.Client
	}{
		{"runtime", access.WithRuntime(ctx, nil), k},
		{"actor", access.WithRuntime(t.Context(), rt), k},
		{"client", ctx, reg.Default()},
		{"token", auth.WithMCPToken(ctx, 123), k},
	} {
		candidate := obj.DeepCopy()
		candidate.SetNamespace(ns)
		testRequest := req.WithContext(missing.ctx)
		if !errors.Is(permitProvision(testRequest, missing.client, ns, candidate), errScopeDenied) ||
			!errors.Is(checkProvisionTemplateAt(missing.ctx, missing.client, "remote", ns, candidate), errScopeDenied) ||
			(&registryHandler{}).admitInitialContent(testRequest, missing.client, candidate, nil, false) {
			t.Fatalf("provisioning accepted wrong %s", missing.name)
		}
	}
	withSchedule := obj.DeepCopy()
	if err := unstructured.SetNestedField(withSchedule.Object, "0 1 * * *", "spec", "backupPolicy", "schedule"); err != nil {
		t.Fatal(err)
	}
	if err := permitProvision(req, k, ns, withSchedule); err != nil {
		t.Fatalf("backup policy must reach the separate schedule authorization check: %v", err)
	}
	for field, desired := range map[string]any{
		"customVersion": map[string]any{"version": "1.7.10", "loader": "forge"},
		"mods":          map[string]any{"ids": []any{map[string]any{"id": "12567"}}},
		"modpack":       map[string]any{"provider": "modrinth", "project": "project", "version": "release"},
	} {
		withContent := obj.DeepCopy()
		if err := unstructured.SetNestedField(withContent.Object, desired, "spec", field); err != nil {
			t.Fatal(err)
		}
		if err := permitProvision(req, k, ns, withContent); err != nil {
			t.Fatalf("%s must reach the separate destination content check: %v", field, err)
		}
		if withContent.GetAnnotations()["gameplane.local/provisioned-template-uid"] != "approved-uid" {
			t.Fatalf("%s skipped the template selection", field)
		}
		withContent.SetAnnotations(nil)
		if err := unstructured.SetNestedField(withContent.Object, "custom:latest", "spec", "image"); err != nil {
			t.Fatal(err)
		}
		if err := permitProvision(req, k, ns, withContent); !errors.Is(err, errScopeDenied) {
			t.Fatalf("%s enabled an unreviewed image: %v", field, err)
		}
	}
	fromSnapshot := obj.DeepCopy()
	if err := unstructured.SetNestedField(fromSnapshot.Object, "VolumeSnapshot", "spec", "storage", "dataSource", "kind"); err != nil {
		t.Fatal(err)
	}
	if err := permitProvision(req, k, ns, fromSnapshot); !errors.Is(err, errScopeDenied) {
		t.Fatalf("provision-only role could set a snapshot source: %v", err)
	}
	full := loadedBindingUser(t, sessions, admin)
	if err := permitProvision(req.WithContext(auth.WithUser(ctx, full)), k, ns, fromSnapshot); err != nil {
		t.Fatalf("full writer must reach snapshot provenance validation: %v", err)
	}
	if strings.Contains(callMounted(provisioner, "GET", "/fleet/servers", nil, 200), "unchanged-uid") {
		t.Fatal("provisioner discovered another server")
	}
	callMounted(provisioner, "GET", "/servers/existing", nil, 404)
	custom := obj.DeepCopy()
	custom.SetName("new-custom")
	if err := setServerVersion(custom, "1.7.10+forge"); err != nil {
		t.Fatal(err)
	}
	callMounted(provisioner, "POST", "/servers", custom.Object, 201)
	created, err := k.GetServer(ctx, ns, custom.GetName())
	if err != nil || created.GetAnnotations()["gameplane.local/provisioned-template-uid"] != "approved-uid" ||
		strAt(created, "spec", "customVersion", "loader") != "forge" || strAt(created, "spec", "customVersion", "version") != "1.7.10" {
		t.Fatalf("custom selection was not pinned: %v %v", created, err)
	}
	callMounted(provisioner, "POST", "/servers", obj.Object, 201)
	commitScopeRole(t, router, "create", "inventory-only", query, map[string]any{"permissions": []string{"servers:inventory"}})
	reader := seedUser(t, store, "inventory-user", assignedServersOnly, "")
	if rr := remoteBindingRequest(t, router, "POST", "/users/"+strconv.FormatInt(reader, 10)+"/bindings", addBindingReq{RoleName: "inventory-only", Namespace: ns, Cluster: "remote"}); rr.Code != 201 {
		t.Fatal(rr.Code, rr.Body.String())
	}
	readerPerms, err := sessions.LoadPerms(ctx, reader)
	if err != nil {
		t.Fatal(err)
	}
	inventoryUser := &auth.User{ID: reader, Perms: readerPerms}
	view := callMounted(inventoryUser, "GET", "/fleet/servers", nil, 200)
	if !strings.Contains(view, "unchanged-uid") || !strings.Contains(view, "Running") || strings.Contains(view, "private-value") || strings.Contains(view, "private-status") {
		t.Fatalf("basic inventory projection: %s", view)
	}
	callMounted(inventoryUser, "GET", "/servers/existing/files/list", nil, 403)
	if err := permitProvision(req, k, ns, obj); err != nil {
		t.Fatal(err)
	}
	rr := httptest.NewRecorder()
	(fleetHandler{reg: reg, store: store}).placements(rr, httptest.NewRequestWithContext(ctx, http.MethodGet, "/fleet/placements"+query, nil))
	var result fleetResult[fleetPlacement]
	if err := json.Unmarshal(rr.Body.Bytes(), &result); err != nil || len(result.Items) != 1 || len(result.Items[0].Templates) != 1 || result.Items[0].Templates[0].GetName() != "approved" {
		t.Fatalf("placement response %d %s", rr.Code, rr.Body)
	}
	assertVersionChoices(t, result.Items[0].Templates[0].Object["spec"].(map[string]any))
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
	public := newDestSecret(ns, "uncredentialed")
	public.UID = "public-uid"
	delete(public.StringData, "password")
	cloud := newDestSecret(ns, "cloud")
	cloud.StringData = nil
	cloud.Data = map[string][]byte{
		"repo": []byte("b2:bucket:/archive"), "B2_ACCOUNT_ID": []byte("id"), "B2_ACCOUNT_KEY": []byte("original-key"),
	}
	ssh := newDestSecret(ns, "ssh")
	ssh.StringData = nil
	ssh.Data = map[string][]byte{
		"repo": []byte("sftp:backup@nas:/archive"), destinationSSHKeyKey: []byte("existing-key"), destinationKnownHostsKey: []byte("existing-host"),
	}
	store, reg := newTestStore(t), bindingTestRegistry()
	k, _ := reg.Get(scope.DefaultCluster)
	assignCreatedSecretIdentity(k)
	for _, secret := range []*corev1.Secret{s, public, cloud, ssh} {
		if secret.UID == "" {
			secret.UID = types.UID("identity-" + secret.Name)
		}
		secret.ResourceVersion = "1"
		if _, err := k.Typed.CoreV1().Secrets(ns).Create(t.Context(), secret, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	router := chi.NewRouter()
	router.Use(rbac.MiddlewareWithServerAccess(&access.Runtime{Registry: reg, Store: store}, nil))
	MountDestinations(router, reg)
	sessions := auth.NewSessionStore(store)
	accounts := map[string]int64{}
	for i, verb := range []string{"destinations:create", "destinations:edit", "destinations:replaceCredential"} {
		role := "destination-duty-" + strconv.Itoa(i)
		seedRole(t, store, role, "destinations:read", verb)
		account := seedUser(t, store, role, role, "destination-fixture-password")
		pgBind(t, store, account, role)
		accounts[verb] = account
	}
	send := func(verb string, body destinationCreate) *httptest.ResponseRecorder {
		t.Helper()
		u := loadedBindingUser(t, sessions, accounts[verb])
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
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
	if rr := send("destinations:edit", destinationCreate{Name: public.Name, URL: "s3:updated"}); rr.Code != 200 {
		t.Fatalf("edit uncredentialed repository: %d %s", rr.Code, rr.Body)
	}
	if got, err := k.Typed.CoreV1().Secrets(ns).Get(t.Context(), public.Name, metav1.GetOptions{}); err != nil || got.StringData["repo"] != "s3:updated" {
		t.Fatalf("edited repository was not persisted: %v", err)
	}
	if rr := send("destinations:edit", destinationCreate{Name: s.Name, URL: "s3:changed"}); rr.Code != 403 {
		t.Fatalf("editor redirected retained credential: %d", rr.Code)
	}
	if rr := send("destinations:replaceCredential", destinationCreate{Name: s.Name, Password: "rotation-test-value"}); rr.Code != 200 || bytes.Contains(rr.Body.Bytes(), []byte("rotation-test-value")) {
		t.Fatalf("redacted rotation: %d %s", rr.Code, rr.Body)
	}
	for _, dest := range []*corev1.Secret{cloud, ssh} {
		if rr := send("destinations:edit", destinationCreate{Name: dest.Name, URL: "s3:updated"}); rr.Code != 403 {
			t.Fatalf("redirect of %s with stored provider credentials: %d", dest.Name, rr.Code)
		}
		if rr := send("destinations:replaceCredential", destinationCreate{Name: dest.Name, Password: "rotated-password"}); rr.Code != 200 {
			t.Fatalf("password-only rotation of %s: %d %s", dest.Name, rr.Code, rr.Body)
		}
		got, err := k.Typed.CoreV1().Secrets(ns).Get(t.Context(), dest.Name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		for key, value := range dest.Data {
			if !bytes.Equal(got.Data[key], value) {
				t.Errorf("rotating the password changed %s on %s", key, dest.Name)
			}
		}
		if got.StringData["password"] != "rotated-password" {
			t.Errorf("password was not rotated on %s", dest.Name)
		}
	}
	body := destinationCreate{Name: cloud.Name, Credentials: map[string]string{"B2_ACCOUNT_ID": "new-id", "B2_ACCOUNT_KEY": "new-key"}}
	if rr := send("destinations:edit", body); rr.Code != 403 {
		t.Fatalf("provider credential update with edit permission: %d", rr.Code)
	}
	if rr := send("destinations:replaceCredential", body); rr.Code != 200 || bytes.Contains(rr.Body.Bytes(), []byte("new-key")) {
		t.Fatalf("provider rotation: %d %s", rr.Code, rr.Body)
	}
	got, err := k.Typed.CoreV1().Secrets(ns).Get(t.Context(), cloud.Name, metav1.GetOptions{})
	if err != nil || got.StringData["B2_ACCOUNT_KEY"] != "new-key" || got.StringData["password"] != "rotated-password" {
		t.Fatalf("provider-only rotation did not preserve the repository password: %v", err)
	}
}

func TestDestinationSelectionRequiresCompleteRepository(t *testing.T) {
	store, reg := newTestStore(t), bindingTestRegistry()
	router, _ := bindingTestRouter(t, store, bindingTestAdmin(t, store), reg)
	k, _ := reg.Get("remote")
	ns := scope.DefaultNamespace
	query := "?cluster=remote&namespace=" + ns
	for name, fields := range map[string]map[string]string{
		"legacy":       {"url": "s3:private", "password": "private"},
		"empty":        {"repo": "s3:private", "password": ""},
		"missing-host": {"repo": "sftp:agent@host:/private", "password": "private", destinationSSHKeyKey: "private"},
		"missing-key":  {"repo": "sftp:agent@host:/private", "password": "private", destinationKnownHostsKey: "private"},
		"complete":     {"repo": "sftp:agent@host:/private", "password": "private", destinationSSHKeyKey: "private", destinationKnownHostsKey: "private"},
	} {
		obj := newDestSecret(ns, name)
		obj.UID = types.UID("identity-" + name)
		obj.StringData = fields
		if _, err := k.Typed.CoreV1().Secrets(ns).Create(t.Context(), obj, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		if name == "complete" {
			continue
		}
		body := map[string]any{"operation": "create", "name": "destination-reader", "permissions": []string{"destinations:use"},
			"selections": map[string][]string{"destinations:use": {string(obj.UID)}}}
		if rr := rawBindingRequest(t, router, http.MethodPost, "/scope-roles/preview"+query, body); rr.Code != http.StatusBadRequest {
			t.Fatalf("incomplete target %s accepted: %d %s", name, rr.Code, rr.Body)
		}
	}
	rr := rawBindingRequest(t, router, http.MethodGet, "/scope-roles/options"+query, nil)
	var opts scopeOptions
	if err := json.Unmarshal(rr.Body.Bytes(), &opts); err != nil || rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), "private") {
		t.Fatalf("destination options: %d %s", rr.Code, rr.Body)
	}
	if got := opts.Selections["destinations:use"]; len(got) != 1 || got[0] != (fleetTargetOption{ID: "identity-complete", Name: "complete", Namespace: ns}) {
		t.Fatalf("selectable repositories: %+v", got)
	}
}

func TestDestinationUsePinsLiveSecretWithinNamespace(t *testing.T) {
	store, reg := newTestStore(t), bindingTestRegistry()
	router, sessions := bindingTestRouter(t, store, bindingTestAdmin(t, store), reg)
	k, _ := reg.Get("remote")
	ns := scope.DefaultNamespace
	choices := k.Typed.CoreV1().Secrets(ns)
	for _, name := range []string{"default-repo", "selected-repo", "other-repo"} {
		obj := newDestSecret(ns, name)
		obj.StringData["repo"] = "s3://bucket"
		obj.UID = types.UID("identity-" + name)
		obj.ResourceVersion = "1"
		if _, err := choices.Create(t.Context(), obj, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	query := "?cluster=remote&namespace=" + ns
	role := "use-selected-destination"
	commitScopeRole(t, router, "create", role, query, map[string]any{"permissions": []string{"destinations:use"},
		"selections": map[string][]string{"destinations:use": {"identity-selected-repo"}}})
	user := seedUser(t, store, "destination-user", assignedServersOnly, "")
	rr := remoteBindingRequest(t, router, "POST", "/users/"+strconv.FormatInt(user, 10)+"/bindings", addBindingReq{RoleName: role, Namespace: ns, Cluster: "remote"})
	if rr.Code != 201 {
		t.Fatal(rr.Code, rr.Body.String())
	}
	perms, err := sessions.LoadPerms(t.Context(), user)
	if err != nil {
		t.Fatal(err)
	}
	rt := &access.Runtime{Store: store, Registry: reg}
	ctx := access.WithRuntime(auth.WithUser(t.Context(), &auth.User{ID: user, Perms: perms}), rt)
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	MountDestinations(r, reg)
	get := func(path string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", path+query, nil))
		if w.Code != status {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	if raw := get("/backup-destinations", 200); !strings.Contains(raw, "selected-repo") || strings.Contains(raw, "other-repo") || strings.Contains(raw, "s3://") || strings.Contains(raw, "password") {
		t.Fatalf("use-only destination projection: %s", raw)
	}
	get("/backup-destinations/selected-repo", 200)
	get("/backup-destinations/other-repo", 404)
	b := access.Binding{Server: access.Server{Target: access.Target{Cluster: "remote", Namespace: ns}, Object: fleetObject("GameServer", ns, "arena", "arena-uid")}}
	repository := func(name string) (string, bool) {
		job := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"strategy": "restic-snapshot", "repoRef": map[string]any{"name": name}}}}
		return approvedRepository(ctx, k, b, job)
	}
	if uid, ok := repository("selected-repo"); !ok || uid != "identity-selected-repo" {
		t.Fatal("selected repository refused", uid, ok)
	}
	if _, ok := repository("other-repo"); ok {
		t.Fatal("unselected repository reached backup admission")
	}
	selected, err := choices.Get(ctx, "selected-repo", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	delete(selected.StringData, "password")
	if _, err := choices.Update(ctx, selected, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	get("/backup-destinations/selected-repo", 404)
	if strings.Contains(get("/backup-destinations", 200), "selected-repo") {
		t.Fatal("incomplete selected destination remained discoverable")
	}
	if _, ok := repository("selected-repo"); ok {
		t.Fatal("incomplete selected destination remained authorized")
	}
	if err := choices.Delete(ctx, "selected-repo", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	replace := newDestSecret(ns, "selected-repo")
	replace.StringData["repo"] = "s3://bucket"
	replace.UID = "replacement"
	replace.ResourceVersion = "1"
	if _, err := choices.Create(ctx, replace, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	get("/backup-destinations/selected-repo", 404)
	if _, ok := repository("selected-repo"); ok {
		t.Fatal("same-name replacement inherited old selection")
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
	if err := json.Unmarshal(rr.Body.Bytes(), &page); err != nil || rr.Code != http.StatusOK || page.Total != 1 || len(page.Items) != 1 || page.Items[0].Subject != "match" {
		t.Fatalf("scope audit %d %s", rr.Code, rr.Body)
	}
}
