//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// TestFeatureContent_ScheduleTimesAndKeepAll runs one schedule without a
// retention policy.
func TestFeatureContent_ScheduleTimesAndKeepAll(t *testing.T) {
	t.Parallel()
	ensureResticRepo(t)
	const ns = "gameplane-games"
	suffix := time.Now().UnixNano()
	tmpl, gs := fmt.Sprintf("e2e-content-keep-%d", suffix), fmt.Sprintf("e2e-content-keep-gs-%d", suffix)
	name := fmt.Sprintf("e2e-content-keep-%d", suffix%1_000_000_000)
	applyBusyboxTemplate(t, tmpl)
	applyBusyboxGameServer(t, ns, gs, tmpl)
	waitPVCBound(t, ns, gs+"-data", 2*time.Minute)

	backups := envInstance.Dyn.Resource(backupGVR).Namespace(ns)
	selector := metav1.ListOptions{LabelSelector: "gameplane.local/backup-schedule=" + name}
	// Registered first, so it runs after the schedule is gone.
	t.Cleanup(func() { featureContentDeleteBackups(t, selector) })
	schedules := envInstance.Dyn.Resource(backupScheduleGVR).Namespace(ns)
	featureContentCreate(t, schedules, featureContentObject("BackupSchedule", ns, name, map[string]any{
		"serverRef": map[string]any{"name": gs},
		"schedule":  "* * * * *",
		"repoRef":   map[string]any{"name": "e2e-restic-creds", "key": "repo"},
		"strategy":  "restic-snapshot",
		"quiesce":   false,
	}))

	snapshots := map[string]string{}
	envInstance.Eventually(t, 6*time.Minute, func() (bool, string) {
		list, err := backups.List(t.Context(), selector)
		if err != nil {
			return false, err.Error()
		}
		for _, b := range list.Items {
			if id, _, _ := unstructured.NestedString(b.Object, "status", "snapshotID"); id != "" {
				snapshots[b.GetName()] = id
			}
		}
		return len(snapshots) >= 2, fmt.Sprintf("%d succeeded scheduled backups, want 2", len(snapshots))
	})

	t.Run("status records the last and next schedule times", func(t *testing.T) {
		got, err := schedules.Get(t.Context(), name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		var times [2]time.Time
		for i, field := range []string{"lastScheduleTime", "nextScheduleTime"} {
			raw, _, _ := unstructured.NestedString(got.Object, "status", field)
			if times[i], err = time.Parse(time.RFC3339, raw); err != nil {
				t.Fatalf("status.%s=%q: %v", field, raw, err)
			}
		}
		if !times[1].After(times[0]) {
			t.Fatalf("nextScheduleTime %s is not after lastScheduleTime %s", times[1], times[0])
		}
	})

	t.Run("an empty retention policy keeps every backup", func(t *testing.T) {
		kept := resticSnapshotIDs(t)
		list, err := backups.List(t.Context(), selector)
		if err != nil {
			t.Fatal(err)
		}
		present := map[string]bool{}
		for _, b := range list.Items {
			present[b.GetName()] = b.GetDeletionTimestamp() == nil
		}
		for backup, snapshot := range snapshots {
			if !present[backup] {
				t.Errorf("Backup %s was removed although the schedule has no retention", backup)
			}
			if !slices.Contains(kept, snapshot) {
				t.Errorf("snapshot %s of %s is gone from the repository", snapshot, backup)
			}
		}
	})
}

func featureContentDeleteBackups(t *testing.T, selector metav1.ListOptions) {
	backups := envInstance.Dyn.Resource(backupGVR).Namespace("gameplane-games")
	list, err := backups.List(context.WithoutCancel(t.Context()), selector)
	if err != nil {
		t.Errorf("list scheduled backups: %v", err)
		return
	}
	for _, b := range list.Items {
		featureContentDelete(t, backups, b.GetName())
	}
}

func TestFeatureContent_BackupQuiesceDefault(t *testing.T) {
	t.Parallel()
	const ns = "gameplane-games"
	name := fmt.Sprintf("e2e-content-quiesce-%d", time.Now().UnixNano())
	backups := envInstance.Dyn.Resource(backupGVR).Namespace(ns)
	// A missing server: the object is only read back, nothing runs.
	featureContentCreate(t, backups, featureContentObject("Backup", ns, name, map[string]any{
		"serverRef": map[string]any{"name": name},
		"repoRef":   map[string]any{"name": name, "key": "repo"},
		"strategy":  "restic-snapshot",
	}))
	got, err := backups.Get(t.Context(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if quiesce, found, err := unstructured.NestedBool(got.Object, "spec", "quiesce"); err != nil || !found || !quiesce {
		t.Fatalf("spec.quiesce=%v found=%v err=%v, want true by default", quiesce, found, err)
	}
}

// featureContentDumpBackup logs why a Backup does not finish.
func featureContentDumpBackup(t *testing.T, name string) {
	t.Helper()
	const ns = "gameplane-games"
	for _, args := range [][]string{
		{"get", "backup", name, "-n", ns, "-o", "yaml"},
		{"describe", "pods", "-n", ns, "-l", "app.kubernetes.io/name=gameplane-backup-restore"},
		// One container at a time: kubectl gives nothing when one has not started.
		{"logs", "-n", ns, "-l", "app.kubernetes.io/name=gameplane-backup-restore", "-c", "restic-init", "--prefix", "--tail=40"},
		{"logs", "-n", ns, "-l", "app.kubernetes.io/name=gameplane-backup-restore", "-c", "restic", "--prefix", "--tail=40"},
		{"exec", "-n", ns, "job/" + name, "-c", "restic-init", "--", "ps", "-o", "pid,ppid,time,args"},
		{"exec", "-n", "gameplane-system", "deploy/e2e-content-sftp", "--", "sh", "-c", "ulimit -n; ps -o pid,ppid,time,args"},
		{"logs", "-n", "gameplane-system", "deploy/e2e-content-sftp", "--tail=60"},
	} {
		out, err := envInstance.Kubectl(context.WithoutCancel(t.Context()), args...)
		t.Logf("kubectl %v: %v\n%s", args, err, out)
	}
}

// featureContentRoundTrip backs a server up into the repository of secret,
// removes a file and restores it. It returns the Backup's and Restore's names.
func featureContentRoundTrip(t *testing.T, prefix, secret string) (string, string) {
	t.Helper()
	const ns = "gameplane-games"
	suffix := time.Now().UnixNano()
	tmpl, gs := fmt.Sprintf("%s-%d", prefix, suffix), fmt.Sprintf("%s-gs-%d", prefix, suffix%1_000_000_000)
	applyBusyboxTemplate(t, tmpl)
	applyBusyboxGameServer(t, ns, gs, tmpl)
	featureContentGamePodReady(t, gs)
	marker := fmt.Sprintf("marker-%d", suffix)
	if out, err := envInstance.KubectlExec(t, ns, "pod/"+gs+"-0", "sh", "-c", "echo "+marker+" > /data/marker.txt && sync"); err != nil {
		t.Fatalf("write marker: %v\n%s", err, out)
	}
	backups := envInstance.Dyn.Resource(backupGVR).Namespace(ns)
	// Deleting a Backup runs restic forget, so wait for it while the
	// repository is still there.
	featureContentCreate(t, backups, featureContentObject("Backup", ns, gs+"-bk", map[string]any{
		"serverRef": map[string]any{"name": gs},
		"repoRef":   map[string]any{"name": secret, "key": "repo"},
		"strategy":  "restic-snapshot",
		"quiesce":   false,
	}))
	// Runs before the Backup is deleted.
	t.Cleanup(func() {
		if t.Failed() {
			featureContentDumpBackup(t, gs+"-bk")
		}
	})
	waitBackupSucceeded(t, ns, gs+"-bk", 6*time.Minute)
	if out, err := envInstance.KubectlExec(t, ns, "pod/"+gs+"-0", "rm", "/data/marker.txt"); err != nil {
		t.Fatalf("remove marker: %v\n%s", err, out)
	}
	createRestore(t, ns, gs+"-rs", gs, gs+"-bk")
	waitRestoreSucceeded(t, ns, gs+"-rs", 6*time.Minute)
	envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
		out, err := envInstance.KubectlExec(t, ns, "pod/"+gs+"-0", "cat", "/data/marker.txt")
		return err == nil && strings.Contains(out, marker), fmt.Sprintf("restored marker: %v %s", err, out)
	})
	return gs + "-bk", gs + "-rs"
}

func TestFeatureContent_ResticRepositories(t *testing.T) {
	t.Parallel()

	t.Run("S3-compatible storage", func(t *testing.T) {
		featureContentApply(t, "s3.yaml")
		featureContentDeploymentReady(t, "e2e-content-s3")
		featureContentSecret(t, "gameplane-games", &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "e2e-content-s3-repo"},
			StringData: map[string]string{
				"repo":                  "s3:http://e2e-content-s3.gameplane-system.svc:9000/e2e-content",
				"password":              "e2e-content-restic-password",
				"AWS_ACCESS_KEY_ID":     "e2e-content-access",
				"AWS_SECRET_ACCESS_KEY": "e2e-content-secret-0123456789",
			},
		})
		featureContentRoundTrip(t, "e2e-content-s3", "e2e-content-s3-repo")
	})

	t.Run("sftp with the key and known_hosts from the Secret", func(t *testing.T) {
		const host = "e2e-content-sftp.gameplane-system.svc"
		key, knownHosts := featureContentSSHServer(t, "e2e-content-sftp-keys", host)
		featureContentApply(t, "sftp.yaml")
		featureContentDeploymentReady(t, "e2e-content-sftp")
		featureContentSecret(t, "gameplane-games", &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "e2e-content-sftp-repo"},
			Data: map[string][]byte{
				"repo":           []byte("sftp:e2e@" + host + ":/repo"),
				"password":       []byte("e2e-content-restic-password"),
				"ssh-privatekey": key,
				"known_hosts":    knownHosts,
			},
		})
		featureContentRoundTrip(t, "e2e-content-sftp", "e2e-content-sftp-repo")
	})
}
