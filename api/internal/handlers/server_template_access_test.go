package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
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
	router := mountResourcesRouter(k)
	get := func(u *auth.User) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(auth.WithUser(t.Context(), u), http.MethodGet, "/servers/alpha/template", nil)
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)
		return rr
	}

	t.Run("retired collaborator", func(t *testing.T) {
		if rr := get(&auth.User{ID: 42}); rr.Code != http.StatusForbidden {
			t.Fatalf("former collaborator template read: %d", rr.Code)
		}
	})
	t.Run("owner", func(t *testing.T) {
		rr := get(&auth.User{ID: 7})
		var got map[string]any
		if rr.Code != http.StatusOK || json.Unmarshal(rr.Body.Bytes(), &got) != nil {
			t.Fatalf("unexpected answer: %d %s", rr.Code, rr.Body)
		}
		md, _ := got["metadata"].(map[string]any)
		if md["name"] != catalogWithoutPasswords().GetName() {
			t.Fatalf("unexpected template: %v", got["metadata"])
		}
	})

	t.Run("server reader without a server grant", func(t *testing.T) {
		u := inventoryUser("local", "*", "servers:read")
		u.ID = 100
		if rr := get(u); rr.Code != http.StatusForbidden {
			t.Fatalf("template read without templates:read or a server grant: %d %s", rr.Code, rr.Body)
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
