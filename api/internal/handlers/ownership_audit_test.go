package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/db/dbtest"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

type ownerRequestReader struct {
	reader *strings.Reader
	before func()
}

func (r *ownerRequestReader) Read(p []byte) (int, error) {
	if r.before != nil {
		r.before()
		r.before = nil
	}
	return r.reader.Read(p)
}

func TestOwnerPatchesRecheckBeforeDispatch(t *testing.T) {
	ctx := t.Context()
	const ns = scope.DefaultNamespace
	const cluster = scope.DefaultCluster
	store, reg := newTestStore(t), bindingTestRegistry()
	owner := seedUser(t, store, "owner", assignedServersOnly, "owner-password")
	pgBind(t, store, owner, assignedServersOnly)
	recipient := seedUser(t, store, "recipient", assignedServersOnly, "recipient-password")
	pgBind(t, store, recipient, assignedServersOnly)
	ownerID := strconv.FormatInt(owner, 10)
	recipientID := strconv.FormatInt(recipient, 10)
	k, _ := reg.Get(cluster)
	server := fleetObject("GameServer", ns, "arena", "arena-uid")
	server.SetResourceVersion("17")
	server.SetAnnotations(map[string]string{ownerIDAnnotation: ownerID})
	if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Create(ctx, server, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	sessions := auth.NewSessionStore(store)
	auditor := audit.New(store)
	r := chi.NewRouter()
	r.Use(sessions.Authenticate)
	r.Use(audit.Middleware(auditor))
	r.Use(rbac.MiddlewareWithServerAccess(&access.Runtime{Store: store, Registry: reg}, nil))
	MountOwnership(r, reg, store, auditor)
	MountLifecycle(r, reg)
	revokeActivity := false
	r.Get("/servers/{name}/activity", func(w http.ResponseWriter, r *http.Request) {
		if revokeActivity {
			if _, err := store.DB.ExecContext(r.Context(), "DELETE FROM sessions WHERE user_id=?", owner); err != nil {
				t.Fatal(err)
			}
		}
		settingsAccess{reg: reg}.serverActivity(w, r)
	})
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := store.DB.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	call := func(operation, body string, before func(), want int) {
		t.Helper()
		token, csrf, err := sessions.Create(ctx, owner)
		if err != nil {
			t.Fatal(err)
		}
		src := &ownerRequestReader{reader: strings.NewReader(body), before: before}
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/servers/arena:"+operation, src)
		req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: token})
		req.Header.Set("X-Gameplane-CSRF", csrf)
		rr := httptest.NewRecorder()
		r.ServeHTTP(rr, req)
		if rr.Code != want || src.before != nil {
			t.Fatalf("%s %s returned %d %s (wanted %d after reading the body)", operation, body, rr.Code, rr.Body, want)
		}
		current, err := k.GetServer(ctx, ns, "arena")
		if err != nil {
			t.Fatal(err)
		}
		annotations := current.GetAnnotations()
		if annotations[ownerIDAnnotation] != ownerID || annotations[transferReceiptAnnotation] != "" || annotations[wipeRequestedAnnotation] != "" {
			t.Fatal("unauthorized mutation reached Kubernetes", annotations)
		}
	}
	body := `{"userId":` + recipientID + `}`
	for _, invalid := range []string{`{"userId":` + ownerID + `,"UserId":` + recipientID + `}`, `{"role":"admin","userId":` + recipientID + `}`, body + " {}", body + strings.Repeat(" ", 1<<16)} {
		call("transfer", invalid, nil, http.StatusBadRequest)
	}
	for _, op := range []struct{ name, body string }{{"transfer", body}, {"wipe-data", `{"confirm":"arena"}`}} {
		call(op.name, op.body, func() {
			exec(`INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
				VALUES('owner-block',?,'local','local-generation',?,?,'arena','arena-uid','server.view','[]')`, owner, ns, "uid-"+ns)
		}, http.StatusNotFound)
		exec("DELETE FROM access_blocks WHERE id='owner-block'")
		call(op.name, op.body, func() { exec("DELETE FROM sessions WHERE user_id=?", owner) }, http.StatusNotFound)
		call(op.name, op.body, func() {
			replacement, _ := bindingTestRegistry().Get(cluster)
			if _, err := replacement.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Create(ctx, server.DeepCopy(), metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			reg.Set(cluster, replacement)
		}, http.StatusNotFound)
		reg.Set(cluster, k)
	}
	recheck := func(statement string) {
		t.Helper()
		restore := dbtest.AfterWrite(ctx, t, store, "INSERT", "access_owner_transfer_journal", "", statement)
		call("transfer", body, nil, http.StatusNotFound)
		restore()
	}
	recheck("DELETE FROM sessions")
	recheck("UPDATE users SET suspended=1 WHERE username='recipient'")
	exec("UPDATE users SET suspended=0 WHERE id=?", recipient)
	recheck("UPDATE access_reset_state SET revision=revision+1 WHERE id=1")
	var pending, successes int
	if err := store.DB.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM access_owner_transfer_journal),
		(SELECT COUNT(*) FROM audit_events WHERE path LIKE '/servers/arena:%' AND status BETWEEN 200 AND 299)`).Scan(&pending, &successes); err != nil || pending != 0 || successes != 0 {
		t.Fatalf("denial left %d transfer receipts and %d successes: %v", pending, successes, err)
	}
	token, _, err := sessions.Create(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	activity := func(want int) {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/servers/arena/activity", nil)
		req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: token})
		rr := httptest.NewRecorder()
		r.ServeHTTP(rr, req)
		if rr.Code != want {
			t.Fatalf("activity returned %d %s, want %d", rr.Code, rr.Body, want)
		}
	}
	activity(http.StatusForbidden) // Ownership alone does not include the activity log.
	exec(`INSERT INTO server_access_memberships(user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants)
		VALUES(?,'local',?,'arena','local-generation',?,'arena-uid','[{"action":"activity.view"}]')`, owner, ns, "uid-"+ns)
	activity(http.StatusOK)
	revokeActivity = true
	activity(http.StatusNotFound)
	var live int
	if err := store.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM sessions WHERE user_id=?", owner).Scan(&live); err != nil || live != 0 {
		t.Fatalf("activity did not reach revocation after dispatch: %d active, %v", live, err)
	}
}

func TestOwnerTransferAuditMatchesKubernetesReceipt(t *testing.T) {
	store, reg := newTestStore(t), bindingTestRegistry()
	ns := scope.DefaultNamespace
	old := seedUser(t, store, "old", assignedServersOnly, "recipient-password")
	next := seedUser(t, store, "new", assignedServersOnly, "recipient-password")
	admin := bindingTestAdmin(t, store)
	perms, err := auth.LoadPrimaryPerms(t.Context(), store.DB, admin)
	if err != nil {
		t.Fatal(err)
	}
	auditor := audit.New(store)
	rt := &access.Runtime{Store: store, Registry: reg}
	k, _ := reg.Get("remote")
	obj := fleetObject("GameServer", ns, "arena", "server-uid")
	testObjectIdentity(obj)
	obj.SetAnnotations(map[string]string{ownerIDAnnotation: strconv.FormatInt(old, 10)})
	servers := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns)
	if _, err := servers.Create(t.Context(), obj, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	r.Use(audit.Middleware(auditor))
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), &auth.User{ID: admin, Username: "workload-test-admin", Perms: perms})))
		})
	})
	r.Use(rbac.MiddlewareWithServerAccess(rt, rbac.NewFileAccess(reg, reg)))
	MountOwnership(r, reg, store, auditor)
	const path = "/servers/arena:transfer"
	mintShare := func(creator int64) string {
		t.Helper()
		token, _, err := store.CreateShareLinkForServer(t.Context(), "remote", ns, "arena", "server-uid", creator, true, nil)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	oldToken := mintShare(old)
	call := func(id int64, status int) {
		t.Helper()
		w := rawBindingRequest(t, r, "POST", path+"?cluster=remote&namespace="+ns, transferReq{UserID: id})
		if w.Code != status {
			t.Fatalf("transfer %d: %s", w.Code, w.Body)
		}
	}
	call(next, 204)
	if _, err := store.LookupShareLink(t.Context(), oldToken); !errors.Is(err, db.ErrShareLinkInvalid) {
		t.Fatal("prior owner retained link", err)
	}
	nextToken := mintShare(next)
	live, err := servers.Get(t.Context(), "arena", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	type receipt struct {
		OperationID string `json:"operationId"`
		Subject     int64  `json:"subjectId"`
		Before      int64  `json:"beforeOwnerId"`
		UID         string `json:"serverUid"`
		Scope       scope.WorkloadIdentity
		Targets     []policyTarget
	}
	var stamp, entry receipt
	if err := json.Unmarshal([]byte(live.GetAnnotations()[transferReceiptAnnotation]), &stamp); err != nil || stamp.OperationID == "" || stamp.Subject != next || stamp.Before != old || stamp.UID != "server-uid" || !stamp.Scope.Verified() || len(stamp.Targets) != 0 {
		t.Fatalf("incorrect transfer receipt %+v: %v", stamp, err)
	}
	var n int
	var raw string
	if err := store.DB.QueryRowContext(t.Context(), "SELECT COUNT(*),MIN(reason) FROM audit_events WHERE path=? AND status=204", path).Scan(&n, &raw); err != nil || n != 1 || json.Unmarshal([]byte(raw), &entry) != nil || entry.OperationID != stamp.OperationID || len(entry.Targets) != 2 {
		t.Fatalf("transfer events %d: %s (%v)", n, raw, err)
	}
	before := map[int64]bool{}
	for _, target := range entry.Targets {
		for _, d := range target.Decisions {
			if d.After.Request.Action == "server.view" {
				before[target.UserID] = d.Before.Status == access.Permitted && d.After.Status != access.Permitted || target.UserID == next && d.Before.Status != access.Permitted && d.After.Status == access.Permitted
			}
		}
	}
	if !before[old] || !before[next] {
		t.Fatal("missing effective owner view changes", before)
	}
	conflict := true
	k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("patch", "gameservers", func(_ ktesting.Action) (bool, runtime.Object, error) {
		if conflict {
			return true, nil, apierrors.NewConflict(kube.GVRs["servers"].GroupResource(), "arena", nil)
		}
		return false, nil, nil
	})
	call(old, 409)
	if _, err := store.LookupShareLink(t.Context(), nextToken); err != nil {
		t.Fatal("failed transfer revoked current link", err)
	}
	live, err = servers.Get(t.Context(), "arena", metav1.GetOptions{})
	if err != nil || live.GetAnnotations()[ownerIDAnnotation] != strconv.FormatInt(next, 10) {
		t.Fatal("failed patch altered stored ownership", err)
	}
	var unchanged receipt
	if json.Unmarshal([]byte(live.GetAnnotations()[transferReceiptAnnotation]), &unchanged) != nil || unchanged.OperationID != stamp.OperationID {
		t.Fatal("failed patch replaced the committed receipt")
	}
	if err := store.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM audit_events WHERE path=? AND status=204", path).Scan(&n); err != nil || n != 1 {
		t.Fatal("failed patch recorded a success", n, err)
	}
	conflict = false
	restoreAudit := dbtest.RejectWrites(t.Context(), t, store, "INSERT", "audit_events",
		"NEW.path='/servers/arena:transfer' AND NEW.status=204", "audit unavailable")
	call(old, 500)
	if _, err := store.LookupShareLink(t.Context(), nextToken); err != nil {
		t.Fatal("partial transfer committed revocation without the receipt", err)
	}
	// Until SQL commits, even a recipient-owned link on the right UID is unavailable publicly.
	pendingToken := mintShare(old)
	public := mountSharesRouter(reg, store)
	checkPublic := func(token string, status int) {
		t.Helper()
		if got, body := shareReq(t, public, http.MethodGet, "/shares/"+token, nil, nil, "192.0.2.202:100"); got != status {
			t.Fatalf("public status %d want %d: %s", got, status, body)
		}
	}
	checkPublic(pendingToken, 404)
	checkPublic(nextToken, 404)
	live, err = servers.Get(t.Context(), "arena", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var retained receipt
	if json.Unmarshal([]byte(live.GetAnnotations()[transferReceiptAnnotation]), &retained) != nil || retained.OperationID == stamp.OperationID || retained.Subject != old || retained.Before != next {
		t.Fatal("committed Kubernetes transfer lost its receipt after SQL failure")
	}
	var pending audit.Event
	if err := store.DB.QueryRowContext(t.Context(), "SELECT audit_event FROM access_owner_transfer_journal WHERE operation_id=?", retained.OperationID).Scan(&raw); err != nil ||
		json.Unmarshal([]byte(raw), &pending) != nil || json.Unmarshal([]byte(pending.Reason), &entry) != nil || len(entry.Targets) != 2 || entry.OperationID != retained.OperationID {
		t.Fatal("pending transfer lost its original decision evidence", err)
	}
	restoreAudit()
	handler := ownershipHandler{auditor: auditor, db: store, reg: reg}
	wrongObject := live.DeepCopy()
	wrongObject.SetUID("replacement-uid")
	wrongScope := retained.Scope
	wrongScope.RegistrationUID = "different-registration"
	if !errors.Is(handler.finishTransfer(t.Context(), wrongObject, retained.Scope, retained.OperationID), db.ErrAccessConflict) ||
		!errors.Is(handler.finishTransfer(t.Context(), live, wrongScope, retained.OperationID), db.ErrAccessConflict) ||
		!errors.Is(handler.finishTransfer(t.Context(), live, retained.Scope, "different-operation"), db.ErrAccessConflict) {
		t.Fatal("mismatched recovery consumed a transfer")
	}
	call(old, 204)
	call(old, 204)
	checkPublic(pendingToken, 200)
	checkPublic(oldToken, 404)
	checkPublic(nextToken, 404)
	if _, err := store.LookupShareLink(t.Context(), nextToken); !errors.Is(err, db.ErrShareLinkInvalid) {
		t.Fatal("retry lost revocation", err)
	}
	if err := store.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM audit_events WHERE path=? AND status=204", path).Scan(&n); err != nil || n != 2 {
		t.Fatal("repair produced duplicate or missing success events", n, err)
	}
	if err := store.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM access_owner_transfer_journal").Scan(&n); err != nil || n != 0 {
		t.Fatal("ownership transfer journal was not consumed", n, err)
	}
	call(next, 204)
	checkPublic(nextToken, 404)
}

func TestOwnerTransferIgnoresConsumedReceipt(t *testing.T) {
	store, reg := newTestStore(t), bindingTestRegistry()
	ns := scope.DefaultNamespace
	old := seedUser(t, store, "old", assignedServersOnly, "recipient-password")
	next := seedUser(t, store, "new", assignedServersOnly, "recipient-password")
	admin := bindingTestAdmin(t, store)
	perms, err := auth.LoadPrimaryPerms(t.Context(), store.DB, admin)
	if err != nil {
		t.Fatal(err)
	}
	auditor := audit.New(store)
	rt := &access.Runtime{Store: store, Registry: reg}
	k, _ := reg.Get("remote")
	obj := fleetObject("GameServer", ns, "arena", "server-uid")
	testObjectIdentity(obj)
	// A receipt from an earlier transfer whose journal row was already consumed.
	stale, err := json.Marshal(transferStamp{OperationID: "consumed", ServerUID: "previous-uid", Before: old, After: old,
		Scope: scope.WorkloadIdentity{Cluster: "remote", Namespace: ns, RegistrationUID: "previous-registration"}})
	if err != nil {
		t.Fatal(err)
	}
	obj.SetAnnotations(map[string]string{ownerIDAnnotation: strconv.FormatInt(old, 10), transferReceiptAnnotation: string(stale)})
	servers := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns)
	if _, err := servers.Create(t.Context(), obj, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	r.Use(audit.Middleware(auditor))
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), &auth.User{ID: admin, Username: "workload-test-admin", Perms: perms})))
		})
	})
	r.Use(rbac.MiddlewareWithServerAccess(rt, rbac.NewFileAccess(reg, reg)))
	MountOwnership(r, reg, store, auditor)
	w := rawBindingRequest(t, r, "POST", "/servers/arena:transfer?cluster=remote&namespace="+ns, transferReq{UserID: next})
	if w.Code != http.StatusNoContent {
		t.Fatalf("transfer after a consumed receipt returned %d: %s", w.Code, w.Body)
	}
	live, err := servers.Get(t.Context(), "arena", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var current transferStamp
	if live.GetAnnotations()[ownerIDAnnotation] != strconv.FormatInt(next, 10) || json.Unmarshal([]byte(live.GetAnnotations()[transferReceiptAnnotation]), &current) != nil ||
		current.OperationID == "" || current.OperationID == "consumed" || current.ServerUID != "server-uid" {
		t.Fatal("transfer did not replace the consumed receipt", live.GetAnnotations())
	}
}
