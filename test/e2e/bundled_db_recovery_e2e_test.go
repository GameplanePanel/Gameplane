//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// bundledDBS3Secret is the restic repository of the recovery test, in the
// object store of fixtures/s3-store.yaml.
const bundledDBS3Secret = "gameplane-db-s3"

// bundledDBDocCommands returns the shell block that follows the marker
// <!-- e2e:<name> --> in docs/panel-recovery.md, as it stands there.
func bundledDBDocCommands(t *testing.T, name string) string {
	t.Helper()
	path, err := findRepoRel("docs/panel-recovery.md")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, after, found := strings.Cut(string(doc), "<!-- e2e:"+name+" -->")
	if !found {
		t.Fatalf("docs/panel-recovery.md has no block marked e2e:%s", name)
	}
	before, after, opened := strings.Cut(after, "```sh\n")
	block, _, closed := strings.Cut(after, "```")
	if !opened || !closed || strings.TrimSpace(block) == "" {
		t.Fatalf("docs/panel-recovery.md: no shell block after the marker e2e:%s", name)
	}
	// A block inside a list is indented like its fence. A reader who copies
	// it from the rendered page gets it without, and a here-document ends
	// only at a line that starts with its word.
	indent := before[strings.LastIndex(before, "\n")+1:]
	lines := strings.Split(block, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimPrefix(line, indent)
	}
	return strings.Join(lines, "\n")
}

// bundledDBKubeconfig writes a kubeconfig whose only context is the test
// cluster, for commands that take the current context.
func bundledDBKubeconfig(t *testing.T) string {
	t.Helper()
	raw, err := envInstance.Kubectl(t.Context(), "config", "view", "--raw", "--minify", "--flatten")
	if err != nil {
		t.Fatalf("read the kubeconfig of the test cluster: %v", err)
	}
	path := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// bundledDBRunDoc runs documented commands with a kubeconfig whose only
// context is the test cluster, so that they need no change.
// The documented block marked e2e:<name> is run; env holds the variables that
// the guide asks the reader to set.
func bundledDBRunDoc(t *testing.T, kubeconfig, name string, env ...string) {
	t.Helper()
	if out, err := bundledDBTryDoc(t, kubeconfig, name, env...); err != nil {
		t.Fatalf("documented commands e2e:%s failed: %v\n%s", name, err, out)
	}
}

// bundledDBTryDoc is bundledDBRunDoc for a block that may fail.
func bundledDBTryDoc(t *testing.T, kubeconfig, name string, env ...string) (string, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "sh", "-eu", "-c", bundledDBDocCommands(t, name))
	cmd.Env = append(append(os.Environ(), "KUBECONFIG="+kubeconfig), env...)
	out, err := cmd.CombinedOutput()
	t.Logf("documented commands e2e:%s:\n%s", name, out)
	return string(out), err
}

// bundledDBAPIReplicas returns the number of panel Pods asked for and the
// number noted by the restore procedure ("" when there is no note).
func bundledDBAPIReplicas(t *testing.T) (int32, string) {
	t.Helper()
	deployment, err := envInstance.K8s.AppsV1().Deployments(bundledDBNamespace).Get(t.Context(), "gameplane-api", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get the panel Deployment: %v", err)
	}
	if deployment.Spec.Replicas == nil {
		t.Fatal("the panel Deployment has no replica count")
	}
	return *deployment.Spec.Replicas, deployment.Annotations["gameplane.local/replicas-before-restore"]
}

// bundledDBCount runs a count on the main copy.
func bundledDBCount(t *testing.T, sql string) string {
	t.Helper()
	out, err := bundledDBQuery(t.Context(), bundledDBNamespace, bundledDBPrimary(t), sql)
	if err != nil {
		t.Fatalf("%s: %v\n%s", sql, err, out)
	}
	return out
}

// Keep the checkpoint off the cluster between backup and restore. Verify
// before cleanup, since revoking restored credentials changes the fingerprint.
func bundledDBCheckAccess(t *testing.T, expected, stale []byte) []byte {
	t.Helper()
	dep, err := envInstance.K8s.AppsV1().Deployments(bundledDBNamespace).Get(t.Context(), "gameplane-api", metav1.GetOptions{})
	if err != nil || dep.Spec.Replicas == nil || *dep.Spec.Replicas != 0 {
		t.Fatalf("checkpoint requires a stopped panel: %v", err)
	}
	template := dep.Spec.Template.Spec
	job := startAccessMaintenance(t, template, template.Containers[0].Image)
	defer job.close()
	args := []string{"/work/api", "access-reset", "checkpoint", "--local-admin", adminUsername, "--namespace=" + bundledDBNamespace}
	if expected != nil {
		args[2] = "verify-recovery"
		args = append(args, "--checkpoint-file=/work/checkpoint.json")
		if stale != nil {
			job.publishJSON(t, "/work/checkpoint.json", stale)
			out, diagnostic, err := job.execute(adminPassword+"\n", args...)
			if err == nil || len(out) != 0 || !strings.Contains(diagnostic, "differs from independently retained decisions") {
				t.Fatalf("expected the pre-cleanup checkpoint to be refused: %v %s", err, diagnostic)
			}
		}
		job.publishJSON(t, "/work/checkpoint.json", expected)
	}
	got := job.run(adminPassword+"\n", args...)
	if !json.Valid(got) || expected != nil && !bytes.Equal(got, expected) {
		t.Fatal("bundled database access checkpoint does not match the backup")
	}
	return got
}

// Capture the checkpoint independently before the dump, verify it again
// afterwards, and return only that verified policy digest for reopening.
func bundledDBRecoveryBackup(t *testing.T, stale []byte) (checkpoint []byte, dump, policy string) {
	t.Helper()
	bundledDBPanelState(t, bundledDBNamespace, 0)
	checkpoint = bundledDBCheckAccess(t, nil, nil)
	dump = bundledDBBackupNow(t, bundledDBNamespace)
	verified := bundledDBCheckAccess(t, checkpoint, stale)
	var result struct {
		Version int
		Policy  string
	}
	if err := json.Unmarshal(verified, &result); err != nil || result.Version != 2 || len(result.Policy) != 64 {
		t.Fatal("no verified access policy for the bundled database backup")
	}
	bundledDBPanelState(t, bundledDBNamespace, 0)
	return checkpoint, dump, result.Policy
}

// Match the S3 snapshot to this exact dump. A scheduled backup may run
// between the two restores, after the user and grant have been removed.
func bundledDBSnapshot(t *testing.T, dump string) string {
	t.Helper()
	ok, logs := bundledDBJob(t, bundledDBNamespace, bundledDBBackupJob, "bundled-db-find-snapshot", func(spec *batchv1.JobSpec) {
		pod := &spec.Template.Spec
		pod.InitContainers = nil // only the S3 step needs to run
		pod.Containers[0].Args = []string{"restic snapshots --host gameplane-db --tag gameplane-db --json"}
	})
	var snapshots []struct {
		ID    string
		Paths []string
	}
	if err := json.Unmarshal([]byte(logs), &snapshots); !ok || err != nil {
		t.Fatalf("list bundled backup snapshots: succeeded=%t, %v", ok, err)
	}
	for _, s := range snapshots {
		if len(s.Paths) == 1 && s.Paths[0] == "/backups/"+dump && s.ID != "" {
			return s.ID
		}
	}
	t.Fatalf("no S3 snapshot was recorded for %s", dump)
	return ""
}

// bundledDBEnded is what a backup brings back although it was ended or
// removed after the backup was made.
type bundledDBEnded struct {
	account, accountID                       string     // removed after the backup
	session                                  *APIClient // of that account, signed in before the backup
	token                                    string     // personal MCP token of that account
	granted, role                            string     // account whose grant of role was removed after the backup
	grantedID, registrationUID, namespaceUID string
	invitedID                                string // pending setup issued by the removed account
	checkpoint                               []byte // held outside the database and its backup volume
	dump                                     string
}

// bundledDBRestoreByGuide runs the guide with the exact volume filename or S3 snapshot
// as they stand there and checks what each step promises: a restore that
// fails leaves the panel stopped, a second run keeps the number of panel
// Pods of before, the panel is still stopped when the sign-ins are ended and
// the accounts reviewed, and nothing that was ended or removed since the
// backup can be used once the panel runs again.
func bundledDBRestoreByGuide(t *testing.T, kubeconfig, chart string, want int32, ended bundledDBEnded, snapshot string) {
	t.Helper()
	ctx := t.Context()
	bundledDBPanelState(t, bundledDBNamespace, 0)
	restoreJobs := envInstance.K8s.BatchV1().CronJobs(bundledDBNamespace)
	original, err := restoreJobs.Get(ctx, bundledDBRestoreJob, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	stopped := func(step string) {
		t.Helper()
		replicas, noted := bundledDBAPIReplicas(t)
		if replicas != 0 || noted != strconv.Itoa(int(want)) {
			t.Fatalf("after %s: %d panel Pods asked for (want 0), %q noted (want %d)", step, replicas, noted, want)
		}
		current, err := restoreJobs.Get(t.Context(), bundledDBRestoreJob, metav1.GetOptions{})
		if err != nil || original.UID != current.UID || original.Generation != current.Generation {
			t.Fatalf("after %s: restore instructions changed the Helm CronJob: %v", step, err)
		}
		bundledDBPanelState(t, bundledDBNamespace, 0)
	}
	selection, restored := "s3:"+snapshot, "restored /tmp/s3/backups/"+ended.dump
	if snapshot == "" {
		for _, invalid := range []string{"", "s3:latest", "s3:abcd", ended.dump + "\n"} {
			out, err := bundledDBTryDoc(t, kubeconfig, "bundled-db-restore", "BACKUP="+invalid)
			if err == nil || !strings.Contains(out, "Expected an exact backup filename") {
				t.Fatalf("restore accepted an ambiguous selection %q: %v\n%s", invalid, err, out)
			}
		}
		out, err := bundledDBTryDoc(t, kubeconfig, "bundled-db-restore", "BACKUP=gameplane-19990101T000000Z.dump")
		if err == nil || !strings.Contains(out, "no backup file") {
			t.Fatalf("restore of a missing backup: %v\n%s", err, out)
		}
		stopped("a failed restore")
		selection, restored = ended.dump, "restored /backups/"+ended.dump
	}
	out, err := bundledDBTryDoc(t, kubeconfig, "bundled-db-restore", "BACKUP="+selection)
	if err != nil || !strings.Contains(out, restored) {
		t.Fatalf("expected the original named dump %s to be restored: %v\n%s", ended.dump, err, out)
	}
	stopped("the restore")
	bundledDBCheckAccess(t, ended.checkpoint, nil)
	// The backup brought everything back, usable if the panel ran now.
	for sql, count := range map[string]string{
		"SELECT count(*) FROM sessions":                                                                                                               "",
		"SELECT count(*) FROM users WHERE username = '" + ended.account + "'":                                                                         "1",
		"SELECT count(*) FROM mcp_tokens WHERE revoked_at IS NULL":                                                                                    "",
		"SELECT count(*) FROM share_links WHERE id = 'bdb-recovery' AND revoked_at IS NULL":                                                           "1",
		"SELECT count(*) FROM sftp_sessions WHERE id = 990001 AND revoked_at IS NULL":                                                                 "1",
		"SELECT count(*) FROM user_role_bindings WHERE binding_kind='workload' AND role_name = '" + ended.role + "' AND user_id = " + ended.grantedID: "3",
		"SELECT count(*) FROM member_account_invitations WHERE token_hash IS NOT NULL AND issuer_id = " + ended.accountID:                             "1",
	} {
		if got := bundledDBCount(t, sql); got == "0" || (count != "" && got != count) {
			t.Fatalf("after the restore, %s: %s", sql, got)
		}
	}
	bundledDBRunDoc(t, kubeconfig, "bundled-db-restore-cleanup")
	if got := bundledDBCount(t, "SELECT count(*) FROM member_account_invitations WHERE token_hash IS NOT NULL OR expires_at<>0"); got != "0" {
		t.Fatalf("active setup links after cleanup: %s", got)
	}
	bundledDBRunDoc(t, kubeconfig, "bundled-db-restore-review")
	grant := []string{"ACCOUNT=" + ended.granted, "ACCOUNT_ID=" + ended.grantedID, "ROLE=" + ended.role, "CLUSTER=local", "NAMESPACE=gameplane-games",
		"REGISTRATION_UID=" + ended.registrationUID, "NAMESPACE_UID=" + ended.namespaceUID}
	if out, err := bundledDBTryDoc(t, kubeconfig, "bundled-db-restore-remove-grant", append(grant, "NAMESPACE_UID=replacement")...); err == nil {
		t.Fatalf("removing a replacement namespace's grant succeeded:\n%s", out)
	}
	bundledDBRunDoc(t, kubeconfig, "bundled-db-restore-remove-grant", grant...)
	// One grant is gone, and the same role in another namespace and on
	// another cluster stays.
	grants := "SELECT string_agg(cluster || '/' || namespace, ' ' ORDER BY cluster, namespace) FROM user_role_bindings WHERE role_name = '" + ended.role + "' AND user_id IN (SELECT id FROM users WHERE username = '" + ended.granted + "')"
	if got := bundledDBCount(t, grants); got != "bdb-other/gameplane-games local/bdb-kept" {
		t.Fatalf("grants of the role after removing one: %q", got)
	}
	if out, err := bundledDBTryDoc(t, kubeconfig, "bundled-db-restore-remove-grant", grant...); err == nil {
		t.Fatalf("removing a grant that is not there succeeded:\n%s", out)
	}
	if out, err := bundledDBTryDoc(t, kubeconfig, "bundled-db-restore-remove-grant", append(grant, "CLUSTER=", "NAMESPACE=")...); err == nil {
		t.Fatalf("removing a grant without its cluster and namespace succeeded:\n%s", out)
	}
	if got := bundledDBCount(t, grants); got != "bdb-other/gameplane-games local/bdb-kept" {
		t.Fatalf("grants of the role after two refused removals: %q", got)
	}
	// Every grant of the role at once is a step of its own.
	bundledDBRunDoc(t, kubeconfig, "bundled-db-restore-remove-role", grant...)
	primary := append(grant, "ROLE=viewer", "NAMESPACE=*", "NAMESPACE_UID=")
	for _, block := range []string{"bundled-db-restore-remove-grant", "bundled-db-restore-remove-role"} {
		if out, err := bundledDBTryDoc(t, kubeconfig, block, primary...); err == nil {
			t.Fatalf("%s accepted a primary binding:\n%s", block, out)
		}
	}
	account := []string{"ACCOUNT=" + ended.account, "ACCOUNT_ID=" + ended.accountID}
	if out, err := bundledDBTryDoc(t, kubeconfig, "bundled-db-restore-remove-account", append(account, "ACCOUNT_ID="+ended.grantedID)...); err == nil {
		t.Fatalf("removing an account with another account's ID succeeded:\n%s", out)
	}
	bundledDBRunDoc(t, kubeconfig, "bundled-db-restore-remove-account", account...)
	if out, err := bundledDBTryDoc(t, kubeconfig, "bundled-db-restore-remove-account", account...); err == nil {
		t.Fatalf("removing an account that is not there succeeded:\n%s", out)
	}
	stopped("the review")
	for _, sql := range []string{
		"SELECT count(*) FROM user_role_bindings WHERE user_id=" + ended.grantedID + " AND binding_kind='primary' AND role_name='viewer' AND cluster='local' AND namespace='*'",
		"SELECT count(*) FROM member_account_invitations WHERE user_id=" + ended.invitedID + " AND issuer_id IS NULL AND token_issuer_id IS NULL AND token_hash IS NULL AND expires_at=0",
		"SELECT count(*) FROM access_reset_review WHERE subject_id=" + ended.accountID + " AND disposition='account-deleted' AND decided_by IS NULL AND decided_at IS NOT NULL",
		"SELECT count(*) FROM access_reset_review WHERE subject_id=" + ended.accountID + " AND disposition='keep-removed' AND decided_at='2026-01-01T00:00:00Z'",
	} {
		if got := bundledDBCount(t, sql); got != "1" {
			t.Fatalf("before the panel starts, %s: %s, want 1", sql, got)
		}
	}
	for _, sql := range []string{
		"SELECT count(*) FROM sessions",
		"SELECT count(*) FROM api_tokens",
		"SELECT count(*) FROM share_links WHERE revoked_at IS NULL",
		"SELECT count(*) FROM mcp_tokens WHERE revoked_at IS NULL",
		"SELECT count(*) FROM sftp_sessions WHERE revoked_at IS NULL",
		"SELECT count(*) FROM users WHERE username = '" + ended.account + "'",
		"SELECT count(*) FROM mcp_tokens WHERE user_id = " + ended.accountID,
		"SELECT count(*) FROM sftp_sessions WHERE user_id = " + ended.accountID,
		"SELECT count(*) FROM user_role_bindings WHERE user_id = " + ended.accountID,
		"SELECT count(*) FROM access_blocks WHERE subject_user = " + ended.accountID,
		"SELECT count(*) FROM server_access_memberships WHERE user_id = " + ended.accountID,
		"SELECT count(*) FROM server_access_member_roles WHERE user_id = " + ended.accountID,
		"SELECT count(*) FROM user_role_bindings WHERE role_name = '" + ended.role + "' AND user_id IN (SELECT id FROM users WHERE username = '" + ended.granted + "')",
	} {
		if got := bundledDBCount(t, sql); got != "0" {
			t.Fatalf("before the panel starts, %s: %s, want 0", sql, got)
		}
	}
	// Cleanup changed the durable credential state. The original checkpoint
	// remains the evidence for the old dump, never a ticket to reopen.
	updated, cleaned, policy := bundledDBRecoveryBackup(t, ended.checkpoint)
	if bytes.Equal(updated, ended.checkpoint) || cleaned == ended.dump {
		t.Fatal("credential cleanup needs a separate checkpoint and backup")
	}
	if out, err := bundledDBTryDoc(t, kubeconfig, "bundled-db-restore-start", "PANEL_CHART="+chart, "VERIFIED_POLICY=fresh"); err == nil || !strings.Contains(out, "Expected a verified policy digest") {
		t.Fatalf("expected the guide to reject fresh for a recovered database: %v\n%s", err, out)
	}
	stopped("refusing fresh")
	bundledDBRunDoc(t, kubeconfig, "bundled-db-restore-start", "PANEL_CHART="+chart, "VERIFIED_POLICY="+policy)
	bundledDBPanelState(t, bundledDBNamespace, want)
	if replicas, noted := bundledDBAPIReplicas(t); replicas != want || noted != "" {
		t.Fatalf("after the start: %d panel Pods asked for (want %d), note %q left", replicas, want, noted)
	}
	// The panel answers, and refuses the sign-in and the token of before.
	envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
		return haStatus(ctx, ended.session, "/users/me", http.StatusUnauthorized)
	})
	if status, body := mcpTokenReadsCall(t, ended.session.BaseURL, ended.token, http.MethodGet, "/users/me"); status != http.StatusUnauthorized {
		t.Fatalf("the personal MCP token of before the backup after the restore: %d %s", status, body)
	}
}

// bundledDBLose deletes the database and its volumes, and with backups also
// the backup volume, as a lost cluster would.
func bundledDBLose(t *testing.T, backups bool) {
	t.Helper()
	ctx := t.Context()
	claims := envInstance.K8s.CoreV1().PersistentVolumeClaims(bundledDBNamespace)
	old, err := bundledDBGet(ctx, bundledDBNamespace)
	if err != nil {
		t.Fatal(err)
	}
	uid := old.GetUID()
	bundledDBPanelState(t, bundledDBNamespace, 0)
	if err := envInstance.Dyn.Resource(cnpgClusters).Namespace(bundledDBNamespace).Delete(ctx, bundledDBName, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}}); err != nil {
		t.Fatalf("delete the database: %v", err)
	}
	envInstance.Eventually(t, 5*time.Minute, func() (bool, string) {
		if _, err := bundledDBGet(ctx, bundledDBNamespace); !apierrors.IsNotFound(err) {
			return false, "the database is still there"
		}
		pods, err := envInstance.K8s.CoreV1().Pods(bundledDBNamespace).List(ctx, metav1.ListOptions{LabelSelector: "cnpg.io/cluster=" + bundledDBName})
		return err == nil && len(pods.Items) == 0, "database Pods are still there"
	})
	if err := claims.DeleteCollection(ctx, metav1.DeleteOptions{}, metav1.ListOptions{LabelSelector: "cnpg.io/cluster=" + bundledDBName}); err != nil {
		t.Fatalf("delete the database volumes: %v", err)
	}
	if backups {
		// Kubernetes keeps a claim while any Pod names it, a finished one
		// too. A new cluster has no restore Job of an earlier day.
		jobs := envInstance.K8s.BatchV1().Jobs(bundledDBNamespace)
		list, err := jobs.List(ctx, metav1.ListOptions{})
		if err != nil {
			t.Fatalf("list the Jobs: %v", err)
		}
		background := metav1.DeletePropagationBackground
		for _, job := range list.Items {
			for _, volume := range job.Spec.Template.Spec.Volumes {
				if volume.PersistentVolumeClaim == nil || volume.PersistentVolumeClaim.ClaimName != bundledDBBackupPVC {
					continue
				}
				if err := jobs.Delete(ctx, job.Name, metav1.DeleteOptions{PropagationPolicy: &background}); err != nil {
					t.Fatalf("delete the Job %s: %v", job.Name, err)
				}
			}
		}
		if err := claims.Delete(ctx, bundledDBBackupPVC, metav1.DeleteOptions{}); err != nil {
			t.Fatalf("delete the backup volume: %v", err)
		}
	}
	envInstance.Eventually(t, 5*time.Minute, func() (bool, string) {
		left, err := claims.List(ctx, metav1.ListOptions{LabelSelector: "cnpg.io/cluster=" + bundledDBName})
		if err != nil || len(left.Items) != 0 {
			return false, "database volumes are still there"
		}
		if backups {
			if _, err := claims.Get(ctx, bundledDBBackupPVC, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
				return false, "the backup volume is still there"
			}
		}
		return true, ""
	})
}

// bundledDBRecovered checks the panel after a restore: the administrator signs
// in, the audit log verifies and the user of before the loss is there. It
// fails when that took more than the 30 minutes of SC-005.
func bundledDBRecovered(t *testing.T, username, from string, start time.Time) {
	t.Helper()
	bundledDBWaitHealthy(t, bundledDBNamespace, 3, 10*time.Minute)
	waitBundledDBSessionWrites(t)
	client := envInstance.APIClient(t, adminUsername, adminPassword)
	defer client.Close()
	postgresAuditChecked(t, client)
	out, err := bundledDBQuery(t.Context(), bundledDBNamespace, bundledDBPrimary(t), "SELECT count(*) FROM users WHERE username = '"+username+"'")
	if err != nil || out != "1" {
		t.Fatalf("user %s after the restore from %s: %q (%v)", username, from, out, err)
	}
	took := time.Since(start)
	t.Logf("panel back from %s %s after the loss", from, took.Round(time.Second))
	if took > 30*time.Minute {
		t.Fatalf("recovery from %s took %s, more than 30 minutes", from, took.Round(time.Second))
	}
}

// A replacement database cannot supply a backup. Only a missing backup
// volume needs a consumer before the restore, to let the provisioner bind it.
func checkBundledDBRecoveryClaim(t *testing.T, before string, replaced bool) {
	t.Helper()
	ctx := t.Context()
	jobs := envInstance.K8s.BatchV1().Jobs(bundledDBNamespace)
	if _, err := jobs.Get(ctx, "gameplane-db-first-backup", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("expected no initial dump of the replacement database, got %v", err)
	}
	const name = "gameplane-db-bind-backups"
	if replaced {
		envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
			job, err := jobs.Get(t.Context(), name, metav1.GetOptions{})
			if err != nil {
				return false, "read backup volume Job: " + err.Error()
			}
			return job.Status.Succeeded == 1, "the backup volume Job has not succeeded"
		})
	} else if _, err := jobs.Get(ctx, name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("expected no binding Job for a retained volume, got %v", err)
	}
	after := bundledDBBoundClaimUID(t)
	if (before != after) != replaced {
		t.Fatalf("backup claim UID before %q and after %q, expected replacement: %t", before, after, replaced)
	}
}

func bundledDBBoundClaimUID(t *testing.T) string {
	t.Helper()
	claim, err := envInstance.K8s.CoreV1().PersistentVolumeClaims(bundledDBNamespace).Get(t.Context(), bundledDBBackupPVC, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("read backup claim before restore: %v", err)
	}
	if claim.Status.Phase != corev1.ClaimBound || claim.Spec.VolumeName == "" || claim.UID == "" {
		t.Fatalf("backup claim not bound before restore: %s (%q)", claim.Status.Phase, claim.Spec.VolumeName)
	}
	return string(claim.UID)
}

// TestBundledDB_Recovery loses the bundled database and gets the panel back
// with the commands of docs/panel-recovery.md, run as they stand there: once
// from the backup volume after the database and its volumes are gone, once
// from S3 after the backup volume is gone too, which is what is left of a
// lost cluster (spec 055 FR-022, SC-005: within 30 minutes). It runs after
// the other tests of its bucket: the database is a new one afterwards.
func TestBundledDB_Recovery(t *testing.T) {
	requireBundledDB(t)
	ctx := t.Context()
	bundledDBWaitHealthy(t, bundledDBNamespace, 3, 5*time.Minute)
	waitBundledDBSessionWrites(t)
	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	admin := envInstance.APIClient(t, adminUsername, adminPassword)
	username, _, userID := envInstance.CreateUser(t, admin, "viewer", "bdb-recovery")
	// What the backup holds and the lost database no longer held: an account
	// with a sign-in, a personal MCP token, a share link and an SFTP session,
	// and a grant of the first user. All are removed right after the backup.
	gone, gonePhrase, goneID := envInstance.CreateUser(t, admin, "viewer", "bdb-gone")
	_, _, invitedID := envInstance.CreateUser(t, admin, "viewer", "bdb-pending")
	ended := bundledDBEnded{account: gone, accountID: goneID, granted: username, grantedID: userID, role: "bdb-reader", invitedID: invitedID}
	// A panel role containing only workload permissions can be assigned
	// at several placements. A built-in operator cannot be scoped this way.
	checkedWorkloadRequest(t, admin, http.MethodPost, "/roles", map[string]any{
		"name": ended.role, "permissions": []string{"servers:read"},
	}, http.StatusCreated)
	assignE2EWorkloadRole(t, admin, userID, ended.role, "local", "gameplane-games")
	var bindings []struct{ Kind, RoleName, RegistrationUID, NamespaceUID string }
	if err := json.Unmarshal(assertAPIStatus(t, admin, "/users/"+userID+"/bindings", http.StatusOK), &bindings); err != nil {
		t.Fatalf("grant a role: %v", err)
	}
	for _, b := range bindings {
		if b.RoleName == ended.role && b.Kind == "workload" {
			ended.registrationUID, ended.namespaceUID = b.RegistrationUID, b.NamespaceUID
		}
	}
	if ended.registrationUID == "" || ended.namespaceUID == "" {
		t.Fatal("missing verified workload binding")
	}
	signedIn := envInstance.APIClient(t, gone, gonePhrase)
	_, ended.token = mcpTokenReadsCreate(t, signedIn, "bdb-recovery")
	ended.session = bundledDBServiceClient(t, signedIn)
	signedIn.Close()
	if status, body := mcpTokenReadsCall(t, ended.session.BaseURL, ended.token, http.MethodGet, "/users/me"); status != http.StatusOK {
		t.Fatalf("the personal MCP token before the backup: %d %s", status, body)
	}
	for _, sql := range []string{
		"INSERT INTO share_links (id, namespace, server_name, created_by, token_hash, expires_at, created_at) VALUES ('bdb-recovery', 'gameplane-games', 'none', " + goneID + ", 'bdb-recovery', '2099-01-01T00:00:00Z', '2026-01-01T00:00:00Z')",
		"INSERT INTO sftp_sessions (id, user_id, cluster, credential, digest, session_epoch, expires_at) VALUES (990001, " + goneID + ", 'local', 'password', 'bdb-recovery', 0, '2099-01-01T00:00:00Z')",
		// The same role for the same account in another namespace and on
		// another cluster: removing the one grant must leave these two.
		"INSERT INTO user_role_bindings (user_id,role_name,cluster,namespace,binding_kind,registration_uid,namespace_uid) VALUES (" + userID + ", '" + ended.role + "', 'local', 'bdb-kept','workload','" + ended.registrationUID + "','kept-uid'), (" + userID + ", '" + ended.role + "', 'bdb-other', 'gameplane-games','workload','other-uid','other-games-uid')",
		"INSERT INTO member_account_invitations (user_id,issuer_id,token_issuer_id,registration_uid,namespace_uid,server_uid,email,session_epoch,token_hash,expires_at) VALUES (" + invitedID + "," + goneID + "," + goneID + ",'','','','pending@example.invalid',0,'bdb-pending',4102444800)",
		"INSERT INTO access_reset_review (id,source,subject_id,cluster,namespace,disposition,decided_at) VALUES ('bdb-pending','supplemental'," + goneID + ",'local','bdb-kept','pending',NULL),('bdb-decided','supplemental'," + goneID + ",'bdb-other','gameplane-games','keep-removed','2026-01-01T00:00:00Z')",
		"INSERT INTO server_access_memberships (user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants) VALUES (" + goneID + ",'bdb-other','gameplane-games','old','other-uid','other-games-uid','old-uid','[]')",
		"INSERT INTO server_access_member_roles (user_id,registration_uid,namespace_uid,server_uid,role_id) VALUES (" + goneID + ",'other-uid','other-games-uid','old-uid','viewer')",
		"INSERT INTO access_blocks (id,subject_user,cluster,namespace,registration_uid,namespace_uid,action,selectors) VALUES ('bdb-block'," + goneID + ",'bdb-other','gameplane-games','other-uid','other-games-uid','server.view','[]')",
	} {
		if out, err := bundledDBQuery(ctx, bundledDBNamespace, bundledDBPrimary(t), sql); err != nil {
			t.Fatalf("%s: %v\n%s", sql, err, out)
		}
	}

	// An S3 server in the cluster, and the Secret the chart reads.
	t.Cleanup(func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		if abs, err := filepath.Abs(filepath.Join("fixtures", s3aFixture)); err == nil {
			_, _ = envInstance.Kubectl(cctx, "delete", "-f", abs, "--ignore-not-found")
		}
	})
	envInstance.ApplyYAML(t, s3aFixture)
	dnsRollout(t, s3aStore)
	ca, err := envInstance.K8s.CoreV1().ConfigMaps(bundledDBNamespace).Get(ctx, fixtureTrustedCAConfigMap, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("read fixture CA: %v", err)
	}
	secrets := envInstance.K8s.CoreV1().Secrets(bundledDBNamespace)
	_ = secrets.Delete(ctx, bundledDBS3Secret, metav1.DeleteOptions{})
	if _, err := secrets.Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: bundledDBS3Secret},
		StringData: map[string]string{
			"RESTIC_REPOSITORY":     "s3:https://" + s3aEndpoint + "/bundled-db/panel",
			"RESTIC_PASSWORD":       "e2e-restic-testdata-1234",
			"AWS_ACCESS_KEY_ID":     s3aAccessKey,
			"AWS_SECRET_ACCESS_KEY": s3aSecretKey,
			"RESTIC_CACERT":         "/s3/ca.crt",
			"ca.crt":                ca.Data["ca.crt"],
		},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create the S3 Secret: %v", err)
	}

	chart, err := findRepoRel("charts/gameplane")
	if err != nil {
		t.Fatal(err)
	}
	values := filepath.Join(t.TempDir(), "values.yaml")
	saveValues := func() {
		t.Helper()
		if err := os.WriteFile(values, []byte(bundledDBHelm(t, "get", "values", "gameplane", "--output", "yaml")), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	saveValues()
	major := bundledDBCount(t, "SELECT current_setting('server_version_num')::integer / 10000")
	bundledDBHelm(t, "upgrade", "gameplane", chart, "--values", values,
		"--set", "api.db.bundled.postgresVersion="+major, "--set", "api.db.bundled.backup.s3.existingSecret="+bundledDBS3Secret,
		"--wait", "--timeout", "8m")
	// Keep the original settings including the PostgreSQL major, S3 Secret
	// reference and normal replica count outside the failed installation.
	saveValues()
	replicas, _ := bundledDBAPIReplicas(t)
	if replicas < 1 {
		t.Fatal("expected a running panel before the recovery drill")
	}
	kubeconfig := bundledDBKubeconfig(t)
	maintenance := func() {
		t.Helper()
		bundledDBRunDoc(t, kubeconfig, "bundled-db-restore-maintenance", "PANEL_CHART="+chart, "PANEL_VALUES="+values)
		bundledDBPanelState(t, bundledDBNamespace, 0)
	}
	maintenance()
	var policy string
	ended.checkpoint, ended.dump, policy = bundledDBRecoveryBackup(t, nil)
	snapshot := bundledDBSnapshot(t, ended.dump)
	bundledDBHelm(t, "upgrade", "gameplane", chart, "--reuse-values", "--set", "api.accessMaintenance=false",
		"--set-string", "api.accessResetCheckpoint="+policy, "--wait", "--timeout", "10m")
	bundledDBPanelState(t, bundledDBNamespace, replicas)
	// The upgrade replaced the panel Pod that the first connection went to.
	if out, err := envInstance.Kubectl(ctx, "-n", bundledDBNamespace, "rollout", "status", "deployment/gameplane-api", "--timeout=5m"); err != nil {
		t.Fatalf("the panel after the upgrade: %v\n%s", err, out)
	}
	admin.Close()
	admin = envInstance.APIClient(t, adminUsername, adminPassword)
	// Removed after the backup: the restore brings them back.
	revokeE2EWorkloadRole(t, admin, userID, ended.role, "local", "gameplane-games")
	checkedWorkloadRequest(t, admin, http.MethodDelete, "/users/"+goneID, nil, http.StatusNoContent)
	admin.Close()
	// This session goes through the node port, which can refuse connections
	// for a moment after the panel Pod was replaced. Only that is tried again.
	envInstance.Eventually(t, time.Minute, func() (bool, string) {
		status, body, err := tlDo(ctx, ended.session, http.MethodGet, "/users/me", nil)
		if errors.Is(err, syscall.ECONNREFUSED) {
			return false, err.Error()
		}
		if err != nil || status != http.StatusUnauthorized {
			t.Fatalf("the sign-in of a removed account: %d %s (%v)", status, body, err)
		}
		return true, ""
	})

	replace := func(backups bool) {
		t.Helper()
		maintenance()
		before := bundledDBBoundClaimUID(t)
		bundledDBLose(t, backups)
		maintenance()
		bundledDBWaitHealthy(t, bundledDBNamespace, 3, 10*time.Minute)
		bundledDBPanelState(t, bundledDBNamespace, 0)
		checkBundledDBRecoveryClaim(t, before, backups)
		if bundledDBCount(t, "SELECT to_regclass('public.users') IS NULL AND to_regclass('public.access_reset_state') IS NULL") != "t" {
			t.Fatal("the replacement database was initialized before restore")
		}
	}

	// The database and its volumes are lost; the backup volume is left.
	start := time.Now()
	replace(false)
	bundledDBRestoreByGuide(t, kubeconfig, chart, replicas, ended, "")
	bundledDBRecovered(t, username, "the backup volume", start)

	// Everything is lost but the S3 copy.
	start = time.Now()
	replace(true)
	bundledDBRestoreByGuide(t, kubeconfig, chart, replicas, ended, snapshot)
	bundledDBRecovered(t, username, "S3", start)
}
