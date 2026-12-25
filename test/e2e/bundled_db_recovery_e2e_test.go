//go:build e2e

package e2e

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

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
func bundledDBAPIReplicas(ctx context.Context, t *testing.T) (int32, string) {
	t.Helper()
	deployment, err := envInstance.K8s.AppsV1().Deployments(bundledDBNamespace).Get(ctx, "gameplane-api", metav1.GetOptions{})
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

// bundledDBEnded is what a backup brings back although it was ended or
// removed after the backup was made.
type bundledDBEnded struct {
	account, accountID string     // removed after the backup
	session            *APIClient // of that account, signed in before the backup
	token              string     // personal MCP token of that account
	granted, role      string     // account whose grant of role was removed after the backup
}

// bundledDBRestoreByGuide runs steps 3 to 6 of the guide's restore procedure
// as they stand there and checks what each step promises: a restore that
// fails leaves the panel stopped, a second run keeps the number of panel
// Pods of before, the panel is still stopped when the sign-ins are ended and
// the accounts reviewed, and nothing that was ended or removed since the
// backup can be used once the panel runs again.
func bundledDBRestoreByGuide(t *testing.T, kubeconfig string, ended bundledDBEnded, failFirst bool) {
	t.Helper()
	ctx := t.Context()
	want, _ := bundledDBAPIReplicas(ctx, t)
	if want == 0 {
		t.Fatal("the panel is stopped before the restore")
	}
	stopped := func(step string) {
		t.Helper()
		replicas, noted := bundledDBAPIReplicas(ctx, t)
		if replicas != 0 || noted != strconv.Itoa(int(want)) {
			t.Fatalf("after %s: %d panel Pods asked for (want 0), %q noted (want %d)", step, replicas, noted, want)
		}
		pods, err := envInstance.K8s.CoreV1().Pods(bundledDBNamespace).List(ctx, metav1.ListOptions{LabelSelector: "app.kubernetes.io/name=gameplane-api"})
		if err != nil || len(pods.Items) != 0 {
			t.Fatalf("after %s: panel Pods are there (%v)", step, err)
		}
	}
	if failFirst {
		// A backup that does not exist: the job fails and the step with it.
		if _, err := envInstance.Kubectl(ctx, "-n", bundledDBNamespace, "set", "env", "cronjob/"+bundledDBRestoreJob, "--containers=*", "BACKUP=gameplane-19990101T000000Z.dump"); err != nil {
			t.Fatalf("name a missing backup: %v", err)
		}
		out, err := bundledDBTryDoc(t, kubeconfig, "bundled-db-restore")
		if err == nil || !strings.Contains(out, "no backup file") {
			t.Fatalf("restore of a missing backup: %v\n%s", err, out)
		}
		stopped("a failed restore")
		if _, err := envInstance.Kubectl(ctx, "-n", bundledDBNamespace, "set", "env", "cronjob/"+bundledDBRestoreJob, "--containers=*", "BACKUP="); err != nil {
			t.Fatalf("name the newest backup again: %v", err)
		}
	}
	bundledDBRunDoc(t, kubeconfig, "bundled-db-restore")
	stopped("the restore")
	// The backup brought everything back, usable if the panel ran now.
	for sql, count := range map[string]string{
		"SELECT count(*) FROM sessions":                                                     "",
		"SELECT count(*) FROM users WHERE username = '" + ended.account + "'":               "1",
		"SELECT count(*) FROM mcp_tokens WHERE revoked_at IS NULL":                          "",
		"SELECT count(*) FROM share_links WHERE id = 'bdb-recovery' AND revoked_at IS NULL": "1",
		"SELECT count(*) FROM sftp_sessions WHERE id = 990001 AND revoked_at IS NULL":       "1",
		"SELECT count(*) FROM user_role_bindings WHERE role_name = '" + ended.role + "' AND user_id IN (SELECT id FROM users WHERE username = '" + ended.granted + "')": "3",
	} {
		if got := bundledDBCount(t, sql); got == "0" || (count != "" && got != count) {
			t.Fatalf("after the restore, %s: %s", sql, got)
		}
	}
	bundledDBRunDoc(t, kubeconfig, "bundled-db-restore-cleanup")
	bundledDBRunDoc(t, kubeconfig, "bundled-db-restore-review")
	grant := []string{"ACCOUNT=" + ended.granted, "ROLE=" + ended.role, "CLUSTER=local", "NAMESPACE=gameplane-games"}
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
	if out, err := bundledDBTryDoc(t, kubeconfig, "bundled-db-restore-remove-grant", "ACCOUNT="+ended.granted, "ROLE="+ended.role, "CLUSTER=", "NAMESPACE="); err == nil {
		t.Fatalf("removing a grant without its cluster and namespace succeeded:\n%s", out)
	}
	if got := bundledDBCount(t, grants); got != "bdb-other/gameplane-games local/bdb-kept" {
		t.Fatalf("grants of the role after two refused removals: %q", got)
	}
	// Every grant of the role at once is a step of its own.
	bundledDBRunDoc(t, kubeconfig, "bundled-db-restore-remove-role", "ACCOUNT="+ended.granted, "ROLE="+ended.role)
	bundledDBRunDoc(t, kubeconfig, "bundled-db-restore-remove-account", "ACCOUNT="+ended.account)
	if out, err := bundledDBTryDoc(t, kubeconfig, "bundled-db-restore-remove-account", "ACCOUNT="+ended.account); err == nil {
		t.Fatalf("removing an account that is not there succeeded:\n%s", out)
	}
	stopped("the review")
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
		"SELECT count(*) FROM user_role_bindings WHERE role_name = '" + ended.role + "' AND user_id IN (SELECT id FROM users WHERE username = '" + ended.granted + "')",
	} {
		if got := bundledDBCount(t, sql); got != "0" {
			t.Fatalf("before the panel starts, %s: %s, want 0", sql, got)
		}
	}
	bundledDBRunDoc(t, kubeconfig, "bundled-db-restore-start")
	if replicas, noted := bundledDBAPIReplicas(ctx, t); replicas != want || noted != "" {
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
	if err := envInstance.Dyn.Resource(cnpgClusters).Namespace(bundledDBNamespace).Delete(ctx, bundledDBName, metav1.DeleteOptions{}); err != nil {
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
	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	admin := envInstance.APIClient(t, adminUsername, adminPassword)
	username, _, userID := envInstance.CreateUser(t, admin, "viewer", "bdb-recovery")
	// What the backup holds and the lost database no longer held: an account
	// with a sign-in, a personal MCP token, a share link and an SFTP session,
	// and a grant of the first user. All are removed right after the backup.
	gone, gonePhrase, goneID := envInstance.CreateUser(t, admin, "viewer", "bdb-gone")
	ended := bundledDBEnded{account: gone, accountID: goneID, granted: username, role: "operator"}
	resp, body, err := admin.Post("/users/"+userID+"/bindings", map[string]any{"roleName": ended.role, "namespace": "gameplane-games"})
	if err != nil {
		t.Fatalf("grant a role: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("grant a role: status=%d body=%s", resp.StatusCode, body)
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
		"INSERT INTO user_role_bindings (user_id, role_name, cluster, namespace) VALUES (" + userID + ", '" + ended.role + "', 'local', 'bdb-kept'), (" + userID + ", '" + ended.role + "', 'bdb-other', 'gameplane-games')",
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
	if err := os.WriteFile(values, []byte(bundledDBHelm(t, "get", "values", "gameplane", "--output", "yaml")), 0o600); err != nil {
		t.Fatal(err)
	}
	// The install command an admin keeps. Without --wait: after a loss the
	// panel is not ready until the restore, and the documented commands wait
	// for the database themselves.
	install := func() {
		bundledDBHelm(t, "upgrade", "gameplane", chart, "--values", values,
			"--set", "api.db.bundled.backup.s3.existingSecret="+bundledDBS3Secret, "--timeout", "8m")
	}
	install()
	bundledDBBackupNow(t, bundledDBNamespace)
	// The upgrade replaced the panel Pod that the first connection went to.
	if out, err := envInstance.Kubectl(ctx, "-n", bundledDBNamespace, "rollout", "status", "deployment/gameplane-api", "--timeout=5m"); err != nil {
		t.Fatalf("the panel after the upgrade: %v\n%s", err, out)
	}
	admin.Close()
	admin = envInstance.APIClient(t, adminUsername, adminPassword)
	// Removed after the backup: the restore brings them back.
	for _, path := range []string{"/users/" + goneID, "/users/" + userID + "/bindings/" + ended.role + "/gameplane-games"} {
		resp, body, err := admin.Delete(path)
		if err != nil {
			t.Fatalf("DELETE %s: %v", path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			t.Fatalf("DELETE %s: status=%d body=%s", path, resp.StatusCode, body)
		}
	}
	admin.Close()
	if ok, detail := haStatus(ctx, ended.session, "/users/me", http.StatusUnauthorized); !ok {
		t.Fatalf("the sign-in of a removed account: %s", detail)
	}

	kubeconfig := bundledDBKubeconfig(t)

	// The database and its volumes are lost; the backup volume is left.
	start := time.Now()
	bundledDBLose(t, false)
	install()
	bundledDBRestoreByGuide(t, kubeconfig, ended, true)
	bundledDBRecovered(t, username, "the backup volume", start)

	// Everything is lost but the S3 copy.
	start = time.Now()
	bundledDBLose(t, true)
	install()
	bundledDBRunDoc(t, kubeconfig, "bundled-db-restore-from-s3")
	bundledDBRestoreByGuide(t, kubeconfig, ended, false)
	bundledDBRecovered(t, username, "S3", start)
}
