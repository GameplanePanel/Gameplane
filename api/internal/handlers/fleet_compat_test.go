package handlers

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"testing"

	"github.com/go-chi/chi/v5"
	kubefake "k8s.io/client-go/kubernetes/fake"

	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func compatPrincipal(namespace string, keys ...string) *auth.User {
	grants := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		grants[key] = struct{}{}
	}
	return &auth.User{ID: 81, Username: "staff", Role: "custom",
		Perms: map[string]map[string]map[string]struct{}{scope.DefaultCluster: {namespace: grants}},
	}
}

func TestFleetCompatibilityPersonalShares(t *testing.T) {
	game := newShareTestServer("survival", 21)
	rt := fleetTestRuntime(t, clusterTestRegistry(shareTestClient(game)))
	owner := &auth.User{ID: 21}
	manager := compatPrincipal(scope.DefaultNamespace, "servers:read", "servers:write", "captures:manage")
	admin := testAdminUser()
	hidden := &auth.User{ID: 22}
	for _, actor := range []*auth.User{owner, manager, admin, hidden} {
		seedFleetActor(t, rt, actor)
	}
	r := mountSharesRouter(rt.Registry, rt.Store)
	for _, tc := range []struct {
		name  string
		actor *auth.User
		want  int
	}{
		{"owner lists personal shares", owner, http.StatusOK},
		{"fleet operator cannot inspect personal shares", manager, http.StatusForbidden},
		{"admin cannot inspect another owner's personal shares", admin, http.StatusForbidden},
		{"invisible server stays hidden", hidden, http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rr := doWithUser(t, r, http.MethodGet, "/servers/survival:shares", nil, tc.actor)
			if rr.Code != tc.want {
				t.Errorf("HTTP %d, want %d: %s", rr.Code, tc.want, rr.Body)
			}
		})
	}
}

func TestFleetCompatibilityProtectedTargets(t *testing.T) {
	store := newTestStore(t)
	game := newShareTestServer("survival", 21)
	game.SetUID("survival-uid")
	game.SetResourceVersion("42")
	reg := kube.NewRegistry(scope.DefaultCluster)
	reg.Set(scope.DefaultCluster, fakeCaptureClient(game))
	owner := &auth.User{ID: 21}
	manager := compatPrincipal(scope.DefaultNamespace, "servers:read", "servers:write", "captures:manage")
	auditor := audit.New(store)
	r := captureTestRouter(t, reg, auditor, owner, manager, testAdminUser())
	MountCapture(r, reg, auditor, CaptureConfig{FeatureEnabled: true}, "", "", "")
	for _, tc := range []struct {
		name, method, path string
		actor              *auth.User
		want               int
	}{
		{"capture manager lists captures", "GET", "/servers/survival:captures", manager, http.StatusOK},
		{"owner alone cannot inspect captures", "GET", "/servers/survival:captures", owner, http.StatusForbidden},
		{"capture manager cannot authorize node diagnostics", "POST", "/servers/survival:capture-node-enable", manager, http.StatusForbidden},
		{"admin authorizes node diagnostics", "POST", "/servers/survival:capture-node-enable", testAdminUser(), http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rr := doWithUser(t, r, tc.method, tc.path, nil, tc.actor)
			if rr.Code != tc.want {
				t.Errorf("HTTP %d, want %d: %s", rr.Code, tc.want, rr.Body)
			}
		})
	}
}

func checkCompatFields(t *testing.T, row map[string]json.RawMessage, want ...string) {
	t.Helper()
	got := slices.Sorted(maps.Keys(row))
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("projected fields = %v, want %v", got, want)
	}
}

// Verify actual response contents, since dispatch permission alone cannot
// establish what a preserved broad read discloses.
func TestFleetCompatibilityAccountAndDestinationViews(t *testing.T) {
	secret := newDestSecret(scope.DefaultNamespace, "weekly")
	secret.StringData = map[string]string{
		"repo": "rest:https://operator:pw@repo.test/weekly", "password": "restic-secret", "extra": "private",
	}
	k := &kube.Client{Typed: kubefake.NewClientset(secret), Dynamic: fakeKubeClient().Dynamic}
	rt := fleetTestRuntime(t, clusterTestRegistry(k))
	seedUser(t, rt.Store, "operator-one", "operator", "credential")
	seedRole(t, rt.Store, "accounts-reader", "users:read")
	accounts := workloadTestActor(t, rt.Store, "accounts-reader", "accounts-reader")
	dests := compatPrincipal(scope.DefaultNamespace, "destinations:read")
	seedFleetActor(t, rt, dests)
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	MountUsers(r, rt.Store, auth.NewSessionStore(rt.Store), rt.Registry)
	MountDestinations(r, rt.Registry)
	rr := doWithUser(t, r, http.MethodGet, "/users", nil, accounts)
	if rr.Code != http.StatusOK {
		t.Fatalf("account directory HTTP %d: %s", rr.Code, rr.Body)
	}
	var users []map[string]json.RawMessage
	if err := json.Unmarshal(rr.Body.Bytes(), &users); err != nil || len(users) != 3 {
		t.Fatalf("account directory: rows=%d err=%v", len(users), err)
	}
	checkCompatFields(t, users[0], "id", "username", "displayName", "email", "role", "provider", "roleSource", "createdAt")
	if string(users[1]["username"]) != `"accounts-reader"` || string(users[1]["displayName"]) != `""` ||
		string(users[1]["email"]) != `""` || string(users[1]["provider"]) != `"pending"` {
		t.Fatalf("incomplete profile in directory: %s", rr.Body)
	}
	if rr = doWithUser(t, r, http.MethodGet, "/users", nil, dests); rr.Code != http.StatusForbidden {
		t.Errorf("destination reader saw account directory: HTTP %d", rr.Code)
	}
	for _, path := range []string{"/backup-destinations", "/backup-destinations/weekly"} {
		rr = doWithUser(t, r, http.MethodGet, path, nil, accounts)
		if rr.Code != http.StatusForbidden {
			t.Errorf("account reader saw destinations: HTTP %d", rr.Code)
		}
		rr = doWithUser(t, r, http.MethodGet, path, nil, dests)
		if rr.Code != http.StatusOK {
			t.Fatalf("destination projection %s: HTTP %d %s", path, rr.Code, rr.Body)
		}
		var row map[string]json.RawMessage
		if path == "/backup-destinations" {
			var out struct{ Items []map[string]json.RawMessage }
			if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil || len(out.Items) != 1 {
				t.Fatalf("destination list: items=%d err=%v", len(out.Items), err)
			}
			row = out.Items[0]
		} else if err := json.Unmarshal(rr.Body.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		checkCompatFields(t, row, "name", "uid", "version", "url", "hasPassword", "hasSSHKey", "hasCredentials", "createdAt")
		if string(row["url"]) != `"rest:https://operator:***@repo.test/weekly"` || string(row["hasPassword"]) != "true" {
			t.Error("destination did not return the redacted repository URL and credential presence")
		}
		if string(row["hasSSHKey"]) != "false" || string(row["hasCredentials"]) != "false" {
			t.Error("destination reported connection credentials absent from the Secret")
		}
	}
}

// servers:security is the 25th legacy key. It has no route of its own: the
// handler must find it on the exact destination in addition to route access.
func TestFleetCompatibilitySecuritySelector(t *testing.T) {
	allowTeamA(t)
	fields := map[string]any{
		"runAsUser":            map[string]any{"value": float64(1001)},
		"runAsGroup":           map[string]any{"value": float64(1002)},
		"fsGroup":              map[string]any{"value": float64(1003)},
		"volumeOwnershipCheck": "OnlyWhenWrong",
	}
	for _, tc := range []struct {
		name, cluster, namespace string
		user                     *auth.User
		allowed                  bool
	}{
		{"matching", scope.DefaultCluster, scope.DefaultNamespace, compatPrincipal(scope.DefaultNamespace, "servers:read", "servers:write", "servers:security"), true},
		{"other namespace", scope.DefaultCluster, "team-a", compatPrincipal(scope.DefaultNamespace, "servers:read", "servers:write", "servers:security"), false},
		{"other cluster", "remote", scope.DefaultNamespace, compatPrincipal(scope.DefaultNamespace, "servers:read", "servers:write", "servers:security"), false},
		{"ordinary writer", scope.DefaultCluster, scope.DefaultNamespace, compatPrincipal(scope.DefaultNamespace, "servers:read", "servers:write"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := secOverrideCtx(t, tc.user)
			for field, value := range fields {
				desired := secOverrideObj(map[string]any{field: value})
				desired.SetNamespace(tc.namespace)
				err := validateSecurityOverride(ctx, tc.cluster, tc.namespace, desired, nil)
				if (err == nil) != tc.allowed {
					t.Errorf("%s: allowed=%t, err=%v", field, err == nil, err)
				}
			}
		})
	}
}

// A broad restorer and a read-only backup operator can issue the same request.
// Only the former gets past authorization, and stale generation is still
// refused by the real handler before it changes the Restore.
func TestFleetCompatibilityArchiveConfirmation(t *testing.T) {
	store := newTestStore(t)
	k := newConfirmFixtureClient("AwaitingConfirmation", 3)
	h := newUploadTestHandler(t, store, k)
	r := rbac.Middleware(h.reg)(newUploadTestRouter(h))
	seedRole(t, store, "archive-reader", "servers:read", "backups:read")
	seedRole(t, store, "archive-restorer", "servers:read", "backups:read", "backups:restore")
	reader := workloadTestActor(t, store, "reader", "archive-reader")
	restorer := workloadTestActor(t, store, "restorer", "archive-restorer")
	for _, tc := range []struct {
		user             *auth.User
		generation, want int
	}{
		{reader, 3, http.StatusForbidden},
		{restorer, 2, http.StatusConflict},
		{restorer, 3, http.StatusAccepted},
	} {
		rr := doWithUser(t, r, http.MethodPost, "/restores/alpha-restore-1:confirm", map[string]any{"uid": testRestoreUID, "generation": tc.generation}, tc.user)
		if rr.Code != tc.want {
			t.Errorf("generation %d: HTTP %d, want %d: %s", tc.generation, rr.Code, tc.want, rr.Body)
		}
	}
}
