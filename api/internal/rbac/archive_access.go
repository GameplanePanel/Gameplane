package rbac

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

var errArchiveForbidden = errors.New("archive operation forbidden")
var errArchiveTarget = errors.New("invalid archive target")

// Pin both the stream's Kubernetes identities and the decision that opened it.
// The session watcher calls this on every tick, including while the client is idle.
func archiveBinding(r *http.Request, rt *access.Runtime, actor int64) (access.Binding, error) {
	cl := scope.RequestedCluster(r)
	ns, err := scope.Resolve(r)
	if err != nil {
		return access.Binding{}, fmt.Errorf("resolve archive namespace: %w", err)
	}
	action := "restores.upload"
	op := sa.Operation{Transport: "HTTP", Name: "POST /restores:upload"}
	query := r.URL.Query()
	server := strings.TrimSpace(query.Get("server"))
	backupName := ""
	if r.Method == "GET" {
		action = "backups.download"
		op.Name = "GET /backups/{name}:download"
		backupName = strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/backups/"), ":download")
		if backupName == "" {
			return access.Binding{}, errors.New("missing archive backup")
		}
	} else {
		if len(query["server"]) != 1 || len(validation.IsDNS1123Label(server)) != 0 {
			return access.Binding{}, errArchiveTarget
		}
		for key := range query {
			if key != "server" && strings.EqualFold(key, "server") {
				return access.Binding{}, errArchiveTarget
			}
		}
	}
	if !serverRuntimeReady(rt) {
		return access.Binding{}, errors.New("unavailable archive policy")
	}
	sameCaller := pinServerCaller(r.Context(), rt, actor)
	k, _ := rt.Registry.Get(cl)
	load := func(ctx context.Context, id int64) (access.Binding, string, error) {
		if !sameCaller(ctx) || !currentTransferClient(rt, cl, k) {
			return access.Binding{}, "", errors.New("unavailable registration")
		}
		if backupName == "" {
			b, err := rt.RecoveryBinding(ctx, id, cl, ns, server, "")
			return b, "", err
		}
		child, err := k.Dynamic.Resource(kube.GVRs["backups"]).Namespace(ns).Get(ctx, backupName, metav1.GetOptions{})
		if err != nil {
			return access.Binding{}, "", fmt.Errorf("read archive backup: %w", err)
		}
		if child == nil || child.GetName() != backupName || child.GetDeletionTimestamp() != nil {
			return access.Binding{}, "", errors.New("unavailable archive backup")
		}
		b, err := rt.ChildBinding(ctx, id, cl, ns, "backups", child)
		return b, string(child.GetUID()), err
	}
	b, child, err := load(r.Context(), actor)
	if err != nil {
		return access.Binding{}, fmt.Errorf("resolve archive target: %w", err)
	}
	if !currentTransferClient(rt, cl, k) {
		return access.Binding{}, errors.New("archive registration changed")
	}
	if access.RecoveryDecision(r.Context(), b, action, op, nil, true).Status != access.Permitted {
		visible := "server.view"
		if backupName != "" {
			visible = "backups.view"
		}
		if access.RecoveryDecision(r.Context(), b, visible, access.Projection(visible), nil, true).Status == access.Permitted {
			return access.Binding{}, errArchiveForbidden
		}
		return access.Binding{}, errors.New("unavailable archive")
	}
	initial := b.Server.Target
	b.Revalidate = func(ctx context.Context, id int64) bool {
		if id != actor {
			return false
		}
		current, uid, err := load(ctx, id)
		t := current.Server.Target
		return err == nil && currentTransferClient(rt, cl, k) && uid == child &&
			t.RegistrationUID == initial.RegistrationUID && t.NamespaceUID == initial.NamespaceUID && t.UID == initial.UID &&
			access.RecoveryDecision(ctx, current, action, op, nil, true).Status == access.Permitted
	}
	return b, nil
}
