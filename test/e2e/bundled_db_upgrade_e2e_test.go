//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

const (
	// bundledDBVersionNamespace holds the release of the version test, a
	// panel with its own database on the older PostgreSQL major version.
	bundledDBVersionNamespace = "e2e-db-version"
	bundledDBVersionRelease   = "e2e-db-version"
	// bundledDBOtherImage is another image of PostgreSQL 18 than the chart's:
	// moving to it and back is what a patch update of the chart does.
	bundledDBOtherImage = "ghcr.io/cloudnative-pg/postgresql:18.7-standard-trixie"
)

// bundledDBSetImage sets the image of the main release's database and waits
// until every copy runs it and the database is healthy again.
func bundledDBSetImage(t *testing.T, image string) {
	t.Helper()
	ctx := t.Context()
	patch := `{"spec":{"imageName":"` + image + `"}}`
	if _, err := envInstance.Dyn.Resource(cnpgClusters).Namespace(bundledDBNamespace).Patch(ctx, bundledDBName, types.MergePatchType, []byte(patch), metav1.PatchOptions{}); err != nil {
		t.Fatalf("set the database image to %s: %v", image, err)
	}
	envInstance.Eventually(t, 10*time.Minute, func() (bool, string) {
		pods := bundledDBPods(t, bundledDBNamespace)
		for _, pod := range pods {
			if pod.Spec.Containers[0].Image != image {
				return false, pod.Name + " still runs " + pod.Spec.Containers[0].Image
			}
		}
		return len(pods) == 3, "not three database Pods"
	})
	bundledDBWaitHealthy(t, bundledDBNamespace, 3, 5*time.Minute)
}

// TestBundledDB_ImageUpdate replaces the image of the three copies by another
// one of the same PostgreSQL major version, and back, while users are
// created: CloudNativePG updates the copies one by one and then switches the
// main copy over. No confirmed user may be lost (spec 055 US6, FR-025).
func TestBundledDB_ImageUpdate(t *testing.T) {
	requireBundledDB(t)
	ctx := t.Context()
	bundledDBWaitHealthy(t, bundledDBNamespace, 3, 5*time.Minute)
	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	admin := envInstance.APIClient(t, adminUsername, adminPassword)
	defer admin.Close()
	stable := bundledDBServiceClient(t, admin)

	cluster, err := bundledDBGet(ctx, bundledDBNamespace)
	if err != nil {
		t.Fatal(err)
	}
	pinned, _, _ := unstructured.NestedString(cluster.Object, "spec", "imageName")
	if !strings.Contains(pinned, ":18.") {
		t.Fatalf("the database runs %s; this test needs PostgreSQL 18", pinned)
	}

	const prefix = "bdb-image"
	writer := startBundledDBWriter(t, stable, prefix)
	writer.waitForWrites(t, 5, time.Minute)
	writer.resetLongest()
	for _, image := range []string{bundledDBOtherImage, pinned} {
		bundledDBSetImage(t, image)
		writer.waitForWrites(t, 5, 2*time.Minute)
		t.Logf("image %s: writes stopped for at most %s", image, writer.resetLongest().Round(time.Second))
	}
	writer.verifyStored(t, prefix)
}

// Check both the desired and observed state. A newly created database must
// never see a serving API before the old database has been restored and verified.
func bundledDBPanelState(t *testing.T, ns string, replicas int32) corev1.PodSpec {
	t.Helper()
	ctx := t.Context()
	protocol := "pending"
	if replicas > 0 {
		protocol = "1"
	}
	var template corev1.PodSpec
	envInstance.Eventually(t, time.Minute, func() (bool, string) {
		d, err := envInstance.K8s.AppsV1().Deployments(ns).Get(ctx, "gameplane-api", metav1.GetOptions{})
		if err != nil || d.Spec.Replicas == nil || *d.Spec.Replicas != replicas ||
			d.Annotations["gameplane.local/access-reset-protocol"] != protocol {
			t.Fatalf("expected %d API replicas and protocol %s: %v", replicas, protocol, err)
		}
		if replicas == 0 {
			pods, err := envInstance.K8s.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: "app.kubernetes.io/name=gameplane-api"})
			if err != nil {
				t.Fatalf("list API Pods: %v", err)
			}
			for _, pod := range pods.Items {
				// Completed Jobs may have borrowed the API label.
				if pod.Status.Phase != corev1.PodSucceeded && pod.Status.Phase != corev1.PodFailed {
					t.Fatalf("API Pod %s is still present during maintenance", pod.Name)
				}
			}
		}
		// Helm can finish while the Deployment controller is still reporting
		// the previous generation. Allow only the status fields to catch up.
		template = d.Spec.Template.Spec
		settled := d.Status.ObservedGeneration == d.Generation && d.Status.Replicas == replicas &&
			d.Status.ReadyReplicas == replicas && d.Status.AvailableReplicas == replicas && d.Status.UpdatedReplicas == replicas
		return settled, fmt.Sprintf("waiting for %d API replicas at generation %d: %+v", replicas, d.Generation, d.Status)
	})
	return template
}

// The runner holds the original checkpoint and key fingerprint independently
// of the replacement database and the backup volume. Never refresh them from
// the restored database. Return only the verified policy digest to Helm.
type bundledDBVersionEvidence struct {
	checkpoint, keyDigest []byte
}

func (e *bundledDBVersionEvidence) verify(p *standalonePanel, backup bool) (policy, dump string) {
	t := p.t
	t.Helper()
	const ns = bundledDBVersionNamespace
	template := bundledDBPanelState(t, ns, 0)
	api := template.Containers[0]
	if api.Name != "api" || !slices.Contains(api.Args, "--standalone") ||
		!slices.Contains(api.Args, "--panel-key-file=/keys/panel.key") ||
		template.AutomountServiceAccountToken == nil || *template.AutomountServiceAccountToken {
		t.Fatal("expected a standalone panel with its original key and no Kubernetes token")
	}
	maintenance := startAccessMaintenanceIn(t, ns, template, api.Image)
	defer maintenance.close()
	run := func(op string, extra ...string) []byte {
		return maintenance.run(p.password+"\n", append([]string{"/work/api", "access-reset", op, "--local-admin=admin",
			"--standalone", "--namespace=" + ns, "--panel-key-file=/keys/panel.key"}, extra...)...)
	}
	key := maintenance.run("", "sha256sum", "/keys/panel.key")
	if e.checkpoint == nil {
		if !backup {
			t.Fatal("cannot reopen the panel without the original checkpoint")
		}
		e.keyDigest = key
		e.checkpoint = run("checkpoint")
	}
	if !bytes.Equal(e.keyDigest, key) {
		t.Fatal("the panel key needed by the original PostgreSQL backup changed")
	}
	if backup {
		dump = bundledDBBackupNow(t, ns)
	}
	maintenance.run(string(e.checkpoint), "sh", "-ec", "umask 077; cat > /work/checkpoint.json")
	verified := run("verify-recovery", "--checkpoint-file=/work/checkpoint.json")
	if !bytes.Equal(verified, e.checkpoint) {
		t.Fatal("the access policy or audit head changed across the PostgreSQL move")
	}
	var checkpoint struct {
		Version                     int
		Boundary, Policy, AuditHash string
		AuditID                     int64
	}
	p.decode(verified, &checkpoint)
	digest, err := hex.DecodeString(checkpoint.Policy)
	if checkpoint.Version != 2 || checkpoint.Boundary == "" || checkpoint.AuditID <= 0 ||
		len(checkpoint.AuditHash) != 64 || err != nil || len(digest) != 32 {
		t.Fatal("incomplete PostgreSQL recovery checkpoint")
	}
	return checkpoint.Policy, dump
}

// TestBundledDB_PostgresVersion moves a database from PostgreSQL 17 to 18
// (spec 055 US6, FR-024 and FR-026). The version changes only on request: an
// upgrade that names no version keeps it, and a render that cannot see the
// cluster and carries the chart's newer default is refused by the admission
// policy. After the move the data is the same, a later upgrade stays on 18, a
// lower version stops the upgrade, and the way back is a new database on 17
// with the backup taken before the move.
func TestBundledDB_PostgresVersion(t *testing.T) {
	requireBundledDB(t)
	ctx := t.Context()
	const ns = bundledDBVersionNamespace
	tag := envInstance.Tag
	if tag == "" {
		tag = "e2e"
	}
	chart, err := findRepoRel("charts/gameplane")
	if err != nil {
		t.Fatal(err)
	}
	base := []string{bundledDBVersionRelease, chart, "--namespace", ns, "--kube-context", envInstance.Context,
		"--set", "image.registry=gameplane-test,image.tag=" + tag + ",operator.enabled=false,api.standalone=true,web.enabled=false,ingress.enabled=false,crds.autoApply.enabled=false",
		"--set", "api.db.driver=postgres"}
	helm := func(verb string, more ...string) (string, error) {
		out, err := exec.CommandContext(ctx, "helm", append(append([]string{verb}, base...), more...)...).CombinedOutput()
		return string(out), err
	}
	mustHelm := func(verb string, more ...string) string {
		t.Helper()
		out, err := helm(verb, more...)
		if err != nil {
			t.Fatalf("helm %s %v: %v: %s", verb, more, err, out)
		}
		return out
	}
	t.Cleanup(func() {
		if t.Failed() && os.Getenv("GITHUB_ACTIONS") == "true" {
			return // kept for the workflow's failure dump
		}
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
		defer cancel()
		_ = exec.CommandContext(cctx, "helm", "uninstall", bundledDBVersionRelease, "--namespace", ns,
			"--kube-context", envInstance.Context, "--wait", "--timeout", "2m").Run()
		_ = envInstance.K8s.CoreV1().Namespaces().Delete(cctx, ns, metav1.DeleteOptions{})
	})
	clusters := envInstance.Dyn.Resource(cnpgClusters).Namespace(ns)
	state := func() (image, major, requested, primary string) {
		t.Helper()
		cluster, err := clusters.Get(ctx, bundledDBName, metav1.GetOptions{})
		if err != nil {
			t.Fatalf("get the database: %v", err)
		}
		image, _, _ = unstructured.NestedString(cluster.Object, "spec", "imageName")
		primary, _, _ = unstructured.NestedString(cluster.Object, "status", "currentPrimary")
		annotations := cluster.GetAnnotations()
		return image, annotations["gameplane.local/postgres-major"], annotations["gameplane.local/requested-major"], primary
	}
	query := func(sql string) string {
		t.Helper()
		var out string
		envInstance.Eventually(t, 5*time.Minute, func() (bool, string) {
			_, _, _, primary := state()
			var err error
			out, err = bundledDBQuery(ctx, ns, primary, sql)
			return err == nil, "query on " + primary + ": " + out
		})
		return out
	}
	const users = "SELECT md5(string_agg(username || ':' || pw_hash || ':' || role, ',' ORDER BY id)) FROM users"

	// A database on PostgreSQL 17, with an administrator and a backup.
	mustHelm("install", "--create-namespace", "--set", "api.db.bundled.postgresVersion=17", "--wait", "--timeout", "10m")
	bundledDBWaitHealthy(t, ns, 3, 5*time.Minute)
	panel := &standalonePanel{t: t, password: recoveryRandom(t)}
	if out, err := envInstance.KubectlWithStdin(ctx, panel.password+"\n",
		"exec", "-i", "-n", ns, "deploy/gameplane-api", "-c", "api", "--",
		"/api", "bootstrap-admin", "--username=admin", "--password-stdin", "--force"); err != nil {
		t.Fatalf("bootstrap the administrator: %v: %s", err, out)
	}
	before := query(users)
	if version := query("SHOW server_version_num"); !strings.HasPrefix(version, "17") {
		t.Fatalf("server_version_num = %s, want PostgreSQL 17", version)
	}
	// Record a real audit event and avoid putting a live session in the dump.
	signIn := func() {
		t.Helper()
		client := panel.loginIn(ns)
		defer client.Close()
		panel.expect(client, http.MethodPost, "/auth/logout", nil, http.StatusNoContent)
	}
	signIn()
	if query("SELECT count(*) FROM sessions") != "0" {
		t.Fatal("a live session would survive in the pre-move backup")
	}

	// An upgrade that names no version keeps 17, though the chart's default is 18.
	mustHelm("upgrade", "--wait", "--timeout", "10m")
	if image, major, requested, _ := state(); !strings.Contains(image, ":17.") || major != "17" || requested != "" {
		t.Fatalf("after an upgrade without a version: image %s, major %q, requested %q", image, major, requested)
	}
	// A render that cannot see the cluster carries the default, 18, without
	// the mark that somebody asked for it. Applying it is refused.
	offline := filepath.Join(t.TempDir(), "database.yaml")
	rendered := mustHelm("template", "--api-versions", "postgresql.cnpg.io/v1", "--api-versions", "postgresql.cnpg.io/v1/DatabaseRole",
		"--set", "api.accessMaintenance=true", "--show-only", "templates/database.yaml")
	if !strings.Contains(rendered, ":18.") {
		t.Fatalf("the offline render does not carry PostgreSQL 18:\n%s", rendered)
	}
	if err := os.WriteFile(offline, []byte(rendered), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := envInstance.Kubectl(ctx, "apply", "-f", offline); err == nil || !strings.Contains(out, "only when api.db.bundled.postgresVersion asks for it") {
		t.Fatalf("an offline render with another major version was not refused: %v: %s", err, out)
	}
	if image, _, _, _ := state(); !strings.Contains(image, ":17.") {
		t.Fatalf("the refused render changed the image to %s", image)
	}

	// Keep the deployed major until requested. Use the same maintenance
	// revision for the move and for the later replacement on the old major.
	maintenance := func(version string) {
		t.Helper()
		args := []string{"--set", "api.accessMaintenance=true", "--set-string", "api.accessResetCheckpoint=", "--wait", "--timeout", "10m"}
		if version != "" {
			args = append(args, "--set", "api.db.bundled.postgresVersion="+version)
		}
		mustHelm("upgrade", args...)
		bundledDBPanelState(t, ns, 0)
	}
	var evidence bundledDBVersionEvidence
	bundledDBScaleAPI(t, ns, 0)
	maintenance("")
	_, preMove := evidence.verify(panel, true)
	// bundledDBBackupNow accepts only the chart's timestamped dump names.
	checksum := func() string {
		t.Helper()
		fields := strings.Fields(bundledDBOnVolume(t, ns, "sha256sum /backups/"+preMove))
		if len(fields) != 2 || len(fields[0]) != 64 || fields[1] != "/backups/"+preMove {
			t.Fatal("could not identify the original PostgreSQL 17 dump")
		}
		return fields[0]
	}
	original := checksum()

	// The move, on request.
	start := time.Now()
	maintenance("18")
	envInstance.Eventually(t, 10*time.Minute, func() (bool, string) {
		_, _, _, primary := state()
		version, err := bundledDBQuery(ctx, ns, primary, "SHOW server_version_num")
		return err == nil && strings.HasPrefix(version, "18"), "server_version_num: " + version
	})
	t.Logf("PostgreSQL 18 answers %s after the upgrade started", time.Since(start).Round(time.Second))
	bundledDBWaitHealthy(t, ns, 3, 10*time.Minute)
	t.Logf("three copies back %s after the upgrade started", time.Since(start).Round(time.Second))
	if after := query(users); after != before {
		t.Fatalf("users differ after the move: %s, before %s", after, before)
	}
	query("ANALYZE")

	// A later upgrade without the value stays on 18, and a lower one stops.
	// Keep the API down even on 18 so startup tasks cannot advance the
	// audit chain or change the credentials covered by the original dump.
	maintenance("")
	if image, major, requested, _ := state(); !strings.Contains(image, ":18.") || major != "18" || requested != "" {
		t.Fatalf("after a later upgrade without a version: image %s, major %q, requested %q", image, major, requested)
	}
	if out, err := helm("upgrade", "--set", "api.accessMaintenance=true", "--set", "api.db.bundled.postgresVersion=17"); err == nil || !strings.Contains(out, "PostgreSQL cannot go back") {
		t.Fatalf("an upgrade to a lower version was not stopped: %v: %s", err, out)
	}

	// The way back. Preserve a second backup, prove there are no later
	// decisions to reconcile and confirm the older dump before deleting
	// the test database. Keep the API down across the empty replacement.
	_, safety := evidence.verify(panel, true)
	if safety == preMove || checksum() != original {
		t.Fatal("missing separate backups for the two PostgreSQL versions")
	}
	previous, err := clusters.Get(ctx, bundledDBName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	uid := previous.GetUID()
	bundledDBPanelState(t, ns, 0)
	if err := clusters.Delete(ctx, bundledDBName, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}}); err != nil {
		t.Fatal(err)
	}
	claims := envInstance.K8s.CoreV1().PersistentVolumeClaims(ns)
	envInstance.Eventually(t, 5*time.Minute, func() (bool, string) {
		if _, err := clusters.Get(ctx, bundledDBName, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			return false, "the database is still there"
		}
		if err := claims.DeleteCollection(ctx, metav1.DeleteOptions{}, metav1.ListOptions{LabelSelector: "cnpg.io/cluster=" + bundledDBName}); err != nil {
			return false, err.Error()
		}
		left, err := claims.List(ctx, metav1.ListOptions{LabelSelector: "cnpg.io/cluster=" + bundledDBName})
		return err == nil && len(left.Items) == 0, "database volumes are still there"
	})
	maintenance("17")
	bundledDBWaitHealthy(t, ns, 3, 10*time.Minute)
	bundledDBPanelState(t, ns, 0)
	replacement, err := clusters.Get(ctx, bundledDBName, metav1.GetOptions{})
	if err != nil || replacement.GetUID() == uid {
		t.Fatalf("expected a replacement database: %v", err)
	}
	if query("SELECT to_regclass('public.users') IS NULL AND to_regclass('public.access_reset_state') IS NULL") != "t" {
		t.Fatal("the replacement database was initialized before restore")
	}
	if checksum() != original {
		t.Fatal("the retained PostgreSQL 17 backup changed during replacement")
	}
	// The backup from before the move by name: a nightly one written during
	// the test would be newer.
	named := func(spec *batchv1.JobSpec) {
		for i := range spec.Template.Spec.Containers {
			for j := range spec.Template.Spec.Containers[i].Env {
				if spec.Template.Spec.Containers[i].Env[j].Name == "BACKUP" {
					spec.Template.Spec.Containers[i].Env[j].Value = preMove
				}
			}
		}
	}
	if ok, logs := bundledDBJob(t, ns, bundledDBRestoreJob, "bundled-db-restore-now", named); !ok || !strings.Contains(logs, "restored /backups/"+preMove) {
		t.Fatalf("restore on the way back failed:\n%s", logs)
	}
	bundledDBPanelState(t, ns, 0)
	if version := query("SHOW server_version_num"); !strings.HasPrefix(version, "17") {
		t.Fatalf("server_version_num after the way back = %s, want PostgreSQL 17", version)
	}
	if after := query(users); after != before {
		t.Fatalf("users differ after the way back: %s, before %s", after, before)
	}
	if query("SELECT count(*) FROM sessions") != "0" {
		t.Fatal("the restored database unexpectedly contains live sessions")
	}
	files := bundledDBBackupFiles(t, ns)
	if !slices.Contains(files, preMove) || !slices.Contains(files, safety) {
		t.Fatal("restore removed one of the two retained backups")
	}
	policy, _ := evidence.verify(panel, false)
	mustHelm("upgrade", "--set", "api.accessMaintenance=false", "--set-string", "api.accessResetCheckpoint="+policy, "--wait", "--timeout", "10m")
	bundledDBPanelState(t, ns, 1)
	signIn()
}

// TestBundledDB_CloudNativePGUpgrade upgrades CloudNativePG from the previous
// supported version, which the bundled-db profile installs, to the version
// the project pins, while users are created. CloudNativePG then restarts the
// copies one by one. No confirmed user may be lost (spec 055 US6, FR-025).
func TestBundledDB_CloudNativePGUpgrade(t *testing.T) {
	requireBundledDB(t)
	ctx := t.Context()
	script, err := findRepoRel("deploy/kind/cnpg.sh")
	if err != nil {
		t.Fatal(err)
	}
	run := func(env []string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "bash", append([]string{script}, args...)...)
		cmd.Env = append(os.Environ(), env...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("cnpg.sh %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	pinned := run(nil, "version")
	operator := func() *appsv1.Deployment {
		t.Helper()
		deployments, err := envInstance.K8s.AppsV1().Deployments("cnpg-system").List(ctx, metav1.ListOptions{LabelSelector: "app.kubernetes.io/name=cloudnative-pg"})
		if err != nil || len(deployments.Items) != 1 {
			t.Fatalf("CloudNativePG Deployment: %v (found %d)", err, len(deployments.Items))
		}
		return &deployments.Items[0]
	}
	if image := operator().Spec.Template.Spec.Containers[0].Image; strings.HasSuffix(image, ":"+pinned) {
		t.Skipf("CloudNativePG already runs %s: this cluster was not started on the previous version", pinned)
	}

	bundledDBWaitHealthy(t, bundledDBNamespace, 3, 5*time.Minute)
	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	admin := envInstance.APIClient(t, adminUsername, adminPassword)
	defer admin.Close()
	stable := bundledDBServiceClient(t, admin)
	const prefix = "bdb-operator"
	writer := startBundledDBWriter(t, stable, prefix)
	writer.waitForWrites(t, 5, time.Minute)
	writer.resetLongest()

	run([]string{"KUBECONFIG=" + bundledDBKubeconfig(t)}, "install")
	if image := operator().Spec.Template.Spec.Containers[0].Image; !strings.HasSuffix(image, ":"+pinned) {
		t.Fatalf("CloudNativePG runs %s after the upgrade, want %s", image, pinned)
	}
	// Every copy is replaced under the new version. CloudNativePG updates the
	// cnpg.io/operatorVersion annotation on the old Pods before it replaces
	// them, so look at the image its init container runs instead.
	envInstance.Eventually(t, 15*time.Minute, func() (bool, string) {
		pods := bundledDBPods(t, bundledDBNamespace)
		for _, pod := range pods {
			if image := bundledDBBootstrapImage(pod); !strings.HasSuffix(image, ":"+pinned) {
				return false, fmt.Sprintf("%s was started by CloudNativePG image %q, want %s", pod.Name, image, pinned)
			}
		}
		return len(pods) == 3, "not three database Pods"
	})
	bundledDBWaitHealthy(t, bundledDBNamespace, 3, 5*time.Minute)
	writer.waitForWrites(t, 5, 2*time.Minute)
	t.Logf("CloudNativePG upgrade: writes stopped for at most %s", writer.resetLongest().Round(time.Second))
	writer.verifyStored(t, prefix)
}

// bundledDBBootstrapImage returns the CloudNativePG image that started a
// database Pod, or "" when the Pod has no such init container.
func bundledDBBootstrapImage(pod corev1.Pod) string {
	for _, c := range pod.Spec.InitContainers {
		if c.Name == "bootstrap-controller" {
			return c.Image
		}
	}
	return ""
}

// A Ready Pod can still report the result of a probe made before a
// switchover. A sign-in writes a session, so wait for a current API ping
// and a writable primary with a standby that can acknowledge the commit.
func waitBundledDBSessionWrites(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	port, stop := envInstance.PortForward(t, bundledDBNamespace, "svc/gameplane-api", 80)
	defer stop()
	probe := &APIClient{BaseURL: fmt.Sprintf("http://127.0.0.1:%d", port), HTTP: &http.Client{Timeout: 5 * time.Second}}
	envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
		api, err := envInstance.K8s.AppsV1().Deployments(bundledDBNamespace).Get(ctx, "gameplane-api", metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		if api.Status.ReadyReplicas == 0 || api.Status.ReadyReplicas != api.Status.Replicas {
			return false, fmt.Sprintf("API: %d of %d Pods ready", api.Status.ReadyReplicas, api.Status.Replicas)
		}
		cluster, err := bundledDBGet(ctx, bundledDBNamespace)
		if err != nil {
			return false, err.Error()
		}
		primary, _, _ := unstructured.NestedString(cluster.Object, "status", "currentPrimary")
		target, _, _ := unstructured.NestedString(cluster.Object, "status", "targetPrimary")
		if primary == "" || primary != target {
			return false, "the database is switching primary"
		}
		ready, err := bundledDBQuery(ctx, bundledDBNamespace, primary, `SELECT NOT pg_is_in_recovery()
			AND current_setting('transaction_read_only') = 'off'
			AND EXISTS (SELECT 1 FROM pg_stat_replication WHERE state='streaming' AND sync_state IN ('sync', 'quorum'))`)
		if err != nil || ready != "t" {
			return false, fmt.Sprintf("waiting for synchronous writes on %s: %s (%v)", primary, ready, err)
		}
		return haStatus(ctx, probe, "/readyz/postgres-ha", http.StatusOK)
	})
}

// TestBundledDB_RenewedCA replaces the database's certificate authority while
// the panel runs, as CloudNativePG does on its own about every 90 days, and
// then closes every connection the panel holds. The panel must open new,
// verified connections without a restart (spec 055 FR-006, quickstart 9).
//
// It stands in this file, after TestBundledDB_CloudNativePGUpgrade, because
// tests run in the order of the source: deleting the Secret gives the
// authority a new key, and only CloudNativePG 1.31 issues the server
// certificate again for it. Version 1.30, which the cluster starts on, looks
// at the expiry date alone; that is enough for its own renewal, where the
// authority keeps its key.
func TestBundledDB_RenewedCA(t *testing.T) {
	requireBundledDB(t)
	ctx := t.Context()
	bundledDBWaitHealthy(t, bundledDBNamespace, 3, 5*time.Minute)
	waitBundledDBSessionWrites(t)
	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	admin := envInstance.APIClient(t, adminUsername, adminPassword)
	defer admin.Close()
	stable := bundledDBServiceClient(t, admin)
	podName, podUID, restarts := bundledDBAPIPod(t)

	secrets := envInstance.K8s.CoreV1().Secrets(bundledDBNamespace)
	old, err := secrets.Get(ctx, bundledDBName+"-ca", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get CA Secret: %v", err)
	}
	oldCA := string(old.Data["ca.crt"])
	// CloudNativePG creates a new CA when the Secret is gone, and signs a new
	// server certificate with it.
	if err := secrets.Delete(ctx, bundledDBName+"-ca", metav1.DeleteOptions{}); err != nil {
		t.Fatalf("delete CA Secret: %v", err)
	}
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		current, err := secrets.Get(ctx, bundledDBName+"-ca", metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return false, "CA Secret not created again yet"
		}
		if err != nil {
			return false, err.Error()
		}
		return len(current.Data["ca.crt"]) > 0 && string(current.Data["ca.crt"]) != oldCA, "CA Secret still holds the old CA"
	})
	// The server must present a certificate of the new CA before the panel's
	// connections are closed, or the check below proves nothing.
	newCA, err := secrets.Get(ctx, bundledDBName+"-ca", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	caFile := filepath.Join(t.TempDir(), "ca.crt")
	if err := os.WriteFile(caFile, newCA.Data["ca.crt"], 0o600); err != nil {
		t.Fatal(err)
	}
	envInstance.Eventually(t, 5*time.Minute, func() (bool, string) {
		server, err := secrets.Get(ctx, bundledDBName+"-server", metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		certFile := filepath.Join(t.TempDir(), "server.crt")
		if err := os.WriteFile(certFile, server.Data["tls.crt"], 0o600); err != nil {
			return false, err.Error()
		}
		verified, err := exec.CommandContext(ctx, "openssl", "verify", "-CAfile", caFile, certFile).CombinedOutput()
		return err == nil, "server certificate is not signed by the new CA yet: " + string(verified)
	})
	// Each copy loads the new server certificate. CloudNativePG 1.31 restarts
	// the copies for it, with another copy as the main one afterwards, so the
	// main copy is looked up each time below.
	time.Sleep(30 * time.Second)
	bundledDBWaitHealthy(t, bundledDBNamespace, 3, 10*time.Minute)

	// Close every connection of the panel, again and again, until a request
	// that needed a new connection succeeds. The kubelet takes about a minute
	// to update the CA file in the API Pod; until then new connections fail,
	// and that is the fail-closed half of verify-full.
	envInstance.Eventually(t, 6*time.Minute, func() (bool, string) {
		cluster, err := bundledDBGet(ctx, bundledDBNamespace)
		if err != nil {
			return false, err.Error()
		}
		primary, _, _ := unstructured.NestedString(cluster.Object, "status", "currentPrimary")
		if primary == "" {
			return false, "the database has no main copy"
		}
		out, err := bundledDBQuery(ctx, bundledDBNamespace, primary,
			"SELECT count(pg_terminate_backend(pid)) FROM pg_stat_activity WHERE usename = 'gameplane' AND pid <> pg_backend_pid()")
		if err != nil {
			return false, fmt.Sprintf("close panel connections: %v: %s", err, out)
		}
		time.Sleep(2 * time.Second)
		ok, why := haStatus(ctx, stable, "/users/me", http.StatusOK)
		if !ok {
			return false, "after closing " + out + " connections: " + why
		}
		// A new connection exists, and it is encrypted.
		fresh, err := bundledDBQuery(ctx, bundledDBNamespace, primary,
			"SELECT count(*) FROM pg_stat_ssl s JOIN pg_stat_activity a USING (pid) WHERE a.usename = 'gameplane' AND s.ssl")
		return err == nil && fresh != "0" && fresh != "", "no encrypted panel connection yet: " + fresh
	})

	nowName, nowUID, nowRestarts := bundledDBAPIPod(t)
	if nowName != podName || nowUID != podUID || nowRestarts != restarts {
		t.Fatalf("the API Pod was replaced or restarted: %s/%s/%d, was %s/%s/%d", nowName, nowUID, nowRestarts, podName, podUID, restarts)
	}
	waitBundledDBSessionWrites(t)
	_, _, id := envInstance.CreateUser(t, stable, "viewer", "bdb-renewed-ca")
	if id == "" {
		t.Fatal("no write after the CA was replaced")
	}
	bundledDBWaitHealthy(t, bundledDBNamespace, 3, 5*time.Minute)
}
