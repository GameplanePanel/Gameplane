package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func checkScopedCSIRecovery(t *testing.T, store *db.Store, k *kube.Client, user int64, source *unstructured.Unstructured, post func(string, any, int) *httptest.ResponseRecorder, protected bool) {
	t.Helper()
	ctx := t.Context()
	ns := source.GetNamespace()
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO server_access_memberships(user_id,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,grants)
		VALUES(?,'remote','remote-generation',?,?,?,?,?)`, user, ns, "uid-"+ns, source.GetName(), string(source.GetUID()), `[{"action":"server.view"},{"action":"backups.view"},{"action":"restores.view"},{"action":"restores.createNew"}]`); err != nil {
		t.Fatal(err)
	}
	backup := newBackupFixture(source.GetName()+"-backup", "Succeeded", "volume-snapshot")
	backup.SetUID(source.GetUID() + "-backup")
	backup.SetNamespace(ns)
	backup.SetAnnotations(map[string]string{access.RecoveryServerUID: string(source.GetUID())})
	if err := unstructured.SetNestedField(backup.Object, source.GetName(), "spec", "serverRef", "name"); err != nil {
		t.Fatal(err)
	}
	snapshot := seedAdmissionSnapshot(t, k, backup)
	if _, err := k.Dynamic.Resource(kube.GVRs["backups"]).Namespace(ns).Create(ctx, backup, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	propose := func(name, destination string) *unstructured.Unstructured {
		obj := fleetObject("Restore", ns, name, "")
		obj.Object["spec"] = map[string]any{"serverRef": map[string]any{"name": destination}, "backupRef": map[string]any{"name": backup.GetName()}}
		return obj
	}
	preview := func(obj *unstructured.Unstructured, action, want string) {
		t.Helper()
		item := previewRequest{Action: action, Operation: recoveryOp("POST", "/restores"), Resource: &previewResource{Name: backup.GetName(), UID: string(backup.GetUID())}, Value: obj.Object}
		out := post("/servers/"+source.GetName()+"/access/preview", map[string]any{"requests": []previewRequest{item}}, http.StatusOK)
		var decisions []access.Decision
		if err := json.Unmarshal(out.Body.Bytes(), &decisions); err != nil || len(decisions) != 1 || decisions[0].Status != want {
			t.Fatalf("CSI preview %s: %s (want %s)", action, out.Body, want)
		}
		if action == "restores.createNew" && want == access.Denied && !slices.Contains(decisions[0].Missing, "backups.download") {
			t.Fatalf("CSI preview did not identify missing source data authority: %s", out.Body)
		}
	}
	recovery := propose(source.GetName()+"-recover", source.GetName()+"-new")
	preview(recovery, "restores.createNew", access.Denied)
	post("/restores", recovery, http.StatusForbidden)
	if _, err := store.DB.ExecContext(ctx, `UPDATE server_access_memberships SET grants=?
		WHERE user_id=? AND server_uid=?`, `[{"action":"server.view"},{"action":"backups.view"},{"action":"backups.download"},{"action":"restores.view"},{"action":"restores.createNew"}]`, user, string(source.GetUID())); err != nil {
		t.Fatal(err)
	}
	want := http.StatusCreated
	status := access.Permitted
	if protected {
		want = http.StatusForbidden
		status = access.Unavailable
	}
	preview(recovery, "restores.createNew", status)
	post("/restores", recovery, want)
	if !protected {
		created, err := k.Dynamic.Resource(kube.GVRs["restores"]).Namespace(ns).Get(ctx, recovery.GetName(), metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		pins := created.GetAnnotations()
		if pins[snapshotUIDAnnotation] != string(snapshot.GetUID()) || pins[access.RecoverySourceUID] != string(source.GetUID()) || pins[access.RecoveryBackupUID] != string(backup.GetUID()) || pins["gameplane.local/access-source-generation"] != "4" || pins["gameplane.local/access-template-uid"] != "selected-uid" || pins["gameplane.local/access-template-generation"] != "7" {
			t.Fatalf("CSI pins: %v", pins)
		}
		if value, present := pins["gameplane.local/access-template-revision"]; !present || value != "" {
			t.Fatalf("unpinned revision: %v", pins)
		}
		// A previous restore's bootstrap snapshot must neither prevent a
		// second restore nor replace the source selected by this backup.
		servers := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns)
		old := source.DeepCopy()
		if err := unstructured.SetNestedMap(old.Object, map[string]any{"kind": "VolumeSnapshot", "name": "old-snapshot"}, "spec", "storage", "dataSource"); err != nil {
			t.Fatal(err)
		}
		if _, err := servers.Update(ctx, old, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		again := propose(source.GetName()+"-recover-again", source.GetName()+"-new-again")
		preview(again, "restores.createNew", access.Permitted)
		post("/restores", again, http.StatusCreated)
		// The reviewed Backup still exists. A replacement CSI object must not
		// acquire the permission granted to its predecessor, even with identical labels.
		snapshot.SetUID("other-snapshot")
		if _, err := k.Dynamic.Resource(volumeSnapshotGVR).Namespace(ns).Update(ctx, snapshot, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		replaced := propose(source.GetName()+"-replaced", source.GetName()+"-after-replacement")
		preview(replaced, "restores.createNew", access.Unavailable)
		post("/restores", replaced, http.StatusForbidden)
		if _, err := servers.Update(ctx, source, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	overwrite := propose(source.GetName()+"-overwrite", source.GetName())
	preview(overwrite, "restores.applyExisting", access.Denied)
	post("/restores", overwrite, http.StatusForbidden)
}
