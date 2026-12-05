package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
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
