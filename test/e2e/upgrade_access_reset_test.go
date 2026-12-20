//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Rehearse the documented manual cutover against the published release's
// actual SQLite PVC. Helm keeps the API down while the new CLI inspects and
// activates the policy under the API service account. Running games stay up.
func rehearseUpgradeAccessReset(t *testing.T, upgradeArgs []string, apiImage, admin, password, server string) string {
	t.Helper()
	ctx := t.Context()
	const ns = "gameplane-system"
	if out, err := envInstance.Kubectl(ctx, "-n", ns, "scale", "deployment/gameplane-api", "--replicas=0"); err != nil {
		t.Fatalf("drain published API: %v %s", err, out)
	}
	args := append([]string{}, upgradeArgs...)
	args = append(args, "--set", "api.accessMaintenance=true")
	if out, err := exec.CommandContext(ctx, "helm", args...).CombinedOutput(); err != nil {
		t.Fatalf("fence the API for cutover: %v %s", err, out)
	} else if !bytes.Contains(out, []byte("The API is held at zero replicas")) {
		t.Fatal("maintenance release did not print instructions for reopening the API")
	}
	dep, err := envInstance.K8s.AppsV1().Deployments(ns).Get(ctx, "gameplane-api", metav1.GetOptions{})
	if err != nil || dep.Spec.Replicas == nil || *dep.Spec.Replicas != 0 {
		t.Fatalf("API fence missing: %v", err)
	}
	if dep.Annotations["gameplane.local/access-reset-protocol"] != "pending" {
		t.Fatal("maintenance advertised an activated API")
	}
	migrationDryRun(ctx, t, upgradeArgs, "reopen before activation", "api.accessResetCheckpoint")
	migrationDryRun(ctx, t, append(upgradeArgs, "--set-string", "api.accessResetCheckpoint=fresh"),
		"reopen a fenced database as a new installation", "api.accessResetCheckpoint")
	pods := envInstance.K8s.CoreV1().Pods(ns)
	envInstance.Eventually(t, time.Minute, func() (bool, string) {
		list, err := pods.List(ctx, metav1.ListOptions{LabelSelector: "app.kubernetes.io/name=gameplane-api"})
		return err == nil && len(list.Items) == 0, "waiting for all previous API processes to exit"
	})
	const name = "upgrade-access-maintenance"
	template := dep.Spec.Template.Spec
	container := template.Containers[0]
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}, Spec: corev1.PodSpec{
		ServiceAccountName: template.ServiceAccountName, SecurityContext: template.SecurityContext,
		RestartPolicy: corev1.RestartPolicyNever, Volumes: []corev1.Volume{{Name: "data", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "gameplane-api-data"}}}, {Name: "scratch", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}}},
		Containers: []corev1.Container{{Name: "maintenance", Image: "python:3.12-alpine", Command: []string{"python3", "-c", "import time; time.sleep(1800)"}, SecurityContext: container.SecurityContext,
			Env:          []corev1.EnvVar{{Name: "GAMEPLANE_CREDENTIALS_NAMESPACE", Value: credentialsNS}, {Name: "TMPDIR", Value: "/work"}},
			VolumeMounts: []corev1.VolumeMount{{Name: "data", MountPath: "/data"}, {Name: "scratch", MountPath: "/work"}}}},
	}}
	if _, err := pods.Create(ctx, pod, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pods.Delete(ctx, name, metav1.DeleteOptions{}) }()
	if out, err := envInstance.Kubectl(ctx, "wait", "--for=condition=Ready", "pod/"+name, "-n", ns, "--timeout=180s"); err != nil {
		t.Fatalf("maintenance pod: %v %s", err, out)
	}
	// The caller supplies the local build or the verified published digest.
	// The stripped API image has no shell, cp, SQLite client or tar.
	id, err := exec.CommandContext(ctx, "docker", "create", "--pull=never", apiImage).Output()
	if err != nil {
		t.Fatalf("open candidate API image %s: %v", apiImage, err)
	}
	imageContainer := strings.TrimSpace(string(id))
	defer func() { _ = exec.CommandContext(ctx, "docker", "rm", imageContainer).Run() }()
	local := filepath.Join(t.TempDir(), "api")
	if out, err := exec.CommandContext(ctx, "docker", "cp", imageContainer+":/api", local).CombinedOutput(); err != nil {
		t.Fatalf("extract candidate API: %v %s", err, out)
	}
	if out, err := envInstance.Kubectl(ctx, "cp", local, ns+"/"+name+":/work/api"); err != nil {
		t.Fatalf("copy candidate CLI: %v %s", err, out)
	}
	execute := func(input string, cmd ...string) ([]byte, string, error) {
		t.Helper()
		args := []string{"--context", envInstance.Context, "exec", "-i", "-n", ns, name, "--"}
		c := exec.CommandContext(ctx, "kubectl", append(args, cmd...)...)
		c.Stdin = strings.NewReader(input)
		var diagnostic bytes.Buffer
		c.Stderr = &diagnostic
		out, err := c.Output()
		return out, diagnostic.String(), err
	}
	run := func(input string, cmd ...string) []byte {
		t.Helper()
		out, diagnostic, err := execute(input, cmd...)
		if err != nil {
			t.Fatalf("maintenance %s: %v %s", cmd[0], err, diagnostic)
		}
		return out
	}
	sha := strings.TrimSpace(string(run("", "python3", "-c", `import hashlib, os, sqlite3
os.chmod("/work/api",0o700)
with sqlite3.connect("file:/data/gameplane.db?mode=ro", uri=True) as src, sqlite3.connect("/work/recovery.db") as dst:
    src.backup(dst)
    assert dst.execute("PRAGMA integrity_check").fetchone()[0] == "ok"
with open("/work/recovery.db","rb") as backup: print(hashlib.file_digest(backup,"sha256").hexdigest())`)))
	command := func(op string, extra ...string) []string {
		return append([]string{"/work/api", "access-reset", op, "--local-admin", admin, "--db-dsn=file:/data/gameplane.db", "--namespace=" + ns}, extra...)
	}
	cli := func(op string, extra ...string) []byte {
		t.Helper()
		return run(password+"\n", command(op, extra...)...)
	}
	var report struct {
		Digest, AuditHash string
		AuditID           int64
		Scopes            []struct{ Servers []struct{ Name, UID string } }
	}
	if err := json.Unmarshal(cli("dry-run"), &report); err != nil {
		t.Fatal(err)
	}
	known := false
	for _, s := range report.Scopes {
		for _, item := range s.Servers {
			known = known || item.Name == server && item.UID != ""
		}
	}
	if !known || len(sha) != 64 || len(report.Digest) != 64 {
		t.Fatal("fenced dry run did not identify the live workload and backup")
	}
	head := run("", "python3", "-c", `import sqlite3,json
with sqlite3.connect("file:/work/recovery.db?mode=ro",uri=True) as db:
    row=db.execute("SELECT id,COALESCE(hash,'') FROM audit_events ORDER BY id DESC LIMIT 1").fetchone()
    assert row and row[0] > 0 and len(bytes.fromhex(row[1])) == 32
    anchor=json.loads(db.execute("SELECT value FROM config WHERE key='audit.head'").fetchone()[0])
    assert (anchor["lastID"],anchor["hash"]) == row
    print(json.dumps({"auditId":row[0],"auditHash":row[1]}))`)
	var audit struct {
		AuditID   int64
		AuditHash string
	}
	if err := json.Unmarshal(head, &audit); err != nil || audit.AuditID != report.AuditID || audit.AuditHash != report.AuditHash {
		t.Fatalf("independent backup audit head differs: %v", err)
	}
	fence, err := json.Marshal(map[string]any{"window": "ci-published-upgrade", "writersIsolated": true, "oldReadersDrained": true, "digest": report.Digest, "auditId": audit.AuditID, "auditHash": audit.AuditHash, "backupSha256": sha})
	if err != nil {
		t.Fatal(err)
	}
	run(string(fence), "python3", "-c", `import sys,pathlib; pathlib.Path("/work/fence.json").write_bytes(sys.stdin.buffer.read())`)
	run("", "python3", "-c", `import json,pathlib
fence=json.loads(pathlib.Path("/work/fence.json").read_text())
fence.update(auditId=0,auditHash="")
pathlib.Path("/work/no-audit.json").write_text(json.dumps(fence))`)
	if out, diagnostic, err := execute(password+"\n", command("activate", "--fence-file=/work/no-audit.json", "--backup-file=/work/recovery.db")...); err == nil || len(out) != 0 || !strings.Contains(diagnostic, "independent audit evidence") {
		t.Fatal("activation with an empty audit position must fail before migration")
	}
	run("", "python3", "-c", `import sqlite3
with sqlite3.connect("file:/data/gameplane.db?mode=ro",uri=True) as db:
    assert not db.execute("SELECT 1 FROM sqlite_master WHERE name='access_reset_state'").fetchone()
    assert not db.execute("SELECT 1 FROM audit_events WHERE method='ACTIVATE'").fetchone()`)
	for _, want := range []bool{true, false} {
		var result struct{ Activated, Active bool }
		if err := json.Unmarshal(cli("activate", "--fence-file=/work/fence.json", "--backup-file=/work/recovery.db"), &result); err != nil || !result.Active || result.Activated != want {
			t.Fatalf("activation/retry result %+v: %v", result, err)
		}
	}
	raw := cli("checkpoint")
	var checkpoint struct {
		Version int
		Policy  string
	}
	if err := json.Unmarshal(raw, &checkpoint); err != nil || checkpoint.Version != 2 || len(checkpoint.Policy) != 64 {
		t.Fatalf("read activated policy checkpoint: %v", err)
	}
	// Compare the CLI result to the retained fence and the committed row,
	// independently of the code shared by checkpoint and verify-recovery.
	run(string(raw), "python3", "-c", `import json,pathlib,sqlite3,sys
checkpoint=json.load(sys.stdin)
assert set(checkpoint) == {"version","boundary","policy","auditId","auditHash"}
fence=json.loads(pathlib.Path("/work/fence.json").read_text())
assert json.loads(checkpoint["boundary"]) == fence
assert len(bytes.fromhex(checkpoint["policy"])) == 32
with sqlite3.connect("file:/data/gameplane.db?mode=ro",uri=True) as db:
    row=db.execute("SELECT id,hash,method,path,status FROM audit_events ORDER BY id DESC LIMIT 1").fetchone()
    assert row == (checkpoint["auditId"],checkpoint["auditHash"],"ACTIVATE","/access/reset",200)
    assert row[0] > fence["auditId"] and len(bytes.fromhex(row[1])) == 32
    assert db.execute("SELECT COUNT(*) FROM audit_events WHERE method='ACTIVATE' AND id>?",(fence["auditId"],)).fetchone() == (1,)
pathlib.Path("/work/checkpoint.json").write_text(json.dumps(checkpoint))
del checkpoint["version"]
pathlib.Path("/work/legacy.json").write_text(json.dumps(checkpoint))`)
	out, diagnostic, err := execute(password+"\n", command("verify-recovery", "--checkpoint-file=/work/legacy.json")...)
	if err == nil || len(out) != 0 || !strings.Contains(diagnostic, "unsupported recovery checkpoint version") ||
		!strings.Contains(diagnostic, "trusted live installation") {
		t.Fatal("recovery must refuse an unversioned checkpoint with a refresh instruction")
	}
	if verified := cli("verify-recovery", "--checkpoint-file=/work/checkpoint.json"); !bytes.Equal(verified, raw) {
		t.Fatal("the independently saved checkpoint does not match the post-activation database and workload inventory")
	}
	t.Logf("Verified the published release backup, fenced dry run, activation, idempotent retry and checkpoint for %s", server)
	return checkpoint.Policy
}
