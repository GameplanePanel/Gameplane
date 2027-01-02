package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5/middleware"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

type ownershipTransfer struct {
	handler                        *ownershipHandler
	recipient                      int64
	username, operationID, receipt string
	scope                          scope.WorkloadIdentity
	revision                       int64
}

func (t *ownershipTransfer) prepare(r *http.Request, obj *unstructured.Unstructured) (map[string]any, error) {
	var err error
	t.receipt, t.scope, err = t.reviewTransfer(r, obj)
	if err != nil || t.receipt == "" {
		return nil, err
	}
	annotations := map[string]any{
		ownerIDAnnotation: strconv.FormatInt(t.recipient, 10), ownerAnnotation: t.username,
		transferReceiptAnnotation: t.receipt,
	}
	return map[string]any{"metadata": map[string]any{"annotations": annotations}}, nil
}

// The receipt must have survived the gap between writing the journal and
// acquiring the final lock. Reject a stale policy review or changed recipient.
func (t *ownershipTransfer) current(ctx context.Context, tx *sql.Tx) bool {
	var revision int64
	if err := tx.QueryRowContext(ctx, `SELECT revision FROM access_reset_state WHERE id=1 AND EXISTS
		(SELECT 1 FROM access_owner_transfer_journal WHERE operation_id=? AND receipt=?)`, t.operationID, t.receipt).Scan(&revision); err != nil || revision != t.revision {
		return false
	}
	username, err := activeGrantRecipient(ctx, t.handler.db, tx, t.recipient)
	return err == nil && username == t.username
}

func (t *ownershipTransfer) discard(ctx context.Context) {
	if _, err := t.handler.db.DB.ExecContext(ctx, "DELETE FROM access_owner_transfer_journal WHERE operation_id=? AND receipt=?", t.operationID, t.receipt); err != nil {
		slog.Warn("retain uncommitted ownership review", "operation", t.operationID, "err", err)
	}
}

// reviewTransfer binds the audit to the precise owner and UID used by the
// Kubernetes compare-and-swap. A retry reviews its fresh object and owner.
func (t *ownershipTransfer) reviewTransfer(r *http.Request, obj *unstructured.Unstructured) (string, scope.WorkloadIdentity, error) {
	h, next, operationID := t.handler, t.recipient, t.operationID
	ctx := r.Context()
	var id scope.WorkloadIdentity
	rt := access.RuntimeFrom(ctx)
	actor := auth.UserFromContext(ctx)
	b, bound := access.ServerFrom(ctx)
	if rt == nil || actor == nil || !bound {
		return "", id, db.ErrAccessConflict
	}
	server, err := rt.CurrentInventory(ctx, scope.RequestedCluster(r), obj.GetNamespace(), obj)
	if err != nil {
		return "", id, err
	}
	prior, _ := strconv.ParseInt(obj.GetAnnotations()[ownerIDAnnotation], 10, 64)
	id = targetScope(server.Target)
	hidden := apierrors.NewNotFound(kube.GVRs["servers"].GroupResource(), obj.GetName())
	if id != targetScope(b.Server.Target) || server.Target.UID != b.Server.Target.UID || server.Target.Name != b.Server.Target.Name {
		return "", id, hidden
	}
	if raw := server.Object.GetAnnotations()[transferReceiptAnnotation]; raw != "" {
		// Only a journal row still pending for this operation has anything to finish.
		// A consumed receipt can outlive its server UID or cluster registration.
		var stamp transferStamp
		var pending bool
		if json.Unmarshal([]byte(raw), &stamp) == nil && stamp.OperationID != "" {
			if err := h.db.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM access_owner_transfer_journal WHERE operation_id=?)", stamp.OperationID).Scan(&pending); err != nil {
				return "", id, fmt.Errorf("read ownership transfer journal: %w", err)
			}
		}
		if pending {
			if err := h.finishTransfer(ctx, server.Object, id, ""); err != nil {
				return "", id, err
			}
		}
		// Retrying a committed transfer after a lost response also repairs its
		// audit event. Do not create a second operation for the same owner.
		if server.Target.OwnerID == next && prior == next {
			return "", id, nil
		}
	}
	receipt := map[string]any{"operation": "ownership.transfer", "operationId": operationID, "actorId": actor.ID, "subjectId": next,
		"scope": id, "serverUid": server.Target.UID, "beforeOwnerId": prior, "afterOwnerId": next}
	stamp, err := json.Marshal(receipt)
	if err != nil {
		return "", id, err
	}
	// The compact stamp is persisted with the ownership patch. Effective
	// action details go only to the protected audit stream.
	tx, err := h.db.BeginUserManagement(ctx)
	if err != nil {
		return "", id, fmt.Errorf("begin ownership review: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := auth.WorkloadCredentialRole(ctx, tx); err != nil {
		if errors.Is(err, auth.ErrCredentialSessionChanged) {
			return "", id, hidden
		}
		return "", id, fmt.Errorf("verify owner session: %w", err)
	}
	authority, err := access.LoadIn(ctx, tx, actor.ID, server.Target)
	if err != nil {
		return "", id, fmt.Errorf("read transfer authority: %w", err)
	}
	if !authority.OwnerAuthority(server.Gates(ctx)) {
		return "", id, hidden
	}
	if _, err := activeGrantRecipient(ctx, h.db, tx, next); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", id, hidden
		}
		return "", id, fmt.Errorf("verify ownership recipient: %w", err)
	}
	// Invalidate any account ceiling review that started before this transfer.
	// Later reviews also protect both owners while its receipt is pending.
	if err := tx.QueryRowContext(ctx, "UPDATE access_reset_state SET revision=revision+1 WHERE id=1 RETURNING revision").Scan(&t.revision); err != nil {
		return "", id, fmt.Errorf("advance ownership review revision: %w", err)
	}
	targets := []policyTarget{}
	before := server.Target
	before.OwnerID = prior
	for _, user := range []int64{prior, next} {
		if user <= 0 || prior == next {
			continue
		}
		old, err := access.LoadIn(ctx, tx, user, before)
		if err != nil {
			return "", id, fmt.Errorf("read ownership policy: %w", err)
		}
		after := old
		after.Target.OwnerID = next
		targets = append(targets, policyDelta(ctx, server, user, old, after))
	}
	receipt["targets"] = targets
	details, err := json.Marshal(receipt)
	if err != nil {
		return "", id, err
	}
	event, err := json.Marshal(audit.Event{Actor: actor.Username, Method: r.Method, Path: r.URL.Path,
		IP: middleware.GetClientIP(ctx), Target: server.Target.UID, Reason: string(details), Status: http.StatusNoContent})
	if err != nil {
		return "", id, err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO access_owner_transfer_journal(operation_id,receipt,audit_event) VALUES(?,?,?)", operationID, string(stamp), string(event))
	if err != nil {
		return "", id, fmt.Errorf("write ownership transfer journal: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return "", id, fmt.Errorf("commit ownership review: %w", err)
	}
	return string(stamp), id, nil
}

type transferStamp struct {
	OperationID string `json:"operationId"`
	ServerUID   string `json:"serverUid"`
	Before      int64  `json:"beforeOwnerId"`
	After       int64  `json:"afterOwnerId"`
	Scope       scope.WorkloadIdentity
}

// finishTransfer consumes a journal row only after a fresh lookup proves
// its receipt against the exact live object and owner.
func (h *ownershipHandler) finishTransfer(ctx context.Context, obj *unstructured.Unstructured, id scope.WorkloadIdentity, expected string) error {
	raw := obj.GetAnnotations()[transferReceiptAnnotation]
	var stamp transferStamp
	if json.Unmarshal([]byte(raw), &stamp) != nil || stamp.OperationID == "" || expected != "" && expected != stamp.OperationID ||
		!id.Verified() || stamp.Scope != id || stamp.ServerUID != string(obj.GetUID()) || h.reg == nil {
		return db.ErrAccessConflict
	}
	pin := h.reg.PinWorkloadClient(id.Cluster)
	tx, err := h.db.BeginUserManagement(ctx)
	if err != nil {
		return fmt.Errorf("begin ownership receipt: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	rt := access.Runtime{Registry: h.reg, Store: h.db}
	server, err := rt.RefreshIn(ctx, tx, pin, access.Target{
		Cluster: id.Cluster, RegistrationUID: id.RegistrationUID, Namespace: id.Namespace,
		NamespaceUID: id.NamespaceUID, Name: obj.GetName(), UID: stamp.ServerUID,
	})
	live := server.Object
	if err != nil || !liveShareOwner(live, id.Namespace, obj.GetName(), stamp.After) || live.GetAnnotations()[transferReceiptAnnotation] != raw {
		return db.ErrAccessConflict
	}
	var receipt, data string
	err = tx.QueryRowContext(ctx, "SELECT receipt,audit_event FROM access_owner_transfer_journal WHERE operation_id=?", stamp.OperationID).Scan(&receipt, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read ownership transfer journal: %w", err)
	}
	if receipt != raw || strconv.FormatInt(stamp.After, 10) != obj.GetAnnotations()[ownerIDAnnotation] {
		return db.ErrAccessConflict
	}
	var event audit.Event
	if err := json.Unmarshal([]byte(data), &event); err != nil {
		return err
	}
	// A retry must finish this transfer, including revocation, before a
	// later transfer can make a former owner's tokens usable again.
	if stamp.Before != stamp.After {
		if err := h.db.RevokeTransferredServerSharesIn(ctx, tx, id.Cluster, id.Namespace, live.GetName(), stamp.ServerUID, live.GetCreationTimestamp().Time, stamp.After); err != nil {
			return fmt.Errorf("retire transferred server shares: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM access_owner_transfer_journal WHERE operation_id=?", stamp.OperationID); err != nil {
		return fmt.Errorf("consume ownership transfer receipt: %w", err)
	}
	return h.auditor.CommitReceipt(ctx, tx, event, audit.Attribution{Scope: id, Operation: "ownership.transfer", Subject: obj.GetName(), ServerUID: stamp.ServerUID})
}
