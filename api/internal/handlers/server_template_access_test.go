package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/GameplanePanel/gameplane/bundlefetch/provenance"
)

// Ownership supplies template access. A retired collaborator annotation does not.
func TestServerTemplate_OwnershipWithoutTemplatesRead(t *testing.T) {
	k := fakeKubeClient(catalogWithoutPasswords())
	gs := serverWithConfig("alpha", plainConfig())
	gs.SetAnnotations(map[string]string{
		"gameplane.local/owner-id": "7",
		collaboratorsAnnotation:    "9, 42",
	})
	if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(redactNS).Create(t.Context(), gs, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	rt := fakeWorkloadRuntime(t, k, scope.DefaultCluster)
	owner, former := &auth.User{ID: 7}, &auth.User{ID: 42}
	seedFleetActor(t, rt, owner)
	seedFleetActor(t, rt, former)
	seedRole(t, rt.Store, "servers-only", "servers:read")
	reader := workloadTestActor(t, rt.Store, "server-reader", "servers-only")
	seedRole(t, rt.Store, "catalog-only", "templates:read")
	catalog := workloadTestActor(t, rt.Store, "catalog-reader", "catalog-only")
	router := authenticatedWorkloadRoutes(rt, nil)
	get := func(u *auth.User) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(auth.WithUser(t.Context(), u), http.MethodGet, "/servers/alpha/template", nil)
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)
		return rr
	}

	t.Run("retired collaborator", func(t *testing.T) {
		if rr := get(former); rr.Code != http.StatusNotFound {
			t.Fatalf("former collaborator template read: %d", rr.Code)
		}
	})
	t.Run("owner", func(t *testing.T) {
		rr := get(owner)
		var got map[string]any
		if rr.Code != http.StatusOK || json.Unmarshal(rr.Body.Bytes(), &got) != nil {
			t.Fatalf("unexpected answer: %d %s", rr.Code, rr.Body)
		}
		md, _ := got["metadata"].(map[string]any)
		if md["name"] != catalogWithoutPasswords().GetName() || strings.Contains(rr.Body.String(), "configSchema") {
			t.Fatalf("unexpected template: %v", got["metadata"])
		}
	})

	t.Run("server reader receives display controls only", func(t *testing.T) {
		if rr := get(reader); rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), "configSchema") {
			t.Fatalf("server-only template read: %d %s", rr.Code, rr.Body)
		}
	})
	t.Run("catalog reader without a server grant", func(t *testing.T) {
		if rr := get(catalog); rr.Code != http.StatusNotFound || strings.Contains(rr.Body.String(), "configSchema") {
			t.Fatalf("template read without server visibility: %d %s", rr.Code, rr.Body)
		}
	})
}

func TestLostSignedProofPreservesIndependentServerAccess(t *testing.T) {
	store := newTestStore(t)
	actor := &auth.User{ID: seedUser(t, store, "signed-reader", "viewer", "")}
	ctx := auth.WithUser(t.Context(), actor)
	client, tmpl := publicationClient(t, "local", "arena-module")
	reg := kube.NewRegistry("local")
	reg.Set("local", client)
	rt := access.Runtime{Registry: reg, Store: store, OperatorNamespace: publicationOperatorNS}
	const ns = scope.DefaultNamespace
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO server_access_memberships(user_id,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,grants)
		VALUES(?,'local','reg-local',?,'ns-local','arena','server-local','[{"action":"server.view"}]')`, actor.ID, ns); err != nil {
		t.Fatal(err)
	}
	check := func(identity string) {
		t.Helper()
		server, err := rt.Resolve(ctx, "local", ns, "arena")
		if err != nil || server.Target.Template != identity {
			t.Fatalf("effective identity %q %v", server.Target.Template, err)
		}
		snapshot, err := access.Load(ctx, store, actor.ID, server.Target)
		if err != nil {
			t.Fatal(err)
		}
		view := access.Request{Action: "server.view", Operation: access.Projection("server.view")}
		if d := snapshot.Decide(view, server.Gates(ctx)); d.Status != access.Permitted {
			t.Fatalf("independent view lost: %+v", d)
		}
	}
	check(publicationIdentity)
	if err := client.Typed.CoreV1().ConfigMaps(publicationOperatorNS).Delete(ctx, tmpl.GetAnnotations()[provenance.ProofAnnotation], metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	check("")
}

func TestEffectiveTemplateRechecksRestrictedLogHint(t *testing.T) {
	for _, change := range []string{"allowed", "blocked", "revoked", "expired"} {
		t.Run(change, func(t *testing.T) {
			rt, user, k, gs := inlineTestPlacement(t)
			ctx := t.Context()
			if _, err := rt.Store.DB.ExecContext(ctx, `INSERT INTO server_access_memberships(user_id,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,grants)
 VALUES(?,'local','local-generation',?,?,'arena','server-uid','[{"action":"server.view"},{"action":"logs.download"}]')`, user.ID, gs.GetNamespace(), "uid-"+gs.GetNamespace()); err != nil {
				t.Fatal(err)
			}
			templates := k.Dynamic.Resource(kube.GVRs["templates"])
			tmpl, err := templates.Get(ctx, "game", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			tmpl.Object["spec"] = map[string]any{"logPath": "/data/private/game.log", "hasGameLog": false}
			if _, err := templates.Update(ctx, tmpl, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			if change == "blocked" {
				if err := blockContentAction(ctx, rt, user.ID, "logs.download"); err != nil {
					t.Fatal(err)
				}
			}
			router := chi.NewRouter()
			router.Use(rbac.MiddlewareWithServerAccess(rt, nil))
			router.Get("/servers/{name}/template", func(w http.ResponseWriter, req *http.Request) {
				switch change {
				case "revoked":
					err = blockContentAction(req.Context(), rt, user.ID, "logs.download")
				case "expired":
					_, err = rt.Store.DB.ExecContext(req.Context(), "UPDATE users SET session_epoch=session_epoch+1 WHERE id=?", user.ID)
				}
				if err != nil {
					t.Fatal(err)
				}
				effectiveTemplateHandler(rt.Registry)(w, req)
			})
			rec := doWithUser(t, router, http.MethodGet, "/servers/arena/template", nil, user)
			body := rec.Body.String()
			status := http.StatusOK
			if change == "revoked" || change == "expired" {
				status = http.StatusForbidden
			}
			if rec.Code != status || strings.Contains(body, "logPath") || strings.Contains(body, "/data/private") ||
				strings.Contains(body, "hasGameLog") != (change == "allowed") || change == "allowed" && !strings.Contains(body, `"hasGameLog":true`) {
				t.Fatalf("%s: got %d %s", change, rec.Code, body)
			}
		})
	}
}

func TestEffectiveTemplateHintsAreDerivedForBothReaderTypes(t *testing.T) {
	rt, reader, k, _ := contentTestPlacement(t)
	admin := &auth.User{ID: seedUser(t, rt.Store, "catalog-admin", "admin", "")}
	bindAccountActor(t, rt.Store, admin, "admin")
	templates := k.Dynamic.Resource(kube.GVRs["templates"])
	tmpl, err := templates.Get(t.Context(), "game", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	modpack := map[string]any{"refEnv": "PRIVATE_PACK", "mode": "deps"}
	providers := []any{map[string]any{"provider": "modrinth", "modpacks": modpack}}
	_ = unstructured.SetNestedSlice(tmpl.Object, providers, "spec", "capabilities", "mods", "registry", "providers")
	_ = unstructured.SetNestedField(tmpl.Object, true, "spec", "hasGameLog")
	actions := []any{map[string]any{"id": "unapproved", "moderation": "ban"}}
	_ = unstructured.SetNestedSlice(tmpl.Object, actions, "spec", "capabilities", "actions")
	if _, err := templates.Update(t.Context(), tmpl, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	MountResources(r, rt.Registry, rt.Store)
	for _, u := range []*auth.User{reader, admin} {
		rr := doWithUser(t, r, "GET", "/servers/arena/template", nil, u)
		body := rr.Body.String()
		if rr.Code != 200 || strings.Contains(body, `"moderation":"ban"`) || !strings.Contains(body, `"mode":"env"`) ||
			strings.Contains(body, "hasGameLog") || strings.Contains(body, "PRIVATE_PACK") != (u == admin) {
			t.Fatalf("user %d got %d %s", u.ID, rr.Code, body)
		}
	}
}
