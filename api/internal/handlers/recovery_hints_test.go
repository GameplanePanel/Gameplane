package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

func recoveryHintRow(ctx context.Context, t *testing.T, r http.Handler, user *auth.User, path string) map[string]any {
	t.Helper()
	rec := doWithUserContext(ctx, t, r, http.MethodGet, path, nil, user)
	var rows fleetResult[fleetResource]
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &rows) != nil || len(rows.Items) != 1 {
		t.Fatalf("%s gave %d %s", path, rec.Code, rec.Body)
	}
	for _, private := range []string{"snapshotID", "repoRef", "access-destination-uid", "stored-snapshot", "repository"} {
		if strings.Contains(rec.Body.String(), private) {
			t.Fatalf("%s leaked %q in %s", path, private, rec.Body)
		}
	}
	return rows.Items[0].Resource.Object
}

func TestResticHintPreviewAndSubmissionNeedTheSelectedCompleteSource(t *testing.T) {
	for _, cluster := range []string{"local", "remote"} {
		t.Run(cluster, func(t *testing.T) {
			rt, user, k, gs := inlineTestPlacement(t, "servers:read", "servers:write", "backups:read", "backups:restore")
			ns := gs.GetNamespace()
			if cluster == "remote" {
				// A working local backup with the same name never substitutes for the remote source.
				admissionBackup(t, k, gs, "restic-snapshot")
				k, _ = rt.Registry.Get(cluster)
				gs.SetUID("remote-server")
				if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Create(t.Context(), gs, metav1.CreateOptions{}); err != nil {
					t.Fatal(err)
				}
				bindAccountActor(t, rt.Store, user, "admin")
			}
			saved := admissionBackup(t, k, gs, "")
			r := mountedFleet(rt)
			MountServerSettings(r, rt.Registry, nil)
			query := "?cluster=" + cluster + "&namespace=" + ns
			for _, scenario := range []string{"legacy", "current", "missing-repo", "invalid-repo", "missing-snapshot", "not-ready", "abort", "stale-destination"} {
				obj := saved.DeepCopy()
				if scenario != "legacy" {
					_ = unstructured.SetNestedField(obj.Object, "restic-snapshot", "spec", "strategy")
				}
				switch scenario {
				case "missing-repo":
					unstructured.RemoveNestedField(obj.Object, "spec", "repoRef")
				case "invalid-repo":
					_ = unstructured.SetNestedField(obj.Object, "../another", "spec", "repoRef", "name")
				case "missing-snapshot":
					_ = unstructured.SetNestedField(obj.Object, " ", "status", "snapshotID")
				case "not-ready":
					_ = unstructured.SetNestedField(obj.Object, "Running", "status", "phase")
				case "abort":
					stampRecovery(obj, "backup.gameplane.local/copy-aborted", "cancelled")
				case "stale-destination":
					stampRecovery(obj, access.RecoveryDestinationUID, "stale")
				}
				if _, err := k.Dynamic.Resource(kube.GVRs["backups"]).Namespace(ns).Update(t.Context(), obj, metav1.UpdateOptions{}); err != nil {
					t.Fatal(err)
				}
				ok := scenario == "legacy" || scenario == "current"
				row := recoveryHintRow(t.Context(), t, r, user, "/fleet/backups"+query)
				if row["canRestore"] != ok || row["canDownload"] != ok {
					t.Fatalf("%s hints = %v", scenario, row)
				}
				item := doWithUser(t, r, http.MethodGet, "/backups/saved"+query, nil, user)
				var direct map[string]any
				if item.Code != 200 || json.Unmarshal(item.Body.Bytes(), &direct) != nil || direct["canRestore"] != ok || direct["canDownload"] != nil {
					t.Fatalf("%s detail = %d %s", scenario, item.Code, item.Body)
				}
				job := fleetObject("Restore", ns, "copy-"+scenario, "")
				job.Object["spec"] = map[string]any{"backupRef": map[string]any{"name": saved.GetName()}, "serverRef": map[string]any{"name": gs.GetName()}}
				ref := &previewResource{Name: saved.GetName(), UID: string(saved.GetUID())}
				actions := []previewRequest{
					{Action: "restores.applyExisting", Operation: recoveryOp("POST", "/restores"), Resource: ref, Value: job.Object},
					{Action: "backups.download", Operation: recoveryOp("GET", "/backups/{name}:download"), Resource: ref},
				}
				rec := doWithUser(t, r, http.MethodPost, "/servers/arena/access/preview"+query, map[string]any{"requests": actions}, user)
				var decisions []access.Decision
				if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &decisions) != nil || len(decisions) != len(actions) {
					t.Fatalf("%s preview = %d %s", scenario, rec.Code, rec.Body)
				}
				for _, d := range decisions {
					if (d.Status == access.Permitted) != ok {
						t.Fatalf("%s preview %s", scenario, rec.Body)
					}
				}
				rec = doWithUser(t, r, http.MethodPost, "/restores"+query, job, user)
				if ok && rec.Code != 201 || !ok && rec.Code != 403 {
					t.Fatalf("%s submission %d %s", scenario, rec.Code, rec.Body)
				}
			}
		})
	}
}

func TestCSIRestoreHintNeedsCurrentSnapshotAndSourceAuthority(t *testing.T) {
	for _, mode := range []string{"current", "running", "stale-snapshot", "no-creation", "missing-template", "backups.download", "restores.view", "restores.createNew"} {
		t.Run(mode, func(t *testing.T) {
			grants := []string{"servers:read", "templates:read", "backups:read", "backups:restore"}
			if mode != "no-creation" {
				grants = append(grants, "servers:write")
			}
			rt, user, k, gs := inlineTestPlacement(t, grants...)
			backup := admissionBackup(t, k, gs, "volume-snapshot")
			ns := gs.GetNamespace()
			switch mode {
			case "running":
				_ = unstructured.SetNestedField(backup.Object, "Running", "status", "phase")
				if _, err := k.Dynamic.Resource(kube.GVRs["backups"]).Namespace(ns).Update(t.Context(), backup, metav1.UpdateOptions{}); err != nil {
					t.Fatal(err)
				}
			case "stale-snapshot":
				snaps := k.Dynamic.Resource(volumeSnapshotGVR).Namespace(ns)
				snap, err := snaps.Get(t.Context(), strAt(backup, "status", "snapshotID"), metav1.GetOptions{})
				if err != nil {
					t.Fatal(err)
				}
				snap.SetUID("replacement")
				if _, err := snaps.Update(t.Context(), snap, metav1.UpdateOptions{}); err != nil {
					t.Fatal(err)
				}
			case "missing-template":
				if err := k.Dynamic.Resource(kube.GVRs["templates"]).Delete(t.Context(), "game", metav1.DeleteOptions{}); err != nil {
					t.Fatal(err)
				}
			case "backups.download", "restores.view", "restores.createNew":
				if err := blockContentAction(t.Context(), rt, user.ID, mode); err != nil {
					t.Fatal(err)
				}
			}
			row := recoveryHintRow(t.Context(), t, mountedFleet(rt), user, "/fleet/backups?cluster=local&namespace="+ns)
			if row["canRestore"] != (mode == "current") || row["canDownload"] != false {
				t.Fatalf("hints %v", row)
			}
		})
	}
}

func TestFleetScheduleHintsMatchEffectiveToggleDeleteAndOwner(t *testing.T) {
	for _, tc := range []struct {
		mode                 string
		toggle, remove, open bool
	}{
		{"resume", true, true, false},
		{"pause-stale", true, true, false},
		{"resume-stale", false, true, false},
		{"schedules.resume", false, true, false},
		{"schedules.pause", false, true, false},
		{"schedules.delete", true, false, false},
		{"backups.create", false, true, false},
		{"backups.delete", false, true, false},
		{"power.stop", false, true, false},
		{"managed", false, false, true},
		{"read-only", false, false, false},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			grants := []string{"servers:read", "backups:read", "backups:write", "schedules:read", "schedules:write"}
			if tc.mode != "read-only" {
				grants = append(grants, "servers:write")
			}
			rt, u, k, gs := inlineTestPlacement(t, grants...)
			ns := gs.GetNamespace()
			prepareRepository(t, k, "approved")
			job := fleetObject("BackupSchedule", ns, "nightly", "nightly-uid")
			job.SetGeneration(2)
			job.SetResourceVersion("43")
			spec := policyForDestination("approved")
			spec["serverRef"] = map[string]any{"name": gs.GetName()}
			spec["suspend"] = tc.mode != "pause-stale" && tc.mode != "schedules.pause"
			if tc.mode == "power.stop" {
				spec["powerPolicy"] = "stop-copy-restart"
			}
			if tc.mode == "backups.delete" {
				spec["retention"] = map[string]any{"keepLast": int64(2)}
			}
			job.Object["spec"] = spec
			pin := "uid-approved"
			if strings.HasSuffix(tc.mode, "-stale") {
				pin = "stale"
			}
			job.SetAnnotations(map[string]string{access.RecoveryServerUID: string(gs.GetUID()), access.RecoveryDestinationUID: pin})
			managed := tc.mode == "managed" || tc.mode == "read-only"
			if managed {
				job.SetOwnerReferences([]metav1.OwnerReference{{Kind: "GameServer", APIVersion: gameServerAPIVersion, UID: gs.GetUID(), Name: gs.GetName()}})
			}
			if strings.Contains(tc.mode, ".") {
				if err := blockContentAction(t.Context(), rt, u.ID, tc.mode); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := k.Dynamic.Resource(kube.GVRs["schedules"]).Namespace(ns).Create(t.Context(), job, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			r := mountedFleet(rt)
			row := recoveryHintRow(t.Context(), t, r, u, "/fleet/schedules?cluster=local&namespace="+ns)
			if row["canToggle"] != tc.toggle || row["canDelete"] != tc.remove || row["canOpenSettings"] != tc.open || (row["serverManaged"] == true) != managed {
				t.Fatalf("hints %v", row)
			}
			projected := &unstructured.Unstructured{Object: row}
			_ = unstructured.SetNestedField(row, !spec["suspend"].(bool), "spec", "suspend")
			rec := doWithUser(t, r, http.MethodPut, "/schedules/nightly", projected, u)
			if tc.toggle && rec.Code != 200 || !tc.toggle && rec.Code != 403 {
				t.Fatalf("toggle %d %s", rec.Code, rec.Body)
			}
			if tc.toggle {
				saved, err := k.Dynamic.Resource(kube.GVRs["schedules"]).Namespace(ns).Get(t.Context(), "nightly", metav1.GetOptions{})
				if err != nil {
					t.Fatal(err)
				}
				for _, key := range []string{"canToggle", "canDelete", "canOpenSettings", "accessTarget"} {
					if _, present := saved.Object[key]; present {
						t.Fatalf("persisted %s", key)
					}
				}
			}
		})
	}
}

func TestRecoveryRefusesRegistryReplacementDuringLookup(t *testing.T) {
	for _, action := range []string{"detail", "delete", "restore", "backup"} {
		t.Run(action, func(t *testing.T) {
			rt, u, _, gs := inlineTestPlacement(t, "servers:read", "servers:write", "backups:read", "backups:restore", "backups:write")
			ns := gs.GetNamespace()
			k, _ := rt.Registry.Get("remote")
			bindAccountActor(t, rt.Store, u, "admin")
			if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Create(t.Context(), gs, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			backup := admissionBackup(t, k, gs, "restic-snapshot")
			other := fakeKubeClient(gs.DeepCopy(), backup.DeepCopy())
			other.Typed = k.Typed
			dyn := k.Dynamic.(*dynamicfake.FakeDynamicClient)
			resource := kube.GVRs["backups"].Resource
			if action == "backup" {
				resource = kube.GVRs["servers"].Resource
			}
			swapped := false
			dyn.PrependReactor("get", resource, func(clienttesting.Action) (bool, runtime.Object, error) {
				rt.Registry.SetWithUID("remote", "remote-generation", other)
				swapped = true
				return false, nil, nil
			})
			dyn.ClearActions()
			method, path, status := http.MethodDelete, "/backups/saved", 404
			var obj *unstructured.Unstructured
			switch action {
			case "detail":
				method = http.MethodGet
			case "restore":
				method, path, status = http.MethodPost, "/restores", 403
				obj = fleetObject("Restore", ns, "recovery", "")
				obj.Object["spec"] = map[string]any{"serverRef": map[string]any{"name": "arena"}, "backupRef": map[string]any{"name": "saved"}}
			case "backup":
				method, path, status = http.MethodPost, "/backups", 403
				obj = fleetObject("Backup", ns, "fresh", "")
				obj.Object["spec"] = map[string]any{"serverRef": map[string]any{"name": "arena"}, "strategy": "volume-snapshot"}
			}
			rec := doWithUser(t, mountedFleet(rt), method, path+"?cluster=remote&namespace="+ns, obj, u)
			if !swapped || rec.Code != status {
				t.Fatalf("swapped %v %d %s", swapped, rec.Code, rec.Body)
			}
			for _, d := range []*dynamicfake.FakeDynamicClient{dyn, other.Dynamic.(*dynamicfake.FakeDynamicClient)} {
				for _, a := range d.Actions() {
					if a.GetVerb() == "create" || a.GetVerb() == "delete" {
						t.Fatalf("mutated %v", a)
					}
				}
			}
		})
	}
}

func TestRecoveryRechecksSourceBlocksAfterDestinationLookup(t *testing.T) {
	rt, u, k, gs := inlineTestPlacement(t, "servers:read", "backups:read", "backups:restore")
	ns := gs.GetNamespace()
	dest := gs.DeepCopy()
	dest.SetName("production")
	dest.SetUID("production-uid")
	if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Create(t.Context(), dest, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	src := admissionBackup(t, k, gs, "restic-snapshot")
	changed := false
	k.Typed.(*kubefake.Clientset).PrependReactor("list", "secrets", func(clienttesting.Action) (bool, runtime.Object, error) {
		if !changed {
			changed = true
			if err := blockContentAction(t.Context(), rt, u.ID, "backups.download"); err != nil {
				t.Fatal(err)
			}
		}
		return false, nil, nil
	})
	job := destinationRestore(ns, dest.GetName(), src.GetName())
	rec := doWithUser(t, mountedFleet(rt), http.MethodPost, "/restores", job, u)
	if !changed || rec.Code != 403 {
		t.Fatalf("changed %v %d %s", changed, rec.Code, rec.Body)
	}
	if _, err := k.Dynamic.Resource(kube.GVRs["restores"]).Namespace(ns).Get(t.Context(), job.GetName(), metav1.GetOptions{}); err == nil {
		t.Fatal("restore reached the worker")
	}
}
