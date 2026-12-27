package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestDestinationConditionalMutationBindsWorkloadAndVersion(t *testing.T) {
	store, reg := newTestStore(t), bindingTestRegistry()
	actor := loadedBindingUser(t, auth.NewSessionStore(store), bindingTestAdmin(t, store))
	ctx := auth.WithUser(t.Context(), actor)
	const collection = "/backup-destinations"
	const item = collection + "/repo"
	const save = `{"name":"repo","url":"rest:https://new/repo","password":"new-password"}`
	for _, cl := range []string{"local", "remote"} {
		k, _ := reg.Get(cl)
		s := newDestSecret(scope.DefaultNamespace, "repo")
		s.UID = "same-uid"
		s.ResourceVersion = "12"
		s.StringData = map[string]string{"repo": "rest:https://host/repo?auth=omitted-token", "password": "old-password"}
		if _, err := k.Typed.CoreV1().Secrets(s.Namespace).Create(ctx, s, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(&access.Runtime{Registry: reg, Store: store}, nil))
	MountDestinations(r, reg)
	call := func(method, path, raw string, headers http.Header, want int) string {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(raw))
		if headers != nil {
			req.Header = headers
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		got := w.Body.String()
		if w.Code != want || strings.Contains(got, "new-password") || strings.Contains(got, "old-password") || strings.Contains(got, "omitted-token") {
			t.Fatalf("%s %s wanted %d, got %d %s", method, path, want, w.Code, got)
		}
		return got
	}
	read := func(path string) destinationView {
		t.Helper()
		var got destinationView
		if err := json.Unmarshal([]byte(call("GET", path, "", nil, 200)), &got); err != nil {
			t.Fatal(err)
		}
		if got.Name != "repo" || got.UID != "same-uid" || got.URL != "rest:https://host/repo" || !got.URLRedacted || len(got.Version) < 3 || !strings.HasPrefix(got.Version, "\"") || !strings.HasSuffix(got.Version, "\"") {
			t.Fatalf("destination projection %+v", got)
		}
		return got
	}
	local := read(item)
	remote := read(item + "?cluster=remote")
	if remote.Version == local.Version {
		t.Fatal("version receipt accepted across workload registrations")
	}
	var list destinationListResp
	if err := json.Unmarshal([]byte(call("GET", collection, "", nil, 200)), &list); err != nil || len(list.Items) != 1 || list.Items[0] != local {
		t.Fatalf("list vs item %+v %v", list, err)
	}
	match := http.Header{"If-Match": {local.Version}}
	add := http.Header{"If-None-Match": {"*"}}
	for _, header := range []http.Header{add, {"If-Match": {remote.Version}}, {"If-Match": {local.Version, local.Version}}, {"If-Match": {"*"}}, {"If-Match": {local.Version}, "If-None-Match": {"*"}}} {
		call("POST", collection, save, header, 412)
	}
	call("POST", collection, `{"name":"missing","url":"rest:https://host","password":"p"}`, match, 412)
	call("DELETE", item, "", add, 412)
	call("DELETE", item+"?cluster=remote", "", match, 412)
	call("POST", collection, `{"name":"repo","url":"rest:https://host/repo","password":"replacement"}`, match, 400)
	for _, body := range []string{
		`{"name":"repo","url":"rest:https://new/repo","password":"__gameplane_redacted__"}`,
		`{"name":"repo","password":"__gameplane_redacted__"}`,
		`{"name":"repo","password":"new-password","credentials":null}`,
		`{"name":"repo","url":null,"password":"new-password"}`,
		`{"name":"repo","url":"rest:https://new/repo","password":null}`,
	} {
		call("POST", collection, body, match, 400)
	}
	k, _ := reg.Get("local")
	assignCreatedSecretIdentity(k)
	secrets := k.Typed.CoreV1().Secrets(scope.DefaultNamespace)
	stored, err := secrets.Get(ctx, "repo", metav1.GetOptions{})
	if err != nil || stored.StringData["password"] != "old-password" || !strings.Contains(stored.StringData["repo"], "omitted-token") {
		t.Fatalf("rejected changes persisted: %v", err)
	}
	stored.ResourceVersion = "13"
	if _, err := secrets.Update(ctx, stored, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	call("DELETE", item, "", match, 412)
	call("POST", collection, save, match, 412)
	now := read(item)
	var updated destinationView
	if err := json.Unmarshal([]byte(call("POST", collection, save, http.Header{"If-Match": {now.Version}}, 200)), &updated); err != nil || updated.Version == "" {
		t.Fatalf("invalid edit receipt: %v", err)
	}
	current, err := secrets.Get(ctx, "repo", metav1.GetOptions{})
	if err != nil || current.StringData["password"] != "new-password" || current.StringData["repo"] != "rest:https://new/repo" {
		t.Fatalf("updated target: %v", err)
	}
	call("DELETE", item, "", http.Header{"If-Match": {updated.Version}}, 204)
	call("POST", collection, save, add, 200)
}

func TestDestinationFiltersForeignRecordsAndRechecksAuthorization(t *testing.T) {
	store, reg := newTestStore(t), bindingTestRegistry()
	seedRole(t, store, "review-destination", "destinations:read", "destinations:delete", "destinations:replaceCredential")
	account := seedUser(t, store, "destination-operator", "review-destination", "")
	pgBind(t, store, account, "review-destination")
	user := loadedBindingUser(t, auth.NewSessionStore(store), account)
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(&access.Runtime{Registry: reg, Store: store}, nil))
	MountDestinations(r, reg)
	k, _ := reg.Get("local")
	dyn := k.Typed.(*kubefake.Clientset)
	wanted := newDestSecret(scope.DefaultNamespace, "approved")
	wanted.UID = "secret"
	wanted.ResourceVersion = "1"
	other := wanted.DeepCopy()
	other.Namespace = "sibling"
	other.Name = "hidden"
	deleting := wanted.DeepCopy()
	deleting.Name = "deleting"
	now := metav1.Now()
	deleting.DeletionTimestamp = &now
	dyn.PrependReactor("list", "secrets", func(ktesting.Action) (bool, runtime.Object, error) {
		return true, &corev1.SecretList{Items: []corev1.Secret{*other, *deleting, *wanted}}, nil
	})
	if rr := doWithUser(t, r, "GET", "/backup-destinations", nil, user); rr.Code != 200 || strings.Contains(rr.Body.String(), "hidden") || strings.Contains(rr.Body.String(), "deleting") || !strings.Contains(rr.Body.String(), "approved") {
		t.Fatalf("foreign records projected: %d %s", rr.Code, rr.Body)
	}
	next := wanted.DeepCopy()
	dyn.PrependReactor("get", "secrets", func(ktesting.Action) (bool, runtime.Object, error) { return true, next.DeepCopy(), nil })
	for _, change := range []func(*corev1.Secret){
		func(s *corev1.Secret) { s.Namespace = "other" }, func(s *corev1.Secret) { s.Name = "sibling" }, func(s *corev1.Secret) { s.UID = "" }, func(s *corev1.Secret) { s.ResourceVersion = "" }, func(s *corev1.Secret) { s.DeletionTimestamp = &now },
	} {
		next = wanted.DeepCopy()
		change(next)
		if rr := doWithUser(t, r, "DELETE", "/backup-destinations/approved", nil, user); rr.Code == 204 {
			t.Fatal("deleted unverified secret")
		}
	}
	next = wanted.DeepCopy()
	if _, err := store.DB.ExecContext(t.Context(), "DELETE FROM role_permissions WHERE role_name='review-destination'"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/backup-destinations/approved", nil},
		{"GET", "/backup-destinations", nil},
		{"DELETE", "/backup-destinations/approved", nil},
		{"POST", "/backup-destinations", destinationCreate{Name: "approved", Password: "rotation"}},
	} {
		if rr := doWithUser(t, r, tc.method, tc.path, tc.body, user); rr.Code != 403 {
			t.Fatalf("stale %s %s: %d", tc.method, tc.path, rr.Code)
		}
	}
	for _, a := range dyn.Actions() {
		if a.GetVerb() == "delete" || a.GetVerb() == "patch" {
			t.Fatalf("mutation for a stale target or grant: %v", a)
		}
	}
}

func TestDestinationRejectsAmbiguousBodiesAndMaskedPasswords(t *testing.T) {
	k := fakeKubeClient()
	r := mountDestRouter(t, k)
	for _, body := range []string{
		`{"name":"repo","url":"s3:safe","URL":"s3:other","password":"p"}`,
		`{"name":"repo","url":"s3:safe","password":"p","unknown":true}`,
		`{"name":"repo","url":"s3:safe","password":"p"}{}`,
		`{"name":"repo","url":"rest:https://user:***@host/repo","password":"p"}`,
		`{"name":"repo","url":"rest:https://user:***","password":"p"}`,
		`{"name":"repo","url":"s3:safe","password":"__gameplane_redacted__"}`,
		`{"name":"repo","url":"s3:safe","password":"p","credentials":{"AWS_ACCESS_KEY_ID":"a","AWS_SECRET_ACCESS_KEY":" __gameplane_redacted__ "}}`,
		`{"name":"repo","url":"s3:safe","password":"p","credentials":{"AWS_DEFAULT_REGION":null}}`,
		`{"name":"repo","url":"s3:safe","password":"p","credentials":null}`,
		`{"name":"repo","url":"s3:safe","password":"p","knownHosts":null}`,
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "POST", "/backup-destinations", strings.NewReader(body)))
		if w.Code != 400 {
			t.Fatalf("ambiguous request: %d %s", w.Code, w.Body)
		}
	}
	for _, action := range k.Typed.(*kubefake.Clientset).Actions() {
		if action.GetResource().Resource == "secrets" {
			t.Fatal("invalid input reached the credential store")
		}
	}
}
