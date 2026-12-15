package handlers

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"
)

func mountedFleet(rt *access.Runtime) chi.Router {
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	MountFleet(r, rt.Registry, rt.Store)
	MountResources(r, rt.Registry, rt.Store)
	return r
}

func TestFleetRecoveryMatchesSingleServerControls(t *testing.T) {
	for _, tc := range []struct {
		name, skip, block string
		want              []string
	}{
		{"all", "", "", []string{"backups.create", "schedules.create"}},
		{"missing-template", "", "", []string{"backups.create", "schedules.create"}},
		{"no-backup-view", "backups:read", "", nil},
		{"no-schedule-view", "schedules:read", "", []string{"backups.create"}},
		{"no-backup-write", "backups:write", "", nil},
		{"blocked-schedule", "", "schedules.create", []string{"backups.create"}},
		{"blocked-backup", "", "backups.view", nil},
		{"blocked-result", "", "backups.create", nil},
		{"restore", "", "", []string{"backups.create", "schedules.create", "restores.applyExisting"}},
		{"restore-view", "", "restores.view", []string{"backups.create", "schedules.create"}},
		{"restore-apply", "", "restores.applyExisting", []string{"backups.create", "schedules.create"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			grants := []string{"servers:read", "backups:read", "backups:write", "schedules:read", "schedules:write"}
			if strings.HasPrefix(tc.name, "restore") {
				grants = append(grants, "backups:restore")
			}
			grants = slices.DeleteFunc(grants, func(key string) bool { return key == tc.skip })
			rt, user, k, _ := inlineTestPlacement(t, grants...)
			if tc.name == "missing-template" {
				if err := k.Dynamic.Resource(kube.GVRs["templates"]).Delete(t.Context(), "game", metav1.DeleteOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			if tc.block != "" {
				if err := blockContentAction(t.Context(), rt, user.ID, tc.block); err != nil {
					t.Fatal(err)
				}
			}
			r := mountedFleet(rt)
			rr := doWithUser(t, r, http.MethodGet, "/fleet/servers?cluster=local&namespace="+scope.DefaultNamespace, nil, user)
			var list fleetResult[fleetResource]
			if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &list) != nil || len(list.Items) != 1 || list.Items[0].Access == nil || list.Items[0].Access.Recovery == nil {
				t.Fatalf("fleet %d %s", rr.Code, rr.Body)
			}
			actual := *list.Items[0].Access.Recovery
			if actual == nil || !slices.Equal(actual, tc.want) {
				t.Fatalf("recovery %v want %v", actual, tc.want)
			}
			rr = doWithUser(t, r, http.MethodGet, "/servers/arena/access", nil, user)
			var detail struct {
				Available []string `json:"availableActions"`
			}
			if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &detail) != nil {
				t.Fatalf("detail %d %s", rr.Code, rr.Body)
			}
			for _, action := range []string{"backups.create", "schedules.create", "restores.applyExisting"} {
				if slices.Contains(detail.Available, action) != slices.Contains(actual, action) {
					t.Fatalf("detail %v disagrees with fleet %v", detail.Available, actual)
				}
			}
		})
	}
}

func TestScheduleListsRecheckAStaleOrRetargetedRow(t *testing.T) {
	for _, mode := range []string{"current", "deleted", "replaced", "retargeted", "blocked"} {
		t.Run(mode, func(t *testing.T) {
			rt, u, k, gs := inlineTestPlacement(t, "servers:read", "schedules:read")
			const ns = scope.DefaultNamespace
			job := fleetObject("BackupSchedule", ns, "nightly", "old-schedule")
			job.SetAnnotations(map[string]string{access.RecoveryServerUID: string(gs.GetUID())})
			job.Object["spec"] = map[string]any{"schedule": "0 2 * * *", "serverRef": map[string]any{"name": "arena"}}
			listed := job.DeepCopy()
			if mode == "replaced" {
				job.SetUID("new-schedule")
			}
			if mode == "retargeted" {
				prod := gs.DeepCopy()
				prod.SetName("production")
				prod.SetUID("prod-uid")
				if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Create(t.Context(), prod, metav1.CreateOptions{}); err != nil {
					t.Fatal(err)
				}
				job.SetAnnotations(map[string]string{access.RecoveryServerUID: string(prod.GetUID())})
				_ = unstructured.SetNestedField(job.Object, prod.GetName(), "spec", "serverRef", "name")
				if _, err := rt.Store.DB.ExecContext(t.Context(), `INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
      VALUES('hide-prod',?,'local','local-generation',?,?,'production','prod-uid','schedules.view','[]')`, u.ID, ns, "uid-"+ns); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "blocked" {
				if err := blockContentAction(t.Context(), rt, u.ID, "schedules.view"); err != nil {
					t.Fatal(err)
				}
			}
			res := kube.GVRs["schedules"]
			if mode != "deleted" {
				if _, err := k.Dynamic.Resource(res).Namespace(ns).Create(t.Context(), job, metav1.CreateOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", res.Resource, func(clienttesting.Action) (bool, runtime.Object, error) {
				return true, &unstructured.UnstructuredList{Items: []unstructured.Unstructured{*listed.DeepCopy()}}, nil
			})
			r := mountedFleet(rt)
			for _, path := range []string{"/schedules", "/fleet/schedules"} {
				rr := doWithUser(t, r, http.MethodGet, path+"?cluster=local&namespace="+ns, nil, u)
				if rr.Code != 200 || strings.Contains(rr.Body.String(), "nightly") != (mode == "current") || strings.Contains(rr.Body.String(), "prod-uid") {
					t.Fatalf("%s %d %s", path, rr.Code, rr.Body)
				}
			}
		})
	}
}
