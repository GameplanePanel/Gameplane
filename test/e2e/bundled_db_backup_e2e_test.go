//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const (
	bundledDBBackupJob  = "gameplane-db-backup"
	bundledDBRestoreJob = "gameplane-db-restore"
	bundledDBBackupPVC  = "gameplane-db-backups"
)

var bundledDBWritten = regexp.MustCompile(`backup written: (gameplane-\d{8}T\d{6}Z\.dump)`)

// bundledDBJob creates a Job in namespace from the template of a CronJob of
// the chart, as
// `kubectl create job --from=cronjob/<from>` does, after change edited it,
// waits for its end and returns whether it succeeded, with its log.
func bundledDBJob(t *testing.T, namespace, from, name string, change func(*batchv1.JobSpec)) (bool, string) {
	t.Helper()
	cron, err := envInstance.K8s.BatchV1().CronJobs(namespace).Get(t.Context(), from, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get CronJob %s: %v", from, err)
	}
	spec := *cron.Spec.JobTemplate.Spec.DeepCopy()
	if change != nil {
		change(&spec)
	}
	return bundledDBRunJob(t, namespace, name, spec)
}

// bundledDBRunJob creates the Job, waits for its end and returns whether it
// succeeded, with its log. An older Job of the same name is removed first.
func bundledDBRunJob(t *testing.T, namespace, name string, spec batchv1.JobSpec) (bool, string) {
	t.Helper()
	ctx := t.Context()
	jobs := envInstance.K8s.BatchV1().Jobs(namespace)
	remove := func(ctx context.Context) {
		background := metav1.DeletePropagationBackground
		_ = jobs.Delete(ctx, name, metav1.DeleteOptions{PropagationPolicy: &background})
	}
	remove(ctx)
	envInstance.Eventually(t, time.Minute, func() (bool, string) {
		_, err := jobs.Get(ctx, name, metav1.GetOptions{})
		return apierrors.IsNotFound(err), "an older Job " + name + " is still there"
	})
	if _, err := jobs.Create(ctx, &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: spec}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create Job %s: %v", name, err)
	}
	t.Cleanup(func() { remove(context.WithoutCancel(ctx)) })
	succeeded := false
	envInstance.Eventually(t, 10*time.Minute, func() (bool, string) {
		job, err := jobs.Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		for _, condition := range job.Status.Conditions {
			if condition.Status != corev1.ConditionTrue {
				continue
			}
			switch condition.Type {
			case batchv1.JobComplete:
				succeeded = true
				return true, ""
			case batchv1.JobFailed:
				return true, ""
			}
		}
		return false, fmt.Sprintf("Job %s: %d active, %d succeeded, %d failed", name, job.Status.Active, job.Status.Succeeded, job.Status.Failed)
	})
	logs, err := envInstance.Kubectl(ctx, "logs", "-n", namespace, "job/"+name, "--all-containers", "--tail=200")
	if err != nil {
		t.Logf("logs of Job %s: %v", name, err)
	}
	return succeeded, logs
}

// bundledDBOnVolume runs a shell script in a Pod of the backup job, with the
// backup volume at /backups, and returns what it printed.
func bundledDBOnVolume(t *testing.T, namespace, script string) string {
	t.Helper()
	ok, logs := bundledDBJob(t, namespace, bundledDBBackupJob, "bundled-db-volume", func(spec *batchv1.JobSpec) {
		pod := &spec.Template.Spec
		// The first step always runs the database's own image.
		first := append(append([]corev1.Container{}, pod.InitContainers...), pod.Containers...)[0]
		first.Args = []string{script}
		pod.InitContainers = nil
		pod.Containers = []corev1.Container{first}
		spec.BackoffLimit = new(int32)
	})
	if !ok {
		t.Fatalf("script on the backup volume failed: %s\n%s", script, logs)
	}
	return logs
}

// bundledDBBackupFiles lists the files on the backup volume.
func bundledDBBackupFiles(t *testing.T, namespace string) []string {
	t.Helper()
	return strings.Fields(bundledDBOnVolume(t, namespace, "ls -1 /backups"))
}

// bundledDBBackupNow takes a backup by hand and returns the name of its file.
func bundledDBBackupNow(t *testing.T, namespace string) string {
	t.Helper()
	ok, logs := bundledDBJob(t, namespace, bundledDBBackupJob, "bundled-db-backup-now", nil)
	match := bundledDBWritten.FindStringSubmatch(logs)
	if !ok || match == nil {
		t.Fatalf("backup by hand: succeeded %v\n%s", ok, logs)
	}
	return match[1]
}

// bundledDBPauseDailyBackup stops the daily backup for the rest of the test
// and waits for one that already runs. A test that counts the files on the
// volume would otherwise fail when it runs at the hour of the backup.
func bundledDBPauseDailyBackup(t *testing.T, namespace string) {
	t.Helper()
	jobs := envInstance.K8s.BatchV1().CronJobs(namespace)
	suspend := func(ctx context.Context, value bool) error {
		_, err := jobs.Patch(ctx, bundledDBBackupJob, types.MergePatchType, fmt.Appendf(nil, `{"spec":{"suspend":%t}}`, value), metav1.PatchOptions{})
		return err
	}
	if err := suspend(t.Context(), true); err != nil {
		t.Fatalf("suspend the daily backup: %v", err)
	}
	t.Cleanup(func() {
		if err := suspend(context.WithoutCancel(t.Context()), false); err != nil {
			t.Errorf("resume the daily backup: %v", err)
		}
	})
	envInstance.Eventually(t, 10*time.Minute, func() (bool, string) {
		daily, err := jobs.Get(t.Context(), bundledDBBackupJob, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		return len(daily.Status.Active) == 0, "a daily backup is still running"
	})
}

// bundledDBScaleAPI sets the number of API Pods in namespace and waits until that many
// are there, and ready.
func bundledDBScaleAPI(t *testing.T, namespace string, replicas int32) {
	t.Helper()
	ctx := t.Context()
	deployments := envInstance.K8s.AppsV1().Deployments(namespace)
	scale, err := deployments.GetScale(ctx, "gameplane-api", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get API scale: %v", err)
	}
	scale.Spec.Replicas = replicas
	if _, err := deployments.UpdateScale(ctx, "gameplane-api", scale, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("scale the API to %d: %v", replicas, err)
	}
	envInstance.Eventually(t, 5*time.Minute, func() (bool, string) {
		pods, err := envInstance.K8s.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: "app.kubernetes.io/name=gameplane-api"})
		if err != nil {
			return false, err.Error()
		}
		deployment, err := deployments.Get(ctx, "gameplane-api", metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		// Ignore completed Jobs that borrowed the API's labels to reach the database.
		var running int32
		for _, pod := range pods.Items {
			if pod.Status.Phase != corev1.PodSucceeded && pod.Status.Phase != corev1.PodFailed {
				running++
			}
		}
		return running == replicas && deployment.Status.ReadyReplicas == replicas,
			fmt.Sprintf("API: %d Pods, %d ready, want %d", running, deployment.Status.ReadyReplicas, replicas)
	})
}

// bundledDBHelm runs helm against the release namespace of the bucket.
func bundledDBHelm(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "helm", append(args, "--kube-context", envInstance.Context, "--namespace", bundledDBNamespace)...).CombinedOutput()
	if err != nil {
		t.Fatalf("helm %s: %v: %s", args[0], err, out)
	}
	return string(out)
}

// bundledDBInstanceName saves the panel's name setting, or reads it.
func bundledDBInstanceName(t *testing.T, client *APIClient, set string) string {
	t.Helper()
	if set != "" {
		general := fmt.Sprintf(`{"instanceName":%q,"externalURL":"https://backup.example","defaultNamespace":"gameplane-games"}`, set)
		resp, body, err := client.DoContext(t.Context(), http.MethodPut, "/admin/config/general", json.RawMessage(general))
		if err == nil {
			_ = resp.Body.Close()
		}
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("save settings: %v %s", err, body)
		}
	}
	var settings struct {
		General struct {
			InstanceName string `json:"instanceName"`
		} `json:"general"`
	}
	if err := json.Unmarshal(assertAPIStatus(t, client, "/admin/config/", http.StatusOK), &settings); err != nil {
		t.Fatal(err)
	}
	return settings.General.InstanceName
}

// TestBundledDB_Backup covers the daily backup of the bundled database and
// its restore (spec 055 US3, FR-021 and FR-022): the volume of a new install
// is in use, the panel answers during a backup, a backup that fails removes
// nothing, old files go and the newest stays, the restore refuses to run
// under a running panel, and it brings back users, roles, settings and an
// audit log that verifies.
func TestBundledDB_Backup(t *testing.T) {
	requireBundledDB(t)
	ctx := t.Context()
	bundledDBWaitHealthy(t, bundledDBNamespace, 3, 5*time.Minute)

	bundledDBPauseDailyBackup(t, bundledDBNamespace)

	// A new install ran one backup job at once, so that the volume exists
	// before the first night. It wrote no file: the panel had no user.
	envInstance.Eventually(t, 5*time.Minute, func() (bool, string) {
		claim, err := envInstance.K8s.CoreV1().PersistentVolumeClaims(bundledDBNamespace).Get(ctx, bundledDBBackupPVC, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		return claim.Status.Phase == corev1.ClaimBound, "backup volume is " + string(claim.Status.Phase)
	})
	// That job must be over before the first user exists, or it would write
	// a backup this test does not count.
	envInstance.Eventually(t, 10*time.Minute, func() (bool, string) {
		first, err := envInstance.K8s.BatchV1().Jobs(bundledDBNamespace).Get(ctx, "gameplane-db-first-backup", metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		return first.Status.Succeeded > 0, fmt.Sprintf("the first backup job has %d succeeded Pods", first.Status.Succeeded)
	})
	restore, err := envInstance.K8s.BatchV1().CronJobs(bundledDBNamespace).Get(ctx, bundledDBRestoreJob, metav1.GetOptions{})
	if err != nil || restore.Spec.Suspend == nil || !*restore.Spec.Suspend {
		t.Fatalf("the restore CronJob must exist and be suspended: %v", err)
	}

	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	admin := envInstance.APIClient(t, adminUsername, adminPassword)
	kept, keptPassword, keptID := envInstance.CreateUser(t, admin, "operator", "bdb-backup-kept")
	bundledDBInstanceName(t, admin, "before-backup")

	// The panel answers during a backup.
	observed := haObserveService(ctx, admin)
	first := bundledDBBackupNow(t, bundledDBNamespace)
	if requests, err := observed(); err != nil || requests == 0 {
		t.Fatalf("panel during a backup: %d requests answered, %v", requests, err)
	}

	// A backup that fails removes nothing and leaves no unfinished file.
	ok, logs := bundledDBJob(t, bundledDBNamespace, bundledDBBackupJob, "bundled-db-backup-broken", func(spec *batchv1.JobSpec) {
		spec.BackoffLimit = new(int32)
		for _, containers := range [][]corev1.Container{spec.Template.Spec.InitContainers, spec.Template.Spec.Containers} {
			for i := range containers {
				for j := range containers[i].Env {
					if containers[i].Env[j].Name == "DSN" {
						containers[i].Env[j] = corev1.EnvVar{Name: "DSN", Value: "postgresql://gameplane:wrong@gameplane-db-rw:5432/gameplane"}
					}
				}
			}
		}
	})
	if ok || !strings.Contains(logs, "the database does not answer") {
		t.Fatalf("a backup with a wrong login: succeeded %v\n%s", ok, logs)
	}
	if files := bundledDBBackupFiles(t, bundledDBNamespace); !slices.Equal(files, []string{first}) {
		t.Fatalf("files after a failed backup = %v, want only %s", files, first)
	}

	// Files older than keepDays go before the next backup is written, never
	// the newest backup: until the new one is written and read back, that is
	// the only good one.
	const oldRestore = "before-restore-20200101T000000Z.dump"
	bundledDBOnVolume(t, bundledDBNamespace, ": > /backups/"+oldRestore+"; touch -d '2020-01-01 00:00:00' /backups/"+oldRestore+" /backups/"+first)
	middle := bundledDBBackupNow(t, bundledDBNamespace)
	if files := bundledDBBackupFiles(t, bundledDBNamespace); !slices.Equal(files, []string{first, middle}) {
		t.Fatalf("files after the next backup = %v, want %s and %s", files, first, middle)
	}
	// With a newer backup on the volume the old one goes, and again the
	// newest stays whatever its age.
	bundledDBOnVolume(t, bundledDBNamespace, "touch -d '2020-01-01 00:00:00' /backups/"+middle)
	second := bundledDBBackupNow(t, bundledDBNamespace)
	if files := bundledDBBackupFiles(t, bundledDBNamespace); !slices.Equal(files, []string{middle, second}) {
		t.Fatalf("files after a third backup = %v, want %s and %s", files, middle, second)
	}
	// No job left the lock of the volume or an unfinished file behind.
	if left := strings.Fields(bundledDBOnVolume(t, bundledDBNamespace, "ls -1a /backups")); slices.Contains(left, ".lock") || slices.ContainsFunc(left, func(name string) bool { return strings.HasSuffix(name, ".part") }) {
		t.Fatalf("left on the backup volume: %v", left)
	}

	// After the backup: one user leaves, one arrives, a setting changes.
	resp, body, err := admin.Delete("/users/" + keptID)
	if err == nil {
		_ = resp.Body.Close()
	}
	if err != nil || resp.StatusCode >= http.StatusMultipleChoices {
		t.Fatalf("delete %s: %v %s", kept, err, body)
	}
	late, _, _ := envInstance.CreateUser(t, admin, "viewer", "bdb-backup-late")
	bundledDBInstanceName(t, admin, "after-backup")

	// The restore refuses to run while the panel is connected.
	observed = haObserveService(ctx, admin)
	ok, logs = bundledDBJob(t, bundledDBNamespace, bundledDBRestoreJob, "bundled-db-restore-refused", nil)
	if _, err := observed(); err != nil {
		t.Fatalf("panel during the refused restore: %v", err)
	}
	if ok || !strings.Contains(logs, "the panel is still connected") {
		t.Fatalf("restore under a running panel: succeeded %v\n%s", ok, logs)
	}
	if name := bundledDBInstanceName(t, admin, ""); name != "after-backup" {
		t.Fatalf("the refused restore changed the database: instance name %q", name)
	}
	admin.Close()

	// The restore itself, with the panel stopped.
	bundledDBScaleAPI(t, bundledDBNamespace, 0)
	ok, logs = bundledDBJob(t, bundledDBNamespace, bundledDBRestoreJob, "bundled-db-restore-now", nil)
	if !ok || !strings.Contains(logs, "restored /backups/"+second) {
		t.Fatalf("restore: succeeded %v\n%s", ok, logs)
	}
	bundledDBScaleAPI(t, bundledDBNamespace, 1)

	admin = envInstance.APIClient(t, adminUsername, adminPassword)
	defer admin.Close()
	if name := bundledDBInstanceName(t, admin, ""); name != "before-backup" {
		t.Fatalf("instance name after the restore = %q, want before-backup", name)
	}
	member := envInstance.APIClient(t, kept, keptPassword)
	defer member.Close()
	var me struct {
		Role string `json:"role"`
	}
	if err := json.Unmarshal(assertAPIStatus(t, member, "/users/me", http.StatusOK), &me); err != nil || me.Role != "operator" {
		t.Fatalf("role of %s after the restore = %q (%v)", kept, me.Role, err)
	}
	if out, err := bundledDBQuery(ctx, bundledDBNamespace, bundledDBPrimary(t), "SELECT count(*) FROM users WHERE username = '"+late+"'"); err != nil || out != "0" {
		t.Fatalf("user %s created after the backup is still there: %q (%v)", late, out, err)
	}
	postgresAuditChecked(t, admin)
	// What the database held before the restore was saved beside the backup.
	if files := bundledDBBackupFiles(t, bundledDBNamespace); len(files) != 3 || !strings.HasPrefix(files[0], "before-restore-") || files[1] != middle || files[2] != second {
		t.Fatalf("files after the restore = %v, want a before-restore file, %s and %s", files, middle, second)
	}
	bundledDBWaitHealthy(t, bundledDBNamespace, 3, 5*time.Minute)
}
