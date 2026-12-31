//go:build e2e

package e2e

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func fenceUpgradeAPI(t *testing.T, upgradeArgs []string) corev1.PodSpec {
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
	} else if !bytes.Contains(out, []byte("The API is held at zero replicas")) ||
		!bytes.Contains(out, []byte("For an already activated database, skip activation")) ||
		!bytes.Contains(out, []byte("api.accessResetCheckpoint")) {
		t.Fatal("maintenance notes must distinguish first cutover from reopening an active database")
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
	return dep.Spec.Template.Spec
}

type upgradeRun func(string, ...string) []byte

type accessMaintenance struct {
	run      upgradeRun
	execute  func(string, ...string) ([]byte, string, error)
	close    func()
	postgres bool
}

func (m *accessMaintenance) publishJSON(t *testing.T, dest string, raw []byte) {
	t.Helper()
	if err := publishMaintenanceJSON(m.run, dest, raw); err != nil {
		t.Fatal(err)
	}
}

// A successful kubectl exec can still deliver a short stdin. Read back the
// staged bytes in the pod before replacing the last verified input. Only a
// content mismatch retries the transfer, never the command consuming it.
func publishMaintenanceJSON(run upgradeRun, dest string, raw []byte) error {
	if path.Dir(dest) != "/work" || path.Clean(dest) != dest || path.Ext(dest) != ".json" || !json.Valid(raw) {
		return errors.New("invalid maintenance JSON input or destination")
	}
	// The external PostgreSQL drill uses its database image instead of Python.
	const stage = `umask 077
test ! -d "$1"
staged=$(mktemp /work/.input.XXXXXXXX)
trap 'rm -f "$staged"' EXIT
cat > "$staged"
sum=$(sha256sum "$staged")
if [ "${sum%% *}" != "$2" ]; then
    echo mismatch
else
    mv -f "$staged" "$1"
    echo published
fi`
	input := string(raw)
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	for range 3 {
		switch string(run(input, "sh", "-ec", stage, "sh", dest, digest)) {
		case "published\n":
			return nil
		case "mismatch\n":
			continue
		default:
			return errors.New("maintenance JSON publication was not confirmed")
		}
	}
	return errors.New("maintenance JSON transfer failed verification after three attempts")
}

// Run the new CLI with the fenced API's service account, database and
// namespace settings. Use a private scratch volume for the backup and inputs.
func startAccessMaintenance(t *testing.T, template corev1.PodSpec, apiImage string) *accessMaintenance {
	t.Helper()
	return startAccessMaintenanceIn(t, "gameplane-system", template, apiImage)
}

func startAccessMaintenanceIn(t *testing.T, ns string, template corev1.PodSpec, apiImage string) *accessMaintenance {
	t.Helper()
	ctx := t.Context()
	pods := envInstance.K8s.CoreV1().Pods(ns)
	container := template.Containers[0]
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{GenerateName: "access-maintenance-", Namespace: ns}, Spec: corev1.PodSpec{
		ServiceAccountName: template.ServiceAccountName, SecurityContext: template.SecurityContext,
		AutomountServiceAccountToken: template.AutomountServiceAccountToken,
		RestartPolicy:                corev1.RestartPolicyNever,
		Volumes:                      []corev1.Volume{{Name: "scratch", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}}},
		Containers: []corev1.Container{{Name: "maintenance", Image: "python:3.12-alpine",
			Command: []string{"sleep", "1800"}, SecurityContext: container.SecurityContext,
			Env:          []corev1.EnvVar{{Name: "TMPDIR", Value: "/work"}},
			VolumeMounts: []corev1.VolumeMount{{Name: "scratch", MountPath: "/work"}}}},
	}}
	cliContainer := &pod.Spec.Containers[0]
	postgres, bundled := false, false
	for _, v := range container.Env {
		switch v.Name {
		case "GAMEPLANE_NAMESPACE", "GAMEPLANE_CREDENTIALS_NAMESPACE", "GAMEPLANE_EXTRA_NAMESPACES", "GAMEPLANE_DB_DSN", "GAMEPLANE_DB_DRIVER", "PGSSLMODE", "PGSSLROOTCERT":
			cliContainer.Env = append(cliContainer.Env, v)
			postgres = postgres || v.Name == "GAMEPLANE_DB_DRIVER" && v.Value == "postgres"
		}
	}
	for _, volume := range template.Volumes {
		switch volume.Name {
		case "panel-key":
			// Standalone inspection must use the panel's own key, without
			// giving this helper the ability to create or replace one.
			pod.Spec.Volumes = append(pod.Spec.Volumes, volume)
			cliContainer.VolumeMounts = append(cliContainer.VolumeMounts, corev1.VolumeMount{Name: "panel-key", MountPath: "/keys", ReadOnly: true})
		case "db-ca":
			bundled = true
			// NetworkPolicy allows the backup label. Using the API label
			// here would also make this Pod a serving endpoint.
			pod.Labels = map[string]string{"app.kubernetes.io/name": bundledDBBackupJob}
			pod.Spec.Volumes = append(pod.Spec.Volumes, volume)
			cliContainer.VolumeMounts = append(cliContainer.VolumeMounts, corev1.VolumeMount{Name: "db-ca", MountPath: "/etc/gameplane/db-ca", ReadOnly: true})
		case "data":
			if !postgres {
				pod.Spec.Volumes = append(pod.Spec.Volumes, volume)
				cliContainer.VolumeMounts = append(cliContainer.VolumeMounts, corev1.VolumeMount{Name: "data", MountPath: "/data"})
			}
		}
	}
	if postgres && !bundled {
		configurePostgresUpgrade(t, cliContainer)
	}
	created, err := pods.Create(ctx, pod, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	name := created.Name
	closePod := func() { _ = pods.Delete(ctx, name, metav1.DeleteOptions{}) }
	started := false
	defer func() {
		if !started {
			closePod()
		}
	}()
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
	run("", "chmod", "700", "/work/api")
	started = true
	return &accessMaintenance{run: run, execute: execute, close: closePod, postgres: postgres}
}

// prepareUpgradeAccess runs the access cutover when the installed release
// needs it and returns its checkpoint. From v0.7.0 on, the chart must accept
// a plain upgrade without one.
func prepareUpgradeAccess(t *testing.T, upgradeArgs []string, apiImage, admin, password, server string) string {
	t.Helper()
	if !isPre070Release(upgradeFromVersion()) {
		migrationDryRun(t.Context(), t, upgradeArgs, "plain upgrade of an install with per-server access", "")
		return ""
	}
	migrationDryRun(t.Context(), t, upgradeArgs, "unfenced legacy access upgrade", "api.accessMaintenance=true")
	return rehearseUpgradeAccessReset(t, upgradeArgs, apiImage, admin, password, server)
}

// Rehearse the documented manual cutover against the published release's
// actual SQLite PVC or PostgreSQL database. Helm keeps the API down while
// the new CLI inspects and activates the policy under the API service account.
func rehearseUpgradeAccessReset(t *testing.T, upgradeArgs []string, apiImage, admin, password, server string) string {
	t.Helper()
	const ns = "gameplane-system"
	job := startAccessMaintenance(t, fenceUpgradeAPI(t, upgradeArgs), apiImage)
	defer job.close()
	run, execute, postgres := job.run, job.execute, job.postgres
	var sha string
	var head []byte
	if postgres {
		sha, head = postgresUpgradeBackup(run)
	} else {
		sha = strings.TrimSpace(string(run("", "python3", "-c", `import hashlib, sqlite3
with sqlite3.connect("file:/data/gameplane.db?mode=ro", uri=True) as src, sqlite3.connect("/work/recovery.db") as dst:
    src.backup(dst)
    assert dst.execute("PRAGMA integrity_check").fetchone()[0] == "ok"
with open("/work/recovery.db","rb") as backup: print(hashlib.file_digest(backup,"sha256").hexdigest())`)))
		head = run("", "python3", "-c", `import sqlite3,json
with sqlite3.connect("file:/work/recovery.db?mode=ro",uri=True) as db:
    row=db.execute("SELECT id,COALESCE(hash,'') FROM audit_events ORDER BY id DESC LIMIT 1").fetchone()
    assert row and row[0] > 0 and len(bytes.fromhex(row[1])) == 32
    anchor=json.loads(db.execute("SELECT value FROM config WHERE key='audit.head'").fetchone()[0])
    assert (anchor["lastID"],anchor["hash"]) == row
    print(json.dumps({"auditId":row[0],"auditHash":row[1]}))`)
	}
	command := func(op string, extra ...string) []string {
		return append([]string{"/work/api", "access-reset", op, "--local-admin", admin, "--namespace=" + ns}, extra...)
	}
	cli := func(op string, extra ...string) []byte {
		t.Helper()
		return run(password+"\n", command(op, extra...)...)
	}
	var report struct {
		Digest, AuditHash string
		AuditID           int64
		Scopes            []struct {
			Cluster, Namespace, RegistrationUID, NamespaceUID string
			Unknown                                           bool
			Servers                                           []struct{ Name, UID string }
		}
	}
	if err := json.Unmarshal(cli("dry-run"), &report); err != nil {
		t.Fatal(err)
	}
	// Compare with the live cluster independently of the maintenance
	// service account. A server name alone cannot establish this scope.
	const games = "gameplane-games"
	namespaceUID := func(name string) string {
		t.Helper()
		obj, err := envInstance.K8s.CoreV1().Namespaces().Get(t.Context(), name, metav1.GetOptions{})
		if err != nil || obj.UID == "" {
			t.Fatalf("read live namespace identity for %s: %v", name, err)
		}
		return string(obj.UID)
	}
	registration, namespace := namespaceUID(metav1.NamespaceSystem), namespaceUID(games)
	var serverUID string
	if server != "" {
		uid, err := envInstance.Kubectl(t.Context(), "-n", games, "get", "gameserver", server, "-o", "jsonpath={.metadata.uid}")
		if err != nil || strings.TrimSpace(uid) == "" {
			t.Fatalf("read live server identity for %s: %v", server, err)
		}
		serverUID = strings.TrimSpace(uid)
	}
	known := false
	for _, s := range report.Scopes {
		if s.Unknown || s.Cluster != "local" || s.Namespace != games || s.RegistrationUID != registration || s.NamespaceUID != namespace {
			continue
		}
		// The published PostgreSQL fixture has no pre-existing server.
		if postgres && server == "" {
			known = true
		}
		for _, item := range s.Servers {
			if serverUID != "" && item.Name == server && item.UID == serverUID {
				known = true
			}
		}
	}
	if !known || len(sha) != 64 || len(report.Digest) != 64 {
		t.Fatal("fenced dry run did not identify the live workload and backup")
	}
	var audit struct {
		AuditID   int64
		AuditHash string
	}
	if err := json.Unmarshal(head, &audit); err != nil || audit.AuditID <= 0 || len(audit.AuditHash) != 64 || audit.AuditID != report.AuditID || audit.AuditHash != report.AuditHash {
		t.Fatalf("independent backup audit head differs: %v", err)
	}
	writeJSON := func(dest string, v any) {
		t.Helper()
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		job.publishJSON(t, dest, raw)
	}
	fence := map[string]any{
		"window": "ci-published-upgrade", "writersIsolated": true, "oldReadersDrained": true,
		"digest": report.Digest, "backupSha256": sha,
		"auditId": json.Number(strconv.FormatInt(audit.AuditID, 10)), "auditHash": audit.AuditHash,
	}
	writeJSON("/work/fence.json", fence)
	invalid := maps.Clone(fence)
	invalid["auditId"], invalid["auditHash"] = 0, ""
	writeJSON("/work/no-audit.json", invalid)
	if out, diagnostic, err := execute(password+"\n", command("activate", "--fence-file=/work/no-audit.json", "--backup-file=/work/recovery.db")...); err == nil || len(out) != 0 || !strings.Contains(diagnostic, "independent audit evidence") {
		t.Fatal("activation with an empty audit position must fail before migration")
	}
	if postgres {
		if got := postgresUpgradeQuery(run, `SELECT to_regclass('access_reset_state') IS NULL AND NOT EXISTS (SELECT 1 FROM audit_events WHERE method='ACTIVATE')`); got != "t" {
			t.Fatal("refused PostgreSQL activation changed the database")
		}
	} else {
		run("", "python3", "-c", `import sqlite3
with sqlite3.connect("file:/data/gameplane.db?mode=ro",uri=True) as db:
    assert not db.execute("SELECT 1 FROM sqlite_master WHERE name='access_reset_state'").fetchone()
    assert not db.execute("SELECT 1 FROM audit_events WHERE method='ACTIVATE'").fetchone()`)
	}
	for _, want := range []bool{true, false} {
		var result struct{ Activated, Active bool }
		if err := json.Unmarshal(cli("activate", "--fence-file=/work/fence.json", "--backup-file=/work/recovery.db"), &result); err != nil || !result.Active || result.Activated != want {
			t.Fatalf("activation/retry result %+v: %v", result, err)
		}
	}
	raw := cli("checkpoint")
	var checkpoint struct {
		Version                     int
		Policy, Boundary, AuditHash string
		AuditID                     int64
	}
	if err := json.Unmarshal(raw, &checkpoint); err != nil || checkpoint.Version != 2 || len(checkpoint.Policy) != 64 {
		t.Fatalf("read activated policy checkpoint: %v", err)
	}
	// Compare the CLI result to the retained fence and the committed row,
	// independently of the code shared by checkpoint and verify-recovery.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || len(fields) != 5 {
		t.Fatalf("unexpected checkpoint fields: %v", err)
	}
	var recorded map[string]any
	decoder := json.NewDecoder(strings.NewReader(checkpoint.Boundary))
	decoder.UseNumber()
	if err := decoder.Decode(&recorded); err != nil || !maps.Equal(recorded, fence) {
		t.Fatalf("checkpoint did not retain the original maintenance fence: %v", err)
	}
	for _, digest := range []string{checkpoint.Policy, checkpoint.AuditHash} {
		if hash, err := hex.DecodeString(digest); err != nil || len(hash) != 32 {
			t.Fatal("invalid checkpoint digest")
		}
	}
	if checkpoint.AuditID <= audit.AuditID {
		t.Fatal("activation did not advance the audit head")
	}
	job.publishJSON(t, "/work/checkpoint.json", raw)
	if postgres {
		verifyPostgresUpgradeActivation(t, run, audit.AuditID, checkpoint.AuditID, checkpoint.AuditHash)
	} else {
		run("", "python3", "-c", `import json,pathlib,sqlite3
checkpoint=json.loads(pathlib.Path("/work/checkpoint.json").read_bytes())
fence=json.loads(pathlib.Path("/work/fence.json").read_text())
with sqlite3.connect("file:/data/gameplane.db?mode=ro",uri=True) as db:
    row=db.execute("SELECT id,hash,method,path,status FROM audit_events ORDER BY id DESC LIMIT 1").fetchone()
    assert row == (checkpoint["auditId"],checkpoint["auditHash"],"ACTIVATE","/access/reset",200)
    assert row[0] > fence["auditId"] and len(bytes.fromhex(row[1])) == 32
    assert db.execute("SELECT COUNT(*) FROM audit_events WHERE method='ACTIVATE' AND id>?",(fence["auditId"],)).fetchone() == (1,)`)
	}
	delete(fields, "version")
	writeJSON("/work/legacy.json", fields)
	out, diagnostic, err := execute(password+"\n", command("verify-recovery", "--checkpoint-file=/work/legacy.json")...)
	if err == nil || len(out) != 0 || !strings.Contains(diagnostic, "unsupported recovery checkpoint version") ||
		!strings.Contains(diagnostic, "trusted live installation") {
		t.Fatal("recovery must refuse an unversioned checkpoint with a refresh instruction")
	}
	if verified := cli("verify-recovery", "--checkpoint-file=/work/checkpoint.json"); !bytes.Equal(verified, raw) {
		t.Fatal("the independently saved checkpoint does not match the post-activation database and workload inventory")
	}
	t.Log("Verified the published release backup, fenced dry run, activation, idempotent retry and checkpoint")
	return checkpoint.Policy
}
