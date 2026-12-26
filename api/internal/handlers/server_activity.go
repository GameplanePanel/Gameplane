package handlers

import (
	"fmt"
	"net/http"
	"strconv"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

type serverActivityItem struct {
	ID        int64  `json:"id"`
	TS        string `json:"ts"`
	Actor     string `json:"actor"`
	Operation string `json:"operation"`
	Status    int    `json:"status"`
}

func (h settingsAccess) serverActivity(w http.ResponseWriter, req *http.Request) {
	ctx := req.Context()
	rt := access.RuntimeFrom(ctx)
	b, ok := h.boundServer(req)
	if !ok || !isPanelSession(ctx) || b.Snapshot.Decide(access.Request{Action: "activity.view", Operation: access.Projection("activity.view")}, b.Server.Gates(ctx)).Status != access.Permitted {
		http.NotFound(w, req)
		return
	}
	limit, _ := strconv.Atoi(req.URL.Query().Get("limit"))
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	before, _ := strconv.ParseInt(req.URL.Query().Get("before"), 10, 64)
	t := b.Server.Target
	k, ok := h.reg.Get(t.Cluster)
	if !ok || !workloadClientReady(k) {
		http.NotFound(w, req)
		return
	}
	rows, err := rt.Store.DB.QueryContext(ctx, `SELECT e.id,e.ts,e.actor,s.operation,e.status FROM audit_scope_targets s JOIN audit_events e ON e.id=s.event_id
 WHERE s.registration_uid=? AND s.namespace_uid=? AND s.server_uid=? AND s.subject=? AND (CAST(? AS BIGINT)=0 OR s.event_id<?) ORDER BY s.event_id DESC LIMIT ?`, t.RegistrationUID, t.NamespaceUID, t.UID, t.Name, before, before, limit)
	if err != nil {
		httperr.Write(w, req, fmt.Errorf("read server activity: %w", err))
		return
	}
	defer func() { _ = rows.Close() }()
	items := []serverActivityItem{}
	for rows.Next() {
		var v serverActivityItem
		if err := rows.Scan(&v.ID, &v.TS, &v.Actor, &v.Operation, &v.Status); err != nil {
			httperr.Write(w, req, fmt.Errorf("scan server activity: %w", err))
			return
		}
		items = append(items, v)
	}
	if err := rows.Err(); err != nil {
		httperr.Write(w, req, fmt.Errorf("iterate server activity: %w", err))
		return
	}
	if !currentServerBrowser(ctx, k) {
		httperr.Write(w, req, apierrors.NewNotFound(kube.GVRs["servers"].GroupResource(), t.Name))
		return
	}
	writeJSON(w, items)
}
