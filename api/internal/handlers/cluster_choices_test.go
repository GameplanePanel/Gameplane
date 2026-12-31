package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// choiceRouter mounts the lists behind the middleware the API uses.
func choiceRouter(rt *access.Runtime, actor *auth.User) http.Handler {
	r := chi.NewRouter()
	r.Use(testRuntimeSession(rt, actor), rbac.MiddlewareWithServerAccess(rt, nil))
	MountAddressPools(r, rt.Registry)
	MountServerSecrets(r, rt.Registry)
	MountManagedNamespaces(r)
	return r
}

func getChoices(t *testing.T, h http.Handler, path string, want int) (addressPoolChoices, string) {
	t.Helper()
	rr := rawBindingRequest(t, h, http.MethodGet, path, nil)
	if rr.Code != want {
		t.Fatalf("GET %s = %d %s, want %d", path, rr.Code, rr.Body, want)
	}
	var out addressPoolChoices
	if want == http.StatusOK {
		if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
	}
	return out, rr.Body.String()
}

func choiceNames(c clusterChoices) []string {
	names := []string{}
	for _, item := range c.Items {
		names = append(names, item.Name)
	}
	return names
}

// choiceMember makes u a member of the arena server with these grants only.
func choiceMember(t *testing.T, rt *access.Runtime, name string, grants ...sa.Grant) *auth.User {
	t.Helper()
	const ns = scope.DefaultNamespace
	u := &auth.User{ID: seedUser(t, rt.Store, name, assignedServersOnly, ""), Username: name}
	raw, err := json.Marshal(append([]sa.Grant{{Action: "server.view"}}, grants...))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Store.DB.ExecContext(t.Context(), `INSERT INTO server_access_memberships(user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants) VALUES(?,'local',?,'arena','local-generation',?,'server-uid',?)`, u.ID, ns, "uid-"+ns, string(raw)); err != nil {
		t.Fatal(err)
	}
	return u
}

func TestListedChoicesSortMergeAndCap(t *testing.T) {
	got := listedChoices([]clusterChoice{{Name: "b", Hint: "2"}, {Name: "a"}, {Name: "b", Hint: "3"}, {Name: "a", Hint: "1"}}, false)
	if !got.Available || got.Partial || !slices.Equal(choiceNames(got), []string{"a", "b"}) || got.Items[0].Hint != "1" || got.Items[1].Hint != "2, 3" {
		t.Fatalf("merged = %+v", got)
	}
	raw, err := json.Marshal(listedChoices(nil, false))
	if err != nil || string(raw) != `{"available":true,"partial":false,"items":[]}` {
		t.Fatalf("empty list = %s, %v", raw, err)
	}
	many := make([]clusterChoice, clusterChoiceLimit+1)
	for i := range many {
		many[i].Name = fmt.Sprintf("n%05d", i)
	}
	if got := listedChoices(many, false); !got.Partial || len(got.Items) != clusterChoiceLimit {
		t.Fatalf("capped list: partial=%v items=%d", got.Partial, len(got.Items))
	}
	if got := listedChoices(many[1:], false); got.Partial || len(got.Items) != clusterChoiceLimit {
		t.Fatalf("full list: partial=%v items=%d", got.Partial, len(got.Items))
	}
}

// Another cluster's names must not reach a read token or an SFTP session.
func TestClusterChoicesServeOnlyThePanel(t *testing.T) {
	rt, _, _, _ := inlineTestPlacement(t, "servers:read")
	admin := workloadTestActor(t, rt.Store, "choice-admin", "admin")
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			ctx := auth.WithUser(access.WithRuntime(req.Context(), rt), admin)
			next.ServeHTTP(w, req.WithContext(auth.WithMCPToken(ctx, 7)))
		})
	})
	MountAddressPools(r, rt.Registry)
	MountManagedNamespaces(r)
	for _, path := range []string{"/address-pools", "/admin/config/general/namespaces"} {
		rr := httptest.NewRecorder()
		r.ServeHTTP(rr, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
		if rr.Code != http.StatusForbidden {
			t.Errorf("token GET %s = %d %s", path, rr.Code, rr.Body)
		}
	}
}

func TestManagedNamespacesListEveryManagedName(t *testing.T) {
	withAllowedNamespaces(t, []string{"team-b", scope.DefaultNamespace, "team-a"})
	rt, reader, _, _ := inlineTestPlacement(t, "servers:read", "servers:write")
	admin := workloadTestActor(t, rt.Store, "choice-admin", "admin")
	const path = "/admin/config/general/namespaces"
	getChoices(t, choiceRouter(rt, reader), path, http.StatusForbidden)
	got, _ := getChoices(t, choiceRouter(rt, admin), path, http.StatusOK)
	if want := []string{scope.DefaultNamespace, "team-a", "team-b"}; !got.Available || !slices.Equal(choiceNames(got.clusterChoices), want) {
		t.Fatalf("namespaces = %+v, want %v", got, want)
	}
}
