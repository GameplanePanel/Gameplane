package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

func destinationFixture(t *testing.T) *initialContentFixture {
	t.Helper()
	f := newInitialContentFixture(t)
	unstructured.RemoveNestedField(f.src.Object, "spec", "mods")
	unstructured.RemoveNestedField(f.src.Object, "spec", "modpack")
	f.persistSource(t)
	f.grant(t, "schedules:read", "schedules:write", "destinations:read", "destinations:manage")
	prepareRepository(t, f.k, "approved")
	prepareRepository(t, f.k, "other")
	MountRegistryWithRegistry(f.router, f.rt.Registry, fakeSet{p: f.catalog})
	return f
}

func (f *initialContentFixture) destinationRequest(t *testing.T, method, path string, input any, status int, uids ...string) string {
	t.Helper()
	var raw []byte
	if input != nil {
		var err error
		raw, err = json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequestWithContext(auth.WithUser(t.Context(), f.u), method, path, bytes.NewReader(raw))
	for _, uid := range uids {
		req.Header.Add("X-Gameplane-Destination-UID", uid)
	}
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	out := rec.Body.String()
	if rec.Code != status || strings.Contains(out, "server-side") || strings.Contains(out, "s3:bucket/") {
		t.Fatalf("%s %s %v got %d want %d: %s", method, path, uids, rec.Code, status, out)
	}
	return strings.TrimSpace(out)
}

func TestRecoveryReferencesProjectOnlyAuthorizedUIDs(t *testing.T) {
	f := destinationFixture(t)
	const path = "/servers/arena/access/recovery-options?expectedUid=server-uid"
	const refs = path + "&projection=references"
	for _, bad := range []string{"&projection=", "&projection=other", "&projection=references&projection=references"} {
		f.destinationRequest(t, "GET", path+bad, nil, 400)
	}
	if names := f.destinationRequest(t, "GET", path, nil, 200); names != `["approved","other"]` {
		t.Fatal(names)
	}
	var rows []map[string]any
	data := f.destinationRequest(t, "GET", refs, nil, 200)
	if json.Unmarshal([]byte(data), &rows) != nil || len(rows) != 2 || len(rows[0]) != 3 || len(rows[1]) != 2 ||
		rows[0]["name"] != "approved" || rows[0]["uid"] != "uid-approved" || rows[0]["approved"] != true ||
		rows[1]["name"] != "other" || rows[1]["uid"] != "uid-other" {
		t.Fatal(data)
	}
	if _, err := f.rt.Store.DB.ExecContext(t.Context(), "DELETE FROM role_permissions WHERE role_name='inline-manager' AND permission='destinations:manage'"); err != nil {
		t.Fatal(err)
	}
	data = f.destinationRequest(t, "GET", refs, nil, 200)
	if strings.Contains(data, "other") || !strings.Contains(data, "uid-approved") {
		t.Fatal(data)
	}
	if err := blockContentAction(t.Context(), f.rt, f.u.ID, "backups.create"); err != nil {
		t.Fatal(err)
	}
	if rows := f.destinationRequest(t, "GET", refs, nil, 200); rows != "[]" {
		t.Fatal(rows)
	}
}

func policyForDestination(name string) map[string]any {
	return map[string]any{"schedule": "0 2 * * *", "repoRef": map[string]any{"name": name, "key": "repo"}}
}

func TestDestinationSelectionIsBoundOnCreateAndClone(t *testing.T) {
	for _, test := range []string{"create", "clone", "inline", "backup", "schedule", "csi", "recovery-point", "pack", "full-pack"} {
		t.Run(test, func(t *testing.T) {
			f := destinationFixture(t)
			method, path, status := "POST", "/servers", 201
			ns := f.src.GetNamespace()
			obj := fleetObject("GameServer", ns, "copy", "")
			obj.Object["spec"] = map[string]any{"templateRef": map[string]any{"name": "game"}, "backupPolicy": policyForDestination("approved")}
			var body any = obj
			switch test {
			case "clone", "csi":
				_ = unstructured.SetNestedMap(f.src.Object, policyForDestination("approved"), "spec", "backupPolicy")
				f.persistSource(t)
				if test == "clone" {
					preview := f.destinationRequest(t, "GET", "/servers/arena/access/clone?newName=copy", nil, 200)
					if !strings.Contains(preview, `"destinationUid":"uid-approved"`) {
						t.Fatal(preview)
					}
					path, body, status = "/servers/arena:clone", map[string]string{"newName": "copy"}, 200
				} else {
					backup := admissionBackup(t, f.k, f.src, "volume-snapshot")
					path, body = "/restores", destinationRestore(ns, "copy", backup.GetName())
				}
			case "inline":
				desired := f.src.DeepCopy()
				_ = unstructured.SetNestedMap(desired.Object, policyForDestination("approved"), "spec", "backupPolicy")
				method, path, body, status = "PUT", "/servers/arena", desired, 200
			case "backup", "schedule":
				path = "/" + test + "s"
				job := fleetObject("Backup", ns, "nightly", "")
				spec := policyForDestination("approved")
				spec["serverRef"] = map[string]any{"name": "arena"}
				if test == "schedule" {
					job.SetKind("BackupSchedule")
				} else {
					delete(spec, "schedule")
				}
				job.Object["spec"] = spec
				body = job
			case "recovery-point":
				backup := admissionBackup(t, f.k, f.src, "restic-snapshot")
				path, body = "/restores", destinationRestore(ns, "arena", backup.GetName())
			case "pack", "full-pack":
				pack := map[string]any{"provider": "modrinth", "project": "approved", "version": "v1", "backupFirst": true}
				path, body, status = "/servers/arena/modpack", pack, 202
				if test == "full-pack" {
					desired := f.src.DeepCopy()
					_ = unstructured.SetNestedMap(desired.Object, pack, "spec", "modpack")
					method, path, body, status = "PUT", "/servers/arena", desired, 200
				}
				view := f.destinationRequest(t, "GET", "/servers/arena/modpack", nil, 200)
				if !strings.Contains(view, `"backupDestinationUid":"uid-approved"`) {
					t.Fatal(view)
				}
			}
			for _, headers := range [][]string{{""}, {"uid-other"}, {"uid-approved", "uid-approved"}, {"uid-approved, uid-other"}} {
				f.destinationRequest(t, method, path, body, 403, headers...)
			}
			// The name is unchanged but the Secret identity changed after the preview.
			secret := prepareRepository(t, f.k, "approved")
			secret.UID = "replacement"
			if _, err := f.k.Typed.CoreV1().Secrets(ns).Update(t.Context(), secret, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			f.destinationRequest(t, method, path, body, 403, "uid-approved")
			f.destinationRequest(t, method, path, body, status, "replacement")
		})
	}
}

func destinationRestore(ns, server, backup string) *unstructured.Unstructured {
	job := fleetObject("Restore", ns, "restore", "")
	job.Object["spec"] = map[string]any{"serverRef": map[string]any{"name": server}, "backupRef": map[string]any{"name": backup}}
	return job
}

func TestUnrelatedDestinationHeadersCannotApproveHiddenOrUnchangedReferences(t *testing.T) {
	f := destinationFixture(t)
	const uid = "uid-approved"
	ns := f.src.GetNamespace()
	job := fleetObject("Backup", ns, "snapshot", "")
	job.Object["spec"] = map[string]any{"serverRef": map[string]any{"name": "arena"}, "strategy": "volume-snapshot"}
	f.destinationRequest(t, "POST", "/backups", job, 403, uid)
	f.destinationRequest(t, "POST", "/servers/arena:clone", map[string]string{"newName": "copy"}, 403, uid)
	pack := map[string]any{"provider": "modrinth", "project": "approved", "version": "v1"}
	f.destinationRequest(t, "POST", "/servers/arena/modpack", pack, 403, uid)
	_ = unstructured.SetNestedMap(f.src.Object, policyForDestination("approved"), "spec", "backupPolicy")
	f.src.SetAnnotations(map[string]string{access.RecoveryDestinationUID: uid})
	f.persistSource(t)
	f.destinationRequest(t, "PUT", "/servers/arena", f.src, 403, uid)
	_ = unstructured.SetNestedField(f.src.Object, true, "spec", "backupPolicy", "suspend")
	f.destinationRequest(t, "PUT", "/servers/arena", f.src, 403, uid)
	schedule := fleetObject("BackupSchedule", ns, "nightly", "nightly-uid")
	schedule.SetResourceVersion("47")
	schedule.SetAnnotations(map[string]string{access.RecoveryDestinationUID: uid, access.RecoveryServerUID: "server-uid"})
	spec := policyForDestination("approved")
	spec["serverRef"] = map[string]any{"name": "arena"}
	schedule.Object["spec"] = spec
	schedules := f.k.Dynamic.Resource(kube.GVRs["schedules"]).Namespace(ns)
	if _, err := schedules.Create(t.Context(), schedule, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	const item = "/schedules/nightly"
	spec["suspend"] = true
	f.destinationRequest(t, "PUT", item, schedule, 403, uid)
	delete(spec, "suspend")
	spec["schedule"] = "0 4 * * *"
	f.destinationRequest(t, "PUT", item, schedule, 403, "uid-other")
	f.destinationRequest(t, "PUT", item, schedule, 200, uid)
}

func TestProjectedScheduleIdentifiesNoncontrollerServerOwner(t *testing.T) {
	f := destinationFixture(t)
	ns := f.src.GetNamespace()
	job := fleetObject("BackupSchedule", ns, "generated", "schedule-uid")
	job.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: gameServerAPIVersion, Kind: "GameServer", Name: "arena", UID: "server-uid"}})
	job.SetAnnotations(map[string]string{access.RecoveryServerUID: "server-uid", access.RecoveryDestinationUID: "uid-approved"})
	spec := policyForDestination("approved")
	spec["serverRef"] = map[string]any{"name": "arena"}
	job.Object["spec"] = spec
	if _, err := f.k.Dynamic.Resource(kube.GVRs["schedules"]).Namespace(ns).Create(t.Context(), job, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	data := f.destinationRequest(t, "GET", "/schedules/generated", nil, 200)
	if !strings.Contains(data, `"serverManaged":true`) || !strings.Contains(data, `"accessTarget":{"name":"arena","uid":"server-uid"}`) ||
		strings.Contains(data, "approved") || strings.Contains(data, "repoRef") {
		t.Fatal(data)
	}
}

func TestPackRemovalDestinationChecksTheSelectedUIDAndAction(t *testing.T) {
	f := destinationFixture(t)
	pack := map[string]any{"provider": "modrinth", "project": "approved", "version": "v1"}
	_ = unstructured.SetNestedMap(f.src.Object, pack, "spec", "modpack")
	_ = unstructured.SetNestedMap(f.src.Object, pack, "status", "modpack", "applied")
	f.persistSource(t)
	const path = "/servers/arena/modpack"
	const change = path + "?backupFirst=true"
	f.destinationRequest(t, http.MethodDelete, path, nil, 403, "uid-approved")
	f.destinationRequest(t, http.MethodDelete, change+"&backupFirst=false", nil, 400, "uid-approved")
	f.destinationRequest(t, http.MethodDelete, change, nil, 403, "uid-other")
	f.destinationRequest(t, http.MethodDelete, change, nil, 202, "uid-approved")
	current, err := f.k.GetServer(t.Context(), f.src.GetNamespace(), "arena")
	if err != nil || current.GetAnnotations()[packDestinationUID] != "uid-approved" {
		t.Fatal("missing approved destination", err)
	}
}

func TestBackupDestinationUIDRequiresBackupAuthority(t *testing.T) {
	f := destinationFixture(t)
	if _, err := f.rt.Store.DB.ExecContext(t.Context(), "DELETE FROM role_permissions WHERE role_name='inline-manager' AND permission='backups:write'"); err != nil {
		t.Fatal(err)
	}
	_ = unstructured.SetNestedMap(f.src.Object, policyForDestination("approved"), "spec", "backupPolicy")
	f.persistSource(t)
	for _, path := range []string{"/servers/arena/modpack", "/servers/arena/access/clone?newName=copy"} {
		data := f.destinationRequest(t, http.MethodGet, path, nil, 200)
		if strings.Contains(data, "uid-approved") || strings.Contains(data, `"permitted":true`) {
			t.Fatal(data)
		}
	}
}

func TestMixedPolicyAndPackPreconditionsMustAgree(t *testing.T) {
	f := destinationFixture(t)
	next := f.src.DeepCopy()
	_ = unstructured.SetNestedMap(next.Object, map[string]any{"provider": "modrinth", "project": "approved", "version": "v1", "backupFirst": true}, "spec", "modpack")
	_ = unstructured.SetNestedMap(next.Object, policyForDestination("other"), "spec", "backupPolicy")
	f.destinationRequest(t, http.MethodPut, "/servers/arena", next, 403, "uid-approved")
	f.destinationRequest(t, http.MethodPut, "/servers/arena", next, 403, "uid-other")
	_ = unstructured.SetNestedMap(next.Object, policyForDestination("approved"), "spec", "backupPolicy")
	f.destinationRequest(t, http.MethodPut, "/servers/arena", next, 200, "uid-approved")
}

func TestSnapshotSchedulingAndRecoveryWithoutARepository(t *testing.T) {
	f := destinationFixture(t)
	ns := f.src.GetNamespace()
	for _, name := range []string{"approved", "other"} {
		if err := f.k.Typed.CoreV1().Secrets(ns).Delete(t.Context(), name, metav1.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	schedule := fleetObject("BackupSchedule", ns, "snapshots", "")
	schedule.Object["spec"] = map[string]any{"schedule": "0 2 * * *", "serverRef": map[string]any{"name": "arena"}, "strategy": "volume-snapshot"}
	f.destinationRequest(t, http.MethodPost, "/schedules", schedule, 403, "uid-approved")
	f.destinationRequest(t, http.MethodPost, "/schedules", schedule, 201)
	backup := admissionBackup(t, f.k, f.src, "volume-snapshot")
	clone := destinationRestore(ns, "copy", backup.GetName())
	f.destinationRequest(t, http.MethodPost, "/restores", clone, 403, "uid-approved")
	f.destinationRequest(t, http.MethodPost, "/restores", clone, 201)
	for kind, name := range map[string]string{"schedules": "snapshots", "restores": "restore"} {
		job, err := f.k.Dynamic.Resource(kube.GVRs[kind]).Namespace(ns).Get(t.Context(), name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if _, present := job.GetAnnotations()[access.RecoveryDestinationUID]; present {
			t.Fatal("snapshot was assigned a repository")
		}
	}
}

func TestPackStatusWithholdsDestinationAfterBackupViewBlock(t *testing.T) {
	f := destinationFixture(t)
	if err := blockContentAction(t.Context(), f.rt, f.u.ID, "backups.view"); err != nil {
		t.Fatal(err)
	}
	view := f.destinationRequest(t, http.MethodGet, "/servers/arena/modpack", nil, 200)
	if strings.Contains(view, "approved") || strings.Contains(view, "backupDestination") ||
		!strings.Contains(view, `"backupAvailable":false`) {
		t.Fatal(view)
	}
}

func TestScopedPackBackupOffersOnlyApprovedDestination(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		blocks   []string
		allowed  bool
	}{
		{"install", nil, true},
		{"remove", []string{"content.packReplace"}, true},
		{"backup", []string{"backups.create"}, false},
		{"restart", []string{"power.restart"}, false},
		{"install-blocked", []string{"content.packInstall"}, false},
		{"remove-blocked", []string{"content.packReplace", "content.packRemove"}, false},
		{"replaced", nil, false},
		{"unavailable", nil, false},
		{"during-response", nil, false},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			f := destinationFixture(t)
			ctx := t.Context()
			for _, action := range append([]string{"logs.history"}, tc.blocks...) {
				if err := blockContentAction(ctx, f.rt, f.u.ID, action); err != nil {
					t.Fatal(err)
				}
			}
			// No fleet repository management. The second repository is a
			// usable default but must never replace the explicit selection.
			if _, err := f.rt.Store.DB.ExecContext(ctx, "DELETE FROM role_permissions WHERE role_name='inline-manager' AND permission LIKE 'destinations:%'"); err != nil {
				t.Fatal(err)
			}
			_ = unstructured.SetNestedMap(f.src.Object, policyForDestination("approved"), "spec", "backupPolicy")
			_ = unstructured.SetNestedField(f.src.Object, "uid-approved", "metadata", "annotations", access.RecoveryDestinationUID)
			_ = unstructured.SetNestedMap(f.src.Object, map[string]any{"backupName": "hidden-history", "message": "sensitive details"}, "status", "modpack")
			if strings.HasPrefix(tc.scenario, "remove") {
				pack := map[string]any{"provider": "modrinth", "project": "installed", "version": "v1"}
				_ = unstructured.SetNestedMap(f.src.Object, pack, "spec", "modpack")
				_ = unstructured.SetNestedMap(f.src.Object, pack, "status", "modpack", "applied")
			}
			f.persistSource(t)
			repo := prepareRepository(t, f.k, "approved")
			status := 200
			switch tc.scenario {
			case "replaced", "during-response":
				if tc.scenario == "during-response" {
					status = 403
				}
				calls := 0
				f.k.Typed.(*fake.Clientset).PrependReactor("get", "secrets", func(a ktesting.Action) (bool, runtime.Object, error) {
					if a.(ktesting.GetAction).GetName() != "approved" {
						return false, nil, nil
					}
					calls++
					if calls > 1 || tc.scenario == "replaced" {
						repo.UID = "replacement"
					}
					return true, repo.DeepCopy(), nil
				})
			case "unavailable":
				if err := f.k.Typed.CoreV1().Secrets(f.src.GetNamespace()).Delete(ctx, "approved", metav1.DeleteOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			body := f.destinationRequest(t, "GET", "/servers/arena/modpack", nil, status)
			for _, hidden := range []string{"other", "replacement", "hidden-history", "sensitive details"} {
				if strings.Contains(body, hidden) {
					t.Fatalf("exposed protected data %s", body)
				}
			}
			if status != 200 {
				return
			}
			var got modpackView
			if json.Unmarshal([]byte(body), &got) != nil || got.BackupAvailable != tc.allowed ||
				tc.allowed && (got.BackupDestination != "approved" || got.BackupDestinationUID != "uid-approved") ||
				!tc.allowed && strings.Contains(body, "backupDestination") {
				t.Fatalf("unexpected scoped pack response %s", body)
			}
		})
	}
}
