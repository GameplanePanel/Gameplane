package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

func TestCreateAndCloneCheckEverySelectedSecurityField(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t)
	reg := bindingTestRegistry()
	admin := bindingTestAdmin(t, store)
	roles, sessions := bindingTestRouter(t, store, admin, reg)
	ns := scope.DefaultNamespace
	query := "?cluster=remote&namespace=" + ns
	k, _ := reg.Get("remote")
	tmpl := newTemplateObj("selected", nil, nil)
	tmpl.SetUID("selected-uid")
	tmpl.SetGeneration(7)
	if _, err := k.Dynamic.Resource(kube.GVRs["templates"]).Create(ctx, tmpl, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	const role = "selected-security"
	commitScopeRole(t, roles, "create", role, query, map[string]any{
		"permissions": []string{"servers:create", "servers:read", "servers:write", "servers:security", "templates:use"},
		"selections":  map[string][]string{"templates:use": {"selected-uid"}, "servers:security": {"volumeOwnershipCheck"}},
	})
	user := seedUser(t, store, role, "", "")
	path := "/users/" + strconv.FormatInt(user, 10) + "/bindings"
	if resp := remoteBindingRequest(t, roles, http.MethodPost, path, addBindingReq{RoleName: role, Cluster: "remote", Namespace: ns}); resp.Code != http.StatusCreated {
		t.Fatalf("assign provisioner: %d %s", resp.Code, resp.Body)
	}
	perms, err := sessions.LoadPerms(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	actorCtx := auth.WithUser(ctx, &auth.User{ID: user, Perms: perms})
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(&access.Runtime{Registry: reg, Store: store}, rbac.NewFileAccess(reg, reg)))
	MountResources(r, reg, store)
	MountServerSettings(r, reg, nil)
	MountLifecycle(r, reg)
	post := func(path string, body any, want int) *httptest.ResponseRecorder {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(actorCtx, http.MethodPost, path+query, bytes.NewReader(raw))
		r.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("POST %s: %d %s, want %d", path, rec.Code, rec.Body, want)
		}
		return rec
	}
	servers := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns)
	for _, tc := range []struct {
		name          string
		mixed         bool
		create, clone int
	}{
		{"ownership-only", false, http.StatusCreated, http.StatusOK},
		{"mixed-security", true, http.StatusForbidden, http.StatusForbidden},
	} {
		security := map[string]any{"volumeOwnershipCheck": "OnlyWhenWrong"}
		if tc.mixed {
			security["runAsUser"] = map[string]any{"value": int64(1001)}
		}
		obj := fleetObject("GameServer", ns, tc.name, "")
		obj.Object["spec"] = map[string]any{"templateRef": map[string]any{"name": "selected"}, "security": security}
		post("/servers", obj, tc.create)
		if tc.mixed {
			if _, err := servers.Get(ctx, tc.name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
				t.Fatalf("mixed create persisted: %v", err)
			}
		}
		src := obj.DeepCopy()
		src.SetName(tc.name + "-source")
		src.SetUID(types.UID(tc.name + "-uid"))
		src.SetGeneration(4)
		if _, err := servers.Create(ctx, src, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		clone := tc.name + "-clone"
		post("/servers/"+src.GetName()+":clone", map[string]string{"newName": clone}, tc.clone)
		checkScopedCSIRecovery(t, store, k, user, src, post, tc.mixed)
		cloned, err := servers.Get(ctx, clone, metav1.GetOptions{})
		if tc.mixed {
			if !apierrors.IsNotFound(err) {
				t.Fatalf("mixed clone persisted: %v", err)
			}
		} else {
			if err != nil {
				t.Fatal(err)
			}
			value, _, _ := unstructured.NestedString(cloned.Object, "spec", "security", "volumeOwnershipCheck")
			if value != "OnlyWhenWrong" {
				t.Fatalf("selected security field not cloned: %s", value)
			}
		}
	}
}
