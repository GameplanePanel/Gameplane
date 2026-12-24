//go:build e2e

package e2e

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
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
	_, after, opened := strings.Cut(after, "```sh\n")
	block, _, closed := strings.Cut(after, "```")
	if !opened || !closed || strings.TrimSpace(block) == "" {
		t.Fatalf("docs/panel-recovery.md: no shell block after the marker e2e:%s", name)
	}
	return block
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
func bundledDBRunDoc(t *testing.T, kubeconfig, commands string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "sh", "-eu", "-c", commands)
	cmd.Env = append(os.Environ(), "KUBECONFIG="+kubeconfig)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("documented commands failed: %v\n%s\n%s", err, commands, out)
	}
	t.Logf("documented commands:\n%s", out)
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
	username, _, _ := envInstance.CreateUser(t, admin, "viewer", "bdb-recovery")
	admin.Close()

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

	kubeconfig := bundledDBKubeconfig(t)

	// The database and its volumes are lost; the backup volume is left.
	start := time.Now()
	bundledDBLose(t, false)
	install()
	bundledDBRunDoc(t, kubeconfig, bundledDBDocCommands(t, "bundled-db-restore"))
	bundledDBRecovered(t, username, "the backup volume", start)

	// Everything is lost but the S3 copy.
	start = time.Now()
	bundledDBLose(t, true)
	install()
	bundledDBRunDoc(t, kubeconfig, bundledDBDocCommands(t, "bundled-db-restore-from-s3"))
	bundledDBRunDoc(t, kubeconfig, bundledDBDocCommands(t, "bundled-db-restore"))
	bundledDBRecovered(t, username, "S3", start)
}
