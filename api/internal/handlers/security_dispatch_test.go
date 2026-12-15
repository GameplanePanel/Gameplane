package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clienttesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
)

func TestSecurityOverrideRechecksAfterIntentAudit(t *testing.T) {
	for _, route := range []string{"create", "clone", "full", "typed"} {
		changes := []string{"approved", "switch", "selector", "permission", "initially-off"}
		if route == "full" || route == "typed" {
			changes = append(changes, "status")
		}
		for _, change := range changes {
			t.Run(route+"/"+change, func(t *testing.T) {
				ctx := t.Context()
				rt, user, k, gs := inlineTestPlacement(t, "servers:read", "servers:write", "templates:read", "servers:security")
				user.Username = "inline-actor"
				rt.Registry.SetControlPlaneNamespace(secSetNamespace)
				cs := installRootSwitch(t, k, "true")
				count := func(reason string, status int) int {
					t.Helper()
					var n int
					if err := rt.Store.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM audit_events WHERE reason LIKE ? AND status=?", reason, status).Scan(&n); err != nil {
						t.Fatal(err)
					}
					return n
				}
				r := chi.NewRouter()
				r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
				a := audit.New(rt.Store)
				MountResources(r, rt.Registry, rt.Store, a)
				MountLifecycle(r, rt.Registry, a)
				MountServerSettings(r, rt.Registry, a)
				security := map[string]any{"runAsUser": map[string]any{"value": int64(0)}}
				desired := gs.DeepCopy()
				desired.Object["spec"].(map[string]any)["security"] = security
				var in any = desired
				method, path, target, success := http.MethodPut, "/servers/arena", "arena", http.StatusOK
				switch route {
				case "create":
					method, path, target, success = http.MethodPost, "/servers", "copy", http.StatusCreated
					obj := fleetObject("GameServer", gs.GetNamespace(), target, "")
					obj.Object["spec"] = desired.Object["spec"]
					in = obj
				case "clone":
					method, path, target = http.MethodPost, "/servers/arena:clone", "copy"
					in = map[string]string{"newName": target}
					if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(gs.GetNamespace()).Update(ctx, desired, metav1.UpdateOptions{}); err != nil {
						t.Fatal(err)
					}
				case "typed":
					path += "/settings/security"
					in = sectionData{UID: string(gs.GetUID()), ResourceVersion: gs.GetResourceVersion(), Fields: security}
				}
				switch change {
				case "selector", "permission":
					trigger := `CREATE TRIGGER withdraw_override AFTER INSERT ON audit_events WHEN NEW.reason LIKE 'security:%'
						BEGIN DELETE FROM role_permissions WHERE role_name='inline-manager' AND permission='servers:security'; END`
					if change == "selector" {
						trigger = `CREATE TRIGGER withdraw_override AFTER INSERT ON audit_events WHEN NEW.reason LIKE 'security:%'
							BEGIN INSERT INTO workload_permission_targets(role_name,permission,target_uid) VALUES ('inline-manager','servers:security','fsGroup'); END`
					}
					if _, err := rt.Store.DB.ExecContext(ctx, trigger); err != nil {
						t.Fatal(err)
					}
				case "status":
					// Advance only the resource version during the post-audit
					// switch read, after the initial update checks have passed.
					cs.PrependReactor("get", "configmaps", func(action clienttesting.Action) (bool, runtime.Object, error) {
						if action.(clienttesting.GetAction).GetName() == securitySettingsConfigMap && count("security:%", success) > 0 {
							next := gs.DeepCopy()
							next.SetResourceVersion("38")
							if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(gs.GetNamespace()).Update(ctx, next, metav1.UpdateOptions{}); err != nil {
								t.Fatal(err)
							}
						}
						return false, nil, nil
					})
				case "switch", "initially-off":
					cs.PrependReactor("get", "configmaps", func(action clienttesting.Action) (bool, runtime.Object, error) {
						if action.(clienttesting.GetAction).GetName() == securitySettingsConfigMap && (change == "initially-off" || count("security:%", success) > 0) {
							return true, secSetConfigMap("false"), nil
						}
						return false, nil, nil
					})
				}
				want, intent, failed := http.StatusForbidden, 1, 1
				if change == "approved" {
					want, failed = success, 0
				}
				if change == "initially-off" {
					intent, failed = 0, 0
				}
				saveStatus := http.StatusForbidden
				if change == "status" {
					want, saveStatus = http.StatusConflict, http.StatusConflict
				}
				rec := doWithUserContext(ctx, t, r, method, path, in, user)
				if rec.Code != want || count("security:%", success) != intent || count("security_save_failed", saveStatus) != failed ||
					change == "initially-off" && count("security_root_disabled:runAsUser", 403) != 1 {
					t.Fatalf("response %d %s, intents=%d failures=%d", rec.Code, rec.Body, count("security:%", success), count("security_save_failed", saveStatus))
				}
				stored, err := k.GetServer(ctx, gs.GetNamespace(), target)
				if change != "approved" && target == "copy" {
					if !apierrors.IsNotFound(err) {
						t.Fatalf("unexpected create: %v %v", stored, err)
					}
				} else if err != nil || isRootSecuritySetting("runAsUser", securityBlock(stored)["runAsUser"]) != (change == "approved") {
					t.Fatalf("wrong stored setting: %v %v", stored, err)
				}
			})
		}
	}
}

func TestCSIRestoreRechecksRootAfterProvider(t *testing.T) {
	for _, mode := range []string{"preview", "save", "allowed"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			f := newInitialContentFixture(t)
			f.grant(t, "servers:security")
			f.src.Object["spec"].(map[string]any)["security"] = map[string]any{"runAsGroup": map[string]any{"useImageDefault": true}}
			f.persistSource(t)
			f.rt.Registry.SetControlPlaneNamespace(secSetNamespace)
			cs := installRootSwitch(t, f.k, "true")
			lookedUp := false
			f.catalog.onLookup = func(context.Context) error { lookedUp = true; return nil }
			cs.PrependReactor("get", "configmaps", func(action clienttesting.Action) (bool, runtime.Object, error) {
				if action.(clienttesting.GetAction).GetName() == securitySettingsConfigMap && lookedUp && mode != "allowed" {
					return true, secSetConfigMap("false"), nil
				}
				return false, nil, nil
			})
			ns := f.src.GetNamespace()
			backup := admissionBackup(t, f.k, f.src, "volume-snapshot")
			job := fleetObject("Restore", ns, "recover", "")
			job.Object["spec"] = map[string]any{"serverRef": map[string]any{"name": "copy"}, "backupRef": map[string]any{"name": backup.GetName()}}
			if mode == "preview" {
				item := previewRequest{Action: "restores.createNew", Operation: recoveryOp("POST", "/restores"), Resource: &previewResource{Name: backup.GetName(), UID: string(backup.GetUID())}, Value: job.Object}
				rec := doWithUserContext(ctx, t, f.router, http.MethodPost, "/servers/arena/access/preview", map[string]any{"requests": []previewRequest{item}}, f.u)
				var decisions []access.Decision
				if rec.Code != 200 || !lookedUp || json.Unmarshal(rec.Body.Bytes(), &decisions) != nil || len(decisions) != 1 || decisions[0].Status == access.Permitted {
					t.Fatalf("unsafe preview: %d %s", rec.Code, rec.Body)
				}
				return
			}
			rec := doWithUserContext(ctx, t, f.router, http.MethodPost, "/restores", job, f.u)
			if !lookedUp || mode == "save" && rec.Code != 403 || mode == "allowed" && rec.Code != 201 {
				t.Fatalf("restore: %d %s", rec.Code, rec.Body)
			}
			_, err := f.k.Dynamic.Resource(kube.GVRs["restores"]).Namespace(ns).Get(ctx, job.GetName(), metav1.GetOptions{})
			if mode == "save" && !apierrors.IsNotFound(err) || mode == "allowed" && err != nil {
				t.Fatalf("unexpected restore: %v", err)
			}
		})
	}
}
