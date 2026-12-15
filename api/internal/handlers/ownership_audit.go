package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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

// reviewTransfer binds the audit to the precise owner and UID used by the
// Kubernetes compare-and-swap. A retry reviews its fresh object and owner.
func (h *ownershipHandler) reviewTransfer(r *http.Request, obj *unstructured.Unstructured, next int64, operationID string) (string, scope.WorkloadIdentity, error) {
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
	if server.Object.GetAnnotations()[transferReceiptAnnotation] != "" {
		if err := h.finishTransfer(ctx, server.Object, id, ""); err != nil {
			return "", id, err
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
	if _, err := tx.ExecContext(ctx, "UPDATE access_reset_state SET revision=revision+1 WHERE id=1"); err != nil {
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
	live, err := h.reg.GetServer(ctx, id.Cluster, id.Namespace, obj.GetName())
	if err != nil || !liveShareOwner(live, id.Namespace, obj.GetName(), stamp.After) || live.GetUID() != obj.GetUID() || live.GetAnnotations()[transferReceiptAnnotation] != raw {
		return db.ErrAccessConflict
	}
	current, err := h.reg.ResolveWorkloadScope(ctx, id.Cluster, id.Namespace)
	if err != nil || current != id {
		return db.ErrAccessConflict
	}
	tx, err := h.db.BeginUserManagement(ctx)
	if err != nil {
		return fmt.Errorf("begin ownership receipt: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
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
