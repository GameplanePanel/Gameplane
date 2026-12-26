package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestAuditDutyIsBoundToTheVerifiedNamespace(t *testing.T) {
	auditDutyCases(t, newTestStore(t))
}

func auditDutyCases(t *testing.T, store *db.Store) {
	t.Helper()
	original := scope.AllowedNamespaces
	scope.AllowedNamespaces = append(append([]string{}, original...), "sibling-games")
	t.Cleanup(func() { scope.AllowedNamespaces = original })
	reg := bindingTestRegistry()
	admin, _ := bindingTestRouter(t, store, bindingTestAdmin(t, store), reg)
	ns := scope.DefaultNamespace
	commitScopeRole(t, admin, "create", "audit-reader", "?cluster=remote&namespace="+ns, map[string]any{"permissions": []string{"audit:scope:read"}})
	id := seedUser(t, store, "scoped-auditor", assignedServersOnly, "")
	pgBind(t, store, id, assignedServersOnly)
	grant := remoteBindingRequest(t, admin, http.MethodPost, "/users/"+strconv.FormatInt(id, 10)+"/bindings", addBindingReq{RoleName: "audit-reader", Cluster: "remote", Namespace: ns})
	if grant.Code != 201 {
		t.Fatalf("assign auditor: %d %s", grant.Code, grant.Body)
	}
	caller, _ := bindingTestRouter(t, store, id, reg)
	for _, tc := range []struct {
		path string
		want int
	}{
		{"/scope-audit?cluster=remote&namespace=" + ns, 200},
		{"/scope-audit?cluster=remote&namespace=*", 403},
		{"/scope-audit?cluster=remote", 403},
		{"/scope-audit?cluster=remote&namespace=sibling-games", 403},
		{"/scope-audit?cluster=local&namespace=" + ns, 403},
		{"/scope-bindings?cluster=remote&namespace=" + ns, 403},
	} {
		got := rawBindingRequest(t, caller, http.MethodGet, tc.path, nil)
		if got.Code != tc.want {
			t.Errorf("%s returned %d want %d: %s", tc.path, got.Code, tc.want, got.Body)
		}
	}

	t.Run("redacted cursor pages", func(t *testing.T) {
		read := func(cursor int64) (int, []scopedAuditEvent) {
			t.Helper()
			path := "/scope-audit?cluster=remote&namespace=" + ns + "&limit=1&before=" + strconv.FormatInt(cursor, 10)
			res := rawBindingRequest(t, caller, http.MethodGet, path, nil)
			var page struct {
				Total int
				Items []scopedAuditEvent
			}
			dec := json.NewDecoder(res.Body)
			dec.DisallowUnknownFields() // actor, IP, raw path and global details must stay out
			if err := dec.Decode(&page); err != nil || res.Code != http.StatusOK {
				t.Fatalf("redacted audit page returned %d: %v", res.Code, err)
			}
			return page.Total, page.Items
		}
		initial, _ := read(0)
		write := func(namespace, subject string) {
			t.Helper()
			target, err := reg.ResolveWorkloadScope(t.Context(), "remote", namespace)
			if err != nil {
				t.Fatal(err)
			}
			h := audit.Middleware(audit.New(store))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				audit.Attribute(r.Context(), target, "power.restart", subject)
				w.WriteHeader(http.StatusAccepted)
			}))
			h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/private/path", nil))
		}
		write(ns, "first")
		write("sibling-games", "unrelated")
		write(ns, "second")
		write("sibling-games", "hidden")
		var cursor int64
		for _, subject := range []string{"second", "first"} {
			total, items := read(cursor)
			if total != initial+2 || len(items) != 1 {
				t.Fatalf("before %d, total %d, want %d with one event, got %+v", cursor, total, initial+2, items)
			}
			got := items[0]
			if got.Subject != subject || got.Operation != "power.restart" || got.TS == "" ||
				got.ID <= 0 || (cursor > 0 && got.ID >= cursor) || got.Status != http.StatusAccepted || got.Method != http.MethodPost {
				t.Fatalf("want only %s before %d, got %+v", subject, cursor, got)
			}
			cursor = got.ID
		}
	})
}

func TestAuditReadRechecksCallerAndNamespaceGeneration(t *testing.T) {
	store, reg := newTestStore(t), bindingTestRegistry()
	admin, sessions := bindingTestRouter(t, store, bindingTestAdmin(t, store), reg)
	ns := scope.DefaultNamespace
	query := "?cluster=remote&namespace=" + ns
	commitScopeRole(t, admin, "create", "auditor", query, map[string]any{"permissions": []string{"audit:scope:read", "bindings:read"}})
	account := seedUser(t, store, "auditor", assignedServersOnly, "")
	path := "/users/" + strconv.FormatInt(account, 10) + "/bindings"
	if w := remoteBindingRequest(t, admin, "POST", path, addBindingReq{Cluster: "remote", Namespace: ns, RoleName: "auditor"}); w.Code != 201 {
		t.Fatal(w.Code, w.Body)
	}
	// Freeze the principal as loaded by authentication and change live state
	// before the actual read, as can happen across API replicas.
	principal := loadedBindingUser(t, sessions, account)
	router := chi.NewRouter()
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), principal)))
		})
	})
	router.Use(rbac.Middleware(reg))
	MountUsers(router, store, sessions, reg)
	check := func(want int) {
		t.Helper()
		for _, route := range []string{"/scope-audit", "/scope-bindings", path} {
			if w := rawBindingRequest(t, router, http.MethodGet, route+query, nil); w.Code != want {
				t.Fatalf("%s got %d %s want %d", route, w.Code, w.Body, want)
			}
		}
	}
	check(http.StatusOK)
	if _, err := store.DB.ExecContext(t.Context(), "UPDATE users SET suspended=1 WHERE id=?", account); err != nil {
		t.Fatal(err)
	}
	check(http.StatusForbidden)
	if _, err := store.DB.ExecContext(t.Context(), "UPDATE users SET suspended=0 WHERE id=?", account); err != nil {
		t.Fatal(err)
	}
	id, err := reg.ResolveWorkloadScope(t.Context(), "remote", ns)
	if err != nil {
		t.Fatal(err)
	}
	client, _ := reg.Get("remote")
	names := client.Typed.CoreV1().Namespaces()
	if err := names.Delete(t.Context(), ns, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := names.Create(t.Context(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns, UID: "replaced"}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	check(http.StatusForbidden)
	// A grant checked against one generation cannot cover a different
	// generation even when both discovery calls succeed.
	tx, err := store.BeginUserManagement(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	actor, err := currentScopeActor(auth.WithUser(t.Context(), &auth.User{ID: account}), tx, account, map[scope.WorkloadIdentity]bool{id: true})
	if err != nil || !actor.can(id, "audit:scope:read") {
		t.Fatal("verified assignment not usable", err)
	}
	for _, other := range []scope.WorkloadIdentity{
		{Cluster: id.Cluster, Namespace: ns, RegistrationUID: id.RegistrationUID, NamespaceUID: "replaced"},
		{Cluster: id.Cluster, Namespace: ns, RegistrationUID: "replaced", NamespaceUID: id.NamespaceUID},
	} {
		if actor.can(other, "audit:scope:read") {
			t.Fatal("authorization followed same-name replacement", other)
		}
	}
}

type mismatchedScopeResolver struct{ scope.WorkloadIdentity }

func (r mismatchedScopeResolver) ResolveWorkloadScope(context.Context, string, string) (scope.WorkloadIdentity, error) {
	return r.WorkloadIdentity, nil
}

func TestScopeResolutionRequiresCompleteRequestedTarget(t *testing.T) {
	valid := scope.WorkloadIdentity{Cluster: "remote", Namespace: "games", RegistrationUID: "reg", NamespaceUID: "ns"}
	for _, update := range []func(*scope.WorkloadIdentity){
		func(id *scope.WorkloadIdentity) { id.RegistrationUID = "" },
		func(id *scope.WorkloadIdentity) { id.NamespaceUID = "" },
		func(id *scope.WorkloadIdentity) { id.Cluster = "local" },
		func(id *scope.WorkloadIdentity) { id.Namespace = "sibling" },
		func(id *scope.WorkloadIdentity) { id.Namespace = "*"; id.NamespaceUID = "" },
	} {
		wrong := valid
		update(&wrong)
		if id, err := resolveReviewedScope(t.Context(), mismatchedScopeResolver{wrong}, valid.Cluster, valid.Namespace); !errors.Is(err, errScopeChanged) || id.Verified() {
			t.Fatalf("accepted %+v instead of %+v", wrong, valid)
		}
	}
}
