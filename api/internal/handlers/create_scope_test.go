package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
)

func TestCreatePinsSelectedNamespaceBeforeReadingProposal(t *testing.T) {
	for _, kind := range []string{"servers", "backups", "restores", "schedules"} {
		for _, change := range []string{"approved", "namespace", "registration", "management", "permission"} {
			t.Run(kind+"/"+change, func(t *testing.T) {
				rt, actor, k, gs := inlineTestPlacement(t, "servers:read", "servers:write", "templates:read", "backups:read", "backups:write", "backups:restore", "schedules:read", "schedules:write")
				actor.Username = "inline-actor"
				ctx := auth.WithUser(t.Context(), actor)
				ns := gs.GetNamespace()
				router := chi.NewRouter()
				router.Use(rbac.MiddlewareWithServerAccess(rt, nil))
				MountResources(router, rt.Registry, rt.Store)
				var proposal *unstructured.Unstructured
				switch kind {
				case "servers":
					proposal = fleetObject("GameServer", ns, "new-server", "")
					proposal.Object["spec"] = gs.Object["spec"]
				case "backups":
					proposal = fleetObject("Backup", ns, "on-demand", "")
					proposal.Object["spec"] = map[string]any{"serverRef": map[string]any{"name": "arena"}, "strategy": "volume-snapshot"}
				case "schedules":
					proposal = fleetObject("BackupSchedule", ns, "automatic", "")
					proposal.Object["spec"] = map[string]any{"serverRef": map[string]any{"name": "arena"}, "strategy": "volume-snapshot", "schedule": "0 2 * * *"}
				case "restores":
					backup := admissionBackup(t, k, gs, "volume-snapshot")
					proposal = fleetObject("Restore", ns, "restore", "")
					proposal.Object["spec"] = map[string]any{"serverRef": map[string]any{"name": "copy"}, "backupRef": map[string]any{"name": backup.GetName()}}
				}
				raw, err := json.Marshal(proposal)
				if err != nil {
					t.Fatal(err)
				}
				body := &ownerRequestReader{reader: strings.NewReader(string(raw)), before: func() {
					switch change {
					case "namespace", "registration":
						namespaces := k.Typed.CoreV1().Namespaces()
						name := ns
						if change == "registration" {
							name = metav1.NamespaceSystem
						}
						row, err := namespaces.Get(ctx, name, metav1.GetOptions{})
						if err != nil {
							t.Fatal(err)
						}
						row.UID = "new-generation"
						if _, err = namespaces.Update(ctx, row, metav1.UpdateOptions{}); err != nil {
							t.Fatal(err)
						}
					case "management":
						rt.Registry.SetManagement(&kube.Client{Typed: k.Typed, Dynamic: k.Dynamic})
					case "permission":
						if _, err := rt.Store.DB.ExecContext(ctx, "DELETE FROM role_permissions WHERE role_name='inline-manager'"); err != nil {
							t.Fatal(err)
						}
					}
				}}
				req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/"+kind, body)
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				stored, err := k.Dynamic.Resource(kube.GVRs[kind]).Namespace(ns).Get(ctx, proposal.GetName(), metav1.GetOptions{})
				if change == "approved" {
					if rec.Code != http.StatusCreated || err != nil {
						t.Fatalf("create %d %s: %v", rec.Code, rec.Body, err)
					}
				} else if rec.Code != http.StatusForbidden || !apierrors.IsNotFound(err) {
					t.Fatalf("changed scope: %d %s, stored=%v err=%v", rec.Code, rec.Body, stored, err)
				}
			})
		}
	}
}
