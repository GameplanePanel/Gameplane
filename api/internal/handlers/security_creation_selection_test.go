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
	previewClone := func(source, name string, allowed bool) {
		t.Helper()
		req := httptest.NewRequestWithContext(actorCtx, http.MethodGet, "/servers/"+source+"/access/clone"+query+"&newName="+name, nil)
		response := httptest.NewRecorder()
		r.ServeHTTP(response, req)
		var decision struct {
			Permitted  bool  `json:"permitted"`
			Generation int64 `json:"sourceGeneration"`
		}
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &decision) != nil || decision.Permitted != allowed || decision.Generation != 4 {
			t.Fatalf("clone preview for %s: %d %s (want permitted %t)", source, response.Code, response.Body, allowed)
		}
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
		src.SetResourceVersion("1")
		src.SetGeneration(4)
		if _, err := servers.Create(ctx, src, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		clone := tc.name + "-clone"
		previewClone(src.GetName(), clone, !tc.mixed)
		post("/servers/"+src.GetName()+":clone", map[string]any{"newName": clone, "sourceGeneration": 4}, tc.clone)
		if !tc.mixed {
			post("/servers/"+src.GetName()+":clone", map[string]any{"newName": clone + "-new", "sourceGeneration": 3}, http.StatusConflict)
			_, err := store.DB.ExecContext(ctx, `INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
				VALUES('source-field',?,'remote','remote-generation',?,?,?,?,'settings.security.view','[{"field":"runAsGroup"}]')`, user, ns, "uid-"+ns, src.GetName(), string(src.GetUID()))
			if err != nil {
				t.Fatal(err)
			}
			previewClone(src.GetName(), clone+"-other", true)
			post("/servers/"+src.GetName()+":clone", map[string]string{"newName": clone + "-other"}, http.StatusOK)
			if _, err = store.DB.ExecContext(ctx, `UPDATE access_blocks SET selectors='[{"field":"volumeOwnershipCheck"}]' WHERE id='source-field'`); err != nil {
				t.Fatal(err)
			}
			previewClone(src.GetName(), clone+"-hold", false)
			post("/servers/"+src.GetName()+":clone", map[string]string{"newName": clone + "-hold"}, http.StatusForbidden)
			if _, err = store.DB.ExecContext(ctx, `DELETE FROM access_blocks WHERE id='source-field'`); err != nil {
				t.Fatal(err)
			}
		}
		checkScopedCSIRecovery(t, store, k, user, src, post, tc.mixed)
		if !tc.mixed {
			// Placement and direct source reads alone do not authorize a clone.
			const placement = "clone-placement"
			commitScopeRole(t, roles, "create", placement, query, map[string]any{
				"permissions": []string{"servers:create", "templates:use", "servers:security"},
				"selections":  map[string][]string{"templates:use": {"selected-uid"}, "servers:security": {"volumeOwnershipCheck"}},
			})
			owner := seedUser(t, store, placement, "", "")
			ownerPath := "/users/" + strconv.FormatInt(owner, 10) + "/bindings"
			if response := remoteBindingRequest(t, roles, http.MethodPost, ownerPath, addBindingReq{RoleName: placement, Cluster: "remote", Namespace: ns}); response.Code != http.StatusCreated {
				t.Fatalf("assign clone placement: %s", response.Body)
			}
			if _, err := store.DB.ExecContext(ctx, `INSERT INTO server_access_memberships(user_id,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,grants)
				VALUES(?,'remote','remote-generation',?,?,?,?,'[{"action":"server.view"},{"action":"settings.security.view","selectors":[{"field":"volumeOwnershipCheck"}]}]')`,
				owner, ns, "uid-"+ns, src.GetName(), string(src.GetUID())); err != nil {
				t.Fatal(err)
			}
			ownerPerms, err := sessions.LoadPerms(ctx, owner)
			if err != nil {
				t.Fatal(err)
			}
			originalActor := actorCtx
			actorCtx = auth.WithUser(ctx, &auth.User{ID: owner, Username: placement, Perms: ownerPerms})
			freshName := clone + "-owned"
			previewClone(src.GetName(), freshName, false)
			post("/servers/"+src.GetName()+":clone", map[string]string{"newName": freshName}, http.StatusForbidden)
			src.SetAnnotations(map[string]string{ownerIDAnnotation: strconv.FormatInt(owner, 10)})
			if _, err = servers.Update(ctx, src, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			previewClone(src.GetName(), freshName, true)
			post("/servers/"+src.GetName()+":clone", map[string]string{"newName": freshName}, http.StatusOK)
			fresh, err := servers.Get(ctx, freshName, metav1.GetOptions{})
			if err != nil || fresh.GetAnnotations()[ownerIDAnnotation] != strconv.FormatInt(owner, 10) {
				t.Fatalf("caller ownership not stamped: %v, %v", fresh, err)
			}
			// Provisioning a template supplies neither schedule nor destination
			// authority, even to the owner of a clone's source.
			policy := map[string]any{"schedule": "0 2 * * *", "repoRef": map[string]any{"name": "approved", "key": "repo"}}
			policySource := src.DeepCopy()
			if err := unstructured.SetNestedMap(policySource.Object, policy, "spec", "backupPolicy"); err != nil {
				t.Fatal(err)
			}
			if _, err = servers.Update(ctx, policySource, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			newServer := fleetObject("GameServer", ns, freshName+"-policy", "")
			newServer.Object["spec"] = policySource.Object["spec"]
			post("/servers", newServer, http.StatusForbidden)
			previewClone(src.GetName(), newServer.GetName(), false)
			post("/servers/"+src.GetName()+":clone", map[string]string{"newName": newServer.GetName()}, http.StatusForbidden)
			if _, err = servers.Get(ctx, newServer.GetName(), metav1.GetOptions{}); !apierrors.IsNotFound(err) {
				t.Fatalf("unauthorized policy persisted: %v", err)
			}
			// The same owner cannot clone a template outside the reviewed placement.
			otherTemplate := newTemplateObj("unselected", nil, nil)
			otherTemplate.SetUID("other-template")
			if _, err = k.Dynamic.Resource(kube.GVRs["templates"]).Create(ctx, otherTemplate, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			if err = unstructured.SetNestedField(src.Object, "unselected", "spec", "templateRef", "name"); err != nil {
				t.Fatal(err)
			}
			if _, err = servers.Update(ctx, src, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			previewClone(src.GetName(), freshName+"-other", false)
			post("/servers/"+src.GetName()+":clone", map[string]string{"newName": freshName + "-other"}, http.StatusForbidden)
			actorCtx = originalActor
		}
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
