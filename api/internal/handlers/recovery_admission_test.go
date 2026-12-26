package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

// Register a bound snapshot whose controller is the exact approved Backup.
func seedAdmissionSnapshot(t *testing.T, k *kube.Client, backup *unstructured.Unstructured) *unstructured.Unstructured {
	t.Helper()
	snapshot, _ := snapshotSourceObjects()
	snapshot.SetNamespace(backup.GetNamespace())
	snapshot.SetName(backup.GetName() + "-capture")
	snapshot.SetUID(backup.GetUID() + "-snapshot")
	owners := snapshot.GetOwnerReferences()
	owners[0].Name, owners[0].UID = backup.GetName(), backup.GetUID()
	snapshot.SetOwnerReferences(owners)
	const content = "bound-content"
	if err := unstructured.SetNestedField(snapshot.Object, content, "status", "boundVolumeSnapshotContentName"); err != nil {
		t.Fatal(err)
	}
	if err := unstructured.SetNestedField(backup.Object, content, "status", "volumeSnapshotContentName"); err != nil {
		t.Fatal(err)
	}
	if err := unstructured.SetNestedField(backup.Object, snapshot.GetName(), "status", "snapshotID"); err != nil {
		t.Fatal(err)
	}
	ann := backup.GetAnnotations()
	ann["backup.gameplane.local/snapshot-identity"] = `{"uid":"` + string(snapshot.GetUID()) + `"}`
	backup.SetAnnotations(ann)
	if _, err := k.Dynamic.Resource(volumeSnapshotGVR).Namespace(snapshot.GetNamespace()).Create(t.Context(), snapshot, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func admissionBackup(t *testing.T, k *kube.Client, gs *unstructured.Unstructured, strategy string) *unstructured.Unstructured {
	t.Helper()
	backup := newBackupFixture("saved", "Succeeded", strategy)
	backup.SetNamespace(gs.GetNamespace())
	backup.SetUID("backup-id")
	backup.SetAnnotations(map[string]string{access.RecoveryServerUID: string(gs.GetUID())})
	if err := unstructured.SetNestedField(backup.Object, gs.GetName(), "spec", "serverRef", "name"); err != nil {
		t.Fatal(err)
	}
	if strategy == "volume-snapshot" {
		seedAdmissionSnapshot(t, k, backup)
	}
	if _, err := k.Dynamic.Resource(kube.GVRs["backups"]).Namespace(gs.GetNamespace()).Create(t.Context(), backup, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	return backup
}

func TestCSIUsesAuthenticatedCreatorAndChecksCopiedReferences(t *testing.T) {
	rt, user, k, gs := inlineTestPlacement(t, "servers:read", "servers:write", "templates:read", "backups:read", "backups:restore", "backups:write", "schedules:read", "schedules:write", "destinations:read", "destinations:manage")
	prepareRepository(t, k, "approved")
	user.Username = "inline-actor"
	ns := gs.GetNamespace()
	ctx := t.Context()
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	MountResources(r, rt.Registry, rt.Store)
	MountServerSettings(r, rt.Registry, nil)
	backup := admissionBackup(t, k, gs, "volume-snapshot")
	for _, kind := range []string{"Secret", "ConfigMap"} {
		for _, name := range []string{"good", "good-tunnel", "stale", "approved", "gameplane-sftp-service-token", "arena-agent-tls"} {
			ref := ownedServerInput(kind, name, gs)
			if name == "stale" {
				owners := ref.GetOwnerReferences()
				owners[0].UID = "previous-server"
				ref.SetOwnerReferences(owners)
			}
			gvr := schema.GroupVersionResource{Version: "v1", Resource: strings.ToLower(kind) + "s"}
			if _, err := k.Dynamic.Resource(gvr).Namespace(ns).Create(ctx, ref, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tc := range []struct {
		label, secret, config, tunnel string
		allow                         bool
	}{
		{"live", "good", "good", "good-tunnel", true},
		{"stale-secret", "stale", "good", "good-tunnel", false},
		{"stale-config", "good", "stale", "good-tunnel", false},
		{"stale-tunnel", "good", "good", "stale", false},
		{"repo-env", "approved", "good", "good-tunnel", false},
		{"repo-tunnel", "good", "good", "approved", false},
		{"dual-link", "good", "good", "good", false},
		{"agent-env", "arena-agent-tls", "good", "good-tunnel", false},
		{"sftp-tunnel", "good", "good", "gameplane-sftp-service-token", false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			src := gs.DeepCopy()
			src.SetAnnotations(map[string]string{ownerIDAnnotation: "955", access.RecoveryDestinationUID: "forged-source-pin"})
			spec := src.Object["spec"].(map[string]any)
			spec["capture"] = map[string]any{"enabled": true, "nodeDiagnostic": true}
			spec["backupPolicy"] = map[string]any{"schedule": "0 2 * * *", "repoRef": map[string]any{"name": "approved", "key": "repo"}}
			spec["env"] = []any{
				map[string]any{"name": "SECRET", "valueFrom": map[string]any{"secretKeyRef": map[string]any{"name": tc.secret, "key": "a"}}},
				map[string]any{"name": "CONFIG", "valueFrom": map[string]any{"configMapKeyRef": map[string]any{"name": tc.config, "key": "b"}}},
			}
			spec["networking"] = map[string]any{"tunnel": map[string]any{"credentialsSecretRef": map[string]any{"name": tc.tunnel}}}
			if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Update(ctx, src, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			hint := recoveryHintRow(ctx, t, mountedFleet(rt), user, "/fleet/backups?cluster=local&namespace="+ns)
			if hint["canRestore"] != tc.allow {
				t.Fatalf("source hint differs from preview expectations: %v", hint)
			}
			job := fleetObject("Restore", ns, "recover-"+tc.label, "")
			job.SetAnnotations(map[string]string{"gameplane.local/access-creator-id": "777", "gameplane.local/access-creator-name": "forged", ownerIDAnnotation: "777"})
			job.Object["spec"] = map[string]any{"serverRef": map[string]any{"name": "copy-" + tc.label}, "backupRef": map[string]any{"name": backup.GetName()}}
			preview := previewRequest{Action: "restores.createNew", Operation: recoveryOp("POST", "/restores"), Resource: &previewResource{Name: backup.GetName(), UID: string(backup.GetUID())}, Value: job.Object}
			rec := doWithUserContext(ctx, t, r, http.MethodPost, "/servers/arena/access/preview", map[string]any{"requests": []previewRequest{preview}}, user)
			var decisions []access.Decision
			if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &decisions) != nil || len(decisions) != 1 || (decisions[0].Status == access.Permitted) != tc.allow {
				t.Fatalf("preview status %d %s", rec.Code, rec.Body)
			}
			rec = doWithUserContext(ctx, t, r, http.MethodPost, "/restores", job, user)
			if !tc.allow {
				if rec.Code != 403 {
					t.Fatalf("unauthorized CSI response %d %s", rec.Code, rec.Body)
				}
				return
			}
			if rec.Code != 201 || bytes.Contains(rec.Body.Bytes(), []byte("access-")) {
				t.Fatalf("CSI response %d %s", rec.Code, rec.Body)
			}
			saved, err := k.Dynamic.Resource(kube.GVRs["restores"]).Namespace(ns).Get(ctx, job.GetName(), metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			ann := saved.GetAnnotations()
			if ann[snapshotUIDAnnotation] != string(backup.GetUID())+"-snapshot" || ann[access.RecoveryDestinationUID] != "uid-approved" || ann["gameplane.local/access-creator-id"] != strconv.FormatInt(user.ID, 10) || ann["gameplane.local/access-creator-name"] != user.Username || ann[ownerIDAnnotation] != "" {
				t.Fatalf("unexpected restore pins %v", ann)
			}
			saved.SetUID("restore-id")
			op := recoveryOp("GET", "/fleet/restores")
			if _, ok := projectRecoveryRow(ctx, rt, user.ID, "local", ns, "restores", saved, op, nil); ok {
				t.Fatal("unauthenticated context exposed a restore by actor ID alone")
			}
			viewer := auth.WithUser(ctx, user)
			row, ok := projectRecoveryRow(viewer, rt, user.ID, "local", ns, "restores", saved, op, nil)
			if !ok || strAt(row, "accessTarget", "uid") != string(gs.GetUID()) || strAt(row, "spec", "serverRef", "name") != "" || len(row.GetAnnotations()) != 0 {
				t.Fatalf("unsafe CSI source projection %v %v", ok, row)
			}
			ann[access.RecoveryBackupUID] = "replaced-backup"
			saved.SetAnnotations(ann)
			if _, ok := projectRecoveryRow(viewer, rt, user.ID, "local", ns, "restores", saved, op, nil); ok {
				t.Fatal("CSI projection followed a replaced backup")
			}
		})
	}
}

func TestResticRecoveryPointUsesOnlyCurrentTargetDestination(t *testing.T) {
	rt, user, k, source := inlineTestPlacement(t, "servers:read", "servers:write", "backups:read", "backups:restore")
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	MountResources(r, rt.Registry, rt.Store)
	ctx, ns := t.Context(), source.GetNamespace()
	backup := admissionBackup(t, k, source, "restic-snapshot")
	servers := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns)
	target := source.DeepCopy()
	target.SetName("production")
	target.SetUID("target-uid")
	if _, err := servers.Create(ctx, target, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	check := func(name, expected string) {
		t.Helper()
		job := fleetObject("Restore", ns, name, "")
		job.SetAnnotations(map[string]string{"gameplane.local/access-creator-id": "777", "gameplane.local/access-creator-name": "forged", "gameplane.local/access-recovery-point-name": "forged", "gameplane.local/access-recovery-point-uid": "forged"})
		job.Object["spec"] = map[string]any{"serverRef": map[string]any{"name": target.GetName()}, "backupRef": map[string]any{"name": backup.GetName()}}
		rec := doWithUserContext(ctx, t, r, http.MethodPost, "/restores", job, user)
		if rec.Code != http.StatusCreated || bytes.Contains(rec.Body.Bytes(), []byte("access-")) {
			t.Fatalf("restore response %d %s", rec.Code, rec.Body)
		}
		saved, err := k.Dynamic.Resource(kube.GVRs["restores"]).Namespace(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		ann := saved.GetAnnotations()
		got, hasName := ann["gameplane.local/access-recovery-point-name"]
		uid, hasUID := ann["gameplane.local/access-recovery-point-uid"]
		wantUID := ""
		if expected != "" {
			wantUID = "uid-" + expected
		}
		if !hasName || !hasUID || got != expected || uid != wantUID || ann["gameplane.local/access-creator-id"] != "" || ann["gameplane.local/access-creator-name"] != "" || ann[access.RecoveryServerUID] != "target-uid" || ann[access.RecoverySourceUID] != string(source.GetUID()) {
			t.Fatalf("pins %v, want target repository %q", ann, expected)
		}
	}
	check("absent", "")
	secrets := k.Typed.CoreV1().Secrets(ns)
	for name, url := range map[string]string{"aaa": "sftp:example.invalid:repo", "zzz": "s3:bucket/second", "bbb": "s3:bucket/first"} {
		secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, UID: types.UID("uid-" + name), Labels: map[string]string{destinationLabel: "true"}}, Data: map[string][]byte{"repo": []byte(url), "password": []byte("not-returned")}}
		if _, err := secrets.Create(ctx, secret, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	check("default", "bbb")
	if err := unstructured.SetNestedField(target.Object, "zzz", "spec", "backupPolicy", "repoRef", "name"); err != nil {
		t.Fatal(err)
	}
	target.SetAnnotations(map[string]string{access.RecoveryDestinationUID: "uid-zzz"})
	if _, err := servers.Update(ctx, target, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	check("policy", "zzz")
	target.SetAnnotations(map[string]string{access.RecoveryDestinationUID: "stale"})
	if _, err := servers.Update(ctx, target, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	check("stale", "")
}
