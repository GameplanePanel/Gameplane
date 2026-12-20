package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestPinnedResticBackupNeedsCurrentRepository(t *testing.T) {
	rt, user, k, gs := inlineTestPlacement(t, "servers:read", "servers:write", "backups:read", "backups:restore")
	prepareRepository(t, k, "approved")
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	MountResources(r, rt.Registry, rt.Store)
	MountServerSettings(r, rt.Registry, nil)
	ns := gs.GetNamespace()
	backup := admissionBackup(t, k, gs, "restic-snapshot")
	_ = unstructured.SetNestedField(backup.Object, "approved", "spec", "repoRef", "name")
	backup.SetAnnotations(map[string]string{access.RecoveryServerUID: string(gs.GetUID()), access.RecoveryDestinationUID: "uid-approved"})
	backups := k.Dynamic.Resource(kube.GVRs["backups"]).Namespace(ns)
	ctx := access.WithRuntime(auth.WithUser(t.Context(), user), rt)
	check := func(name string, allow bool) {
		t.Helper()
		if _, err := backups.Update(ctx, backup, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		job := fleetObject("Restore", ns, name, "")
		job.Object["spec"] = map[string]any{"serverRef": map[string]any{"name": "arena"}, "backupRef": map[string]any{"name": backup.GetName()}}
		ref := &previewResource{Name: backup.GetName(), UID: string(backup.GetUID())}
		actions := []previewRequest{
			{Action: "restores.applyExisting", Operation: recoveryOp("POST", "/restores"), Resource: ref, Value: job.Object},
			{Action: "backups.download", Operation: recoveryOp("GET", "/backups/{name}:download"), Resource: ref},
		}
		rec := doWithUserContext(ctx, t, r, http.MethodPost, "/servers/arena/access/preview", map[string]any{"requests": actions}, user)
		var decisions []access.Decision
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &decisions) != nil || len(decisions) != 2 {
			t.Fatalf("preview: %d %s", rec.Code, rec.Body)
		}
		for _, d := range decisions {
			if (d.Status == access.Permitted) != allow {
				t.Fatalf("%s preview: %s", name, rec.Body)
			}
		}
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/backups/saved:download", nil)
		if grantArchive(req, k, "backups", backup.GetName(), string(backup.GetUID()), "backups.download") != allow {
			t.Fatalf("%s archive authorization disagreed", name)
		}
		rec = doWithUserContext(ctx, t, r, http.MethodPost, "/restores", job, user)
		if allow && rec.Code != 201 || !allow && rec.Code != 403 {
			t.Fatalf("%s restore: %d %s", name, rec.Code, rec.Body)
		}
	}
	check("current", true)
	secret := prepareRepository(t, k, "approved")
	delete(secret.Data, "password")
	if _, err := k.Typed.CoreV1().Secrets(ns).Update(ctx, secret, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	check("incomplete", false)
	prepareRepository(t, k, "approved")
	for _, header := range []string{"X-Gameplane-Server-UID", "X-Gameplane-Backup-UID"} {
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/backups/saved:download", nil)
		req.Header.Set(header, "old")
		if grantArchive(req, k, "backups", backup.GetName(), string(backup.GetUID()), "backups.download") {
			t.Fatalf("accepted stale %s", header)
		}
	}
	for _, pin := range []string{"stale", ""} {
		backup.SetAnnotations(map[string]string{access.RecoveryServerUID: string(gs.GetUID()), access.RecoveryDestinationUID: pin})
		check("old-"+pin+"pin", false)
	}
	backup.SetAnnotations(map[string]string{access.RecoveryServerUID: string(gs.GetUID()), "backup.gameplane.local/copy-aborted": "cancelled"})
	check("aborted", false)
}

func TestGenericRestoreConfirmsOnlyAnUnambiguousLiveUpload(t *testing.T) {
	for _, condition := range []string{"valid", "zero-generation", "mixed", "deleting", "confirmed", "stale-uid"} {
		t.Run(condition, func(t *testing.T) {
			rt, user, k, gs := inlineTestPlacement(t, "servers:read", "backups:read", "backups:restore")
			staged := newUploadRestoreFixture("waiting", "AwaitingConfirmation", 3, false)
			staged.SetAnnotations(map[string]string{access.RecoveryServerUID: string(gs.GetUID())})
			_ = unstructured.SetNestedField(staged.Object, gs.GetName(), "spec", "serverRef", "name")
			switch condition {
			case "zero-generation":
				staged.SetGeneration(0)
			case "mixed":
				_ = unstructured.SetNestedField(staged.Object, "other", "spec", "backupRef", "name")
			case "deleting":
				now := metav1.Now()
				staged.SetDeletionTimestamp(&now)
			case "confirmed":
				_ = unstructured.SetNestedField(staged.Object, true, "spec", "upload", "confirmed")
			}
			desired := staged.DeepCopy()
			_ = unstructured.SetNestedField(desired.Object, true, "spec", "upload", "confirmed")
			ctx := access.WithRuntime(auth.WithUser(t.Context(), user), rt)
			req := httptest.NewRequestWithContext(ctx, http.MethodPut, "/restores/waiting", nil)
			if condition == "stale-uid" {
				req.Header.Set("X-Gameplane-Server-UID", "previous")
			}
			if got := admitRecovery(req, k, "restores", desired, staged, nil); got != (condition == "valid") {
				t.Fatalf("admitted %v", got)
			}
		})
	}
}

func TestSnapshotSelectionPinsArePrivateAndCannotBeRetargeted(t *testing.T) {
	snapshot, backup := snapshotSourceObjects()
	backup.SetAnnotations(map[string]string{access.RecoveryServerUID: "uid-copy"})
	_ = unstructured.SetNestedField(backup.Object, "copy", "spec", "serverRef", "name")
	k := fakeKubeClient(snapshot, backup, templateObj("minecraft", nil))
	rt := fakeWorkloadRuntime(t, k, scope.DefaultCluster)
	u := workloadTestActor(t, rt.Store, "clone-admin", "admin")
	router := mountResourcesRouter(k)
	desired := snapshotSourceServer("copy")
	desired.SetAnnotations(map[string]string{access.RecoveryBackupUID: "forged", snapshotUIDAnnotation: "forged"})
	rec := doWithUser(t, router, http.MethodPost, "/servers", desired, testAdminUser())
	if rec.Code != 201 || strings.Contains(rec.Body.String(), "access-") {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	load := func() *unstructured.Unstructured {
		t.Helper()
		live, err := k.GetServer(t.Context(), scope.DefaultNamespace, "copy")
		if err != nil {
			t.Fatal(err)
		}
		return live
	}
	for range 2 {
		live := load()
		ann := live.GetAnnotations()
		if ann[access.RecoveryBackupUID] != string(backup.GetUID()) || ann[snapshotUIDAnnotation] != string(snapshot.GetUID()) {
			t.Fatalf("incorrect pins: %v", ann)
		}
		live.SetAnnotations(map[string]string{access.RecoveryBackupUID: "another", snapshotUIDAnnotation: "another"})
		rec := doWithUser(t, router, http.MethodPut, "/servers/copy", live, testAdminUser())
		if rec.Code != 200 || strings.Contains(rec.Body.String(), "access-") {
			t.Fatalf("ordinary edit: %d %s", rec.Code, rec.Body)
		}
	}
	src := load()
	ctx := auth.WithUser(access.WithRuntime(t.Context(), rt), u)
	b, err := rt.RecoveryBinding(ctx, u.ID, scope.DefaultCluster, scope.DefaultNamespace, "copy", string(src.GetUID()))
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(access.WithBinding(ctx, b), http.MethodPost, "/servers/copy:clone", nil)
	clone := func() bool {
		_, refusal := prepareClone(req, rt.Registry, k, src, "clone", newConfigRuleCache(k), nil)
		return refusal == nil
	}
	if !clone() {
		t.Fatal("current snapshot could not be cloned")
	}
	for _, key := range []string{access.RecoveryBackupUID, snapshotUIDAnnotation} {
		original := src.GetAnnotations()
		pins := src.GetAnnotations()
		pins[key] = "stale"
		src.SetAnnotations(pins)
		if clone() {
			t.Fatalf("clone adopted replacement %s", key)
		}
		src.SetAnnotations(original)
	}
	live := load()
	unstructured.RemoveNestedField(live.Object, "spec", "storage", "dataSource")
	if rec := doWithUser(t, router, http.MethodPut, "/servers/copy", live, testAdminUser()); rec.Code != 200 {
		t.Fatalf("clear: %d %s", rec.Code, rec.Body)
	}
	if ann := load().GetAnnotations(); ann[access.RecoveryBackupUID] != "" || ann[snapshotUIDAnnotation] != "" {
		t.Fatalf("stale pins: %v", ann)
	}
}
