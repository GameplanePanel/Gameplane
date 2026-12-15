package handlers

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestStampOwner(t *testing.T) {
	obj := newServerObj("gameplane-games", "alpha")
	req := httptest.NewRequestWithContext(t.Context(), "POST", "/servers", nil)
	req = req.WithContext(auth.WithUser(req.Context(), &auth.User{ID: 7, Username: "alice"}))
	stampOwner(obj, req)
	ann := obj.GetAnnotations()
	if ann[ownerAnnotation] != "alice" || ann[ownerIDAnnotation] != "7" {
		t.Fatalf("owner annotations = %v", ann)
	}
}

func TestOwnership_Transfer(t *testing.T) {
	store := newTestStore(t)
	uid := seedUser(t, store, "bob", "viewer", "recipient-password")
	k := fakeKubeClient(newServerObj("gameplane-games", "alpha"))
	reg := kube.NewRegistry(scope.DefaultCluster)
	reg.Set(scope.DefaultCluster, k)
	r := chi.NewRouter()
	MountOwnership(r, reg, store)

	t.Run("rejects an unknown user", func(t *testing.T) {
		rr := doWithUser(t, r, "POST", "/servers/alpha:transfer", map[string]any{"userId": 999999}, testAdminUser())
		if rr.Code != 404 {
			t.Fatalf("got %d %s", rr.Code, rr.Body)
		}
	})

	t.Run("rejects suspended and pending recipients", func(t *testing.T) {
		pending := seedUser(t, store, "pending-owner", assignedServersOnly, "")
		suspended := seedUser(t, store, "suspended-owner", "viewer", "owner-password")
		if _, err := store.DB.ExecContext(t.Context(), "UPDATE users SET suspended=1 WHERE id=?", suspended); err != nil {
			t.Fatal(err)
		}
		for _, id := range []int64{pending, suspended} {
			rr := doWithUser(t, r, "POST", "/servers/alpha:transfer", map[string]any{"userId": id}, testAdminUser())
			if rr.Code != http.StatusNotFound || serverAnnotations(t, k, "alpha")[ownerIDAnnotation] != "" {
				t.Fatalf("transfer to ineligible account %d: %d %s", id, rr.Code, rr.Body)
			}
		}
	})

	t.Run("requires a userId", func(t *testing.T) {
		rr := doWithUser(t, r, "POST", "/servers/alpha:transfer", map[string]any{}, testAdminUser())
		if rr.Code != 400 {
			t.Fatalf("got %d", rr.Code)
		}
	})

	t.Run("transfers to a valid user", func(t *testing.T) {
		rr := doWithUser(t, r, "POST", "/servers/alpha:transfer", map[string]any{"userId": uid}, testAdminUser())
		if rr.Code != 204 {
			t.Fatalf("got %d %s", rr.Code, rr.Body)
		}
		obj, err := k.Dynamic.Resource(kube.GVRs["servers"]).
			Namespace("gameplane-games").Get(t.Context(), "alpha", metav1.GetOptions{})
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		ann := obj.GetAnnotations()
		if ann[ownerAnnotation] != "bob" {
			t.Errorf("owner = %q, want bob", ann[ownerAnnotation])
		}
	})
}

func TestOwnership_RetiredCollaborators(t *testing.T) {
	store := newTestStore(t)
	obj := newServerObj("gameplane-games", "alpha")
	obj.SetAnnotations(map[string]string{collaboratorsAnnotation: "9", collaboratorNamesAnnotation: "legacy"})
	k := fakeKubeClient(obj)
	reg := kube.NewRegistry(scope.DefaultCluster)
	reg.Set(scope.DefaultCluster, k)
	reg.Set("west", k)
	admin := testAdminUser()
	admin.Perms["west"] = admin.Perms[scope.DefaultCluster]
	r := chi.NewRouter()
	MountOwnership(r, reg, store)
	for _, body := range []any{map[string]any{"userIds": []int64{9}}, map[string]any{"usernames": []string{"replacement"}}, map[string]any{"userIds": []int64{}}} {
		response := doWithUser(t, r, "PUT", "/servers/alpha:collaborators?cluster=west&namespace=gameplane-games", body, admin)
		const want = `</servers/alpha/access/members?cluster=west&namespace=gameplane-games>; rel="successor-version"`
		if response.Code != http.StatusGone || response.Header().Get("Link") != want {
			t.Fatalf("retired route: %d %s %s", response.Code, response.Header().Get("Link"), response.Body)
		}
		if got := serverAnnotations(t, k, "alpha")[collaboratorsAnnotation]; got != "9" {
			t.Fatal("retired route changed workload evidence", got)
		}
	}
}

func TestStampOwner_StripsCollaborators(t *testing.T) {
	obj := newServerObj("gameplane-games", "alpha")
	// Try to spoof collaborators in the request.
	ann := obj.GetAnnotations()
	if ann == nil {
		ann = map[string]string{}
	}
	ann[collaboratorsAnnotation] = "999,888"
	ann[collaboratorNamesAnnotation] = "evil,hacker"
	obj.SetAnnotations(ann)

	req := httptest.NewRequestWithContext(t.Context(), "POST", "/servers", nil)
	req = req.WithContext(auth.WithUser(req.Context(), &auth.User{ID: 7, Username: "alice"}))
	stampOwner(obj, req)

	stamped := obj.GetAnnotations()
	if stamped[collaboratorsAnnotation] != "" {
		t.Errorf("collaborators should be stripped, got %q", stamped[collaboratorsAnnotation])
	}
	if stamped[collaboratorNamesAnnotation] != "" {
		t.Errorf("collaborator-names should be stripped, got %q", stamped[collaboratorNamesAnnotation])
	}
	if stamped[ownerIDAnnotation] != "7" {
		t.Errorf("owner-id should be set to 7, got %q", stamped[ownerIDAnnotation])
	}
}

func TestOwnership_GetOwnedServers(t *testing.T) {
	store := newTestStore(t)
	alice := seedUser(t, store, "alice", "viewer", "")
	bob := seedUser(t, store, "bob", "viewer", "")
	charlie := seedUser(t, store, "charlie", "viewer", "")

	// Create servers with different ownership
	ownedByAlice := newServerObj("gameplane-games", "owned-by-alice")
	ownedByAlice.SetAnnotations(map[string]string{
		ownerIDAnnotation: strconv.FormatInt(alice, 10),
	})

	collaboratorOfBob := newServerObj("gameplane-games", "collab-of-bob")
	collaboratorOfBob.SetAnnotations(map[string]string{
		ownerIDAnnotation:       strconv.FormatInt(bob, 10),
		collaboratorsAnnotation: strconv.FormatInt(alice, 10),
	})

	notOwned := newServerObj("gameplane-games", "not-owned")
	notOwned.SetAnnotations(map[string]string{
		ownerIDAnnotation: strconv.FormatInt(charlie, 10),
	})

	k := fakeKubeClient(ownedByAlice, collaboratorOfBob, notOwned)
	reg := kube.NewRegistry(scope.DefaultCluster)
	reg.Set(scope.DefaultCluster, k)
	r := chi.NewRouter()
	MountOwnership(r, reg, store)

	t.Run("returns owned servers", func(t *testing.T) {
		rr := doAs(t, r, alice, "GET", "/users/me/servers", nil)
		if rr.Code != 200 {
			t.Fatalf("want 200 got %d: %s", rr.Code, rr.Body)
		}

		var list map[string]interface{}
		if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}

		items, ok := list["items"].([]interface{})
		if !ok {
			t.Fatalf("items not a list")
		}

		// The annotation on the second server is inert.
		if len(items) != 1 {
			t.Errorf("want 1 owned server, got %d", len(items))
		}
	})

	t.Run("filters unrelated servers", func(t *testing.T) {
		rr := doAs(t, r, charlie, "GET", "/users/me/servers", nil)
		if rr.Code != 200 {
			t.Fatalf("want 200 got %d: %s", rr.Code, rr.Body)
		}

		var list map[string]interface{}
		if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}

		items, ok := list["items"].([]interface{})
		if !ok {
			t.Fatalf("items not a list")
		}

		// Charlie should only see the server they own (not-owned)
		if len(items) != 1 {
			t.Errorf("want 1 item, got %d", len(items))
		}
	})
}

// doAs is like do but with a specific user context
func doAs(t *testing.T, r http.Handler, userID int64, method, path string, body interface{}) *httptest.ResponseRecorder {
	var rb io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		rb = bytes.NewReader(data)
	}
	rr := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), method, path, rb)
	req = req.WithContext(auth.WithUser(req.Context(), &auth.User{ID: userID}))
	r.ServeHTTP(rr, req)
	return rr
}
