package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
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
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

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
	call := func(id int64, status int) {
		t.Helper()
		w := rawBindingRequest(t, r, "POST", path+"?cluster=remote&namespace="+ns, transferReq{UserID: id})
		if w.Code != status {
			t.Fatalf("transfer %d: %s", w.Code, w.Body)
		}
	}
	call(next, 204)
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
	if _, err := store.DB.ExecContext(t.Context(), `CREATE TRIGGER reject_transfer BEFORE INSERT ON audit_events WHEN NEW.path='/servers/arena:transfer' AND NEW.status=204 BEGIN SELECT RAISE(ABORT,'audit unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	call(old, 500)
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
	if _, err := store.DB.ExecContext(t.Context(), "DROP TRIGGER reject_transfer"); err != nil {
		t.Fatal(err)
	}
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
	if err := store.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM audit_events WHERE path=? AND status=204", path).Scan(&n); err != nil || n != 2 {
		t.Fatal("repair produced duplicate or missing success events", n, err)
	}
	if err := store.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM access_owner_transfer_journal").Scan(&n); err != nil || n != 0 {
		t.Fatal("ownership transfer journal was not consumed", n, err)
	}
}
