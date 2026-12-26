//go:build e2e

package e2e

import (
	"bytes"
	"net/http"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// TestStandaloneBundledDB_Lifecycle installs a panel-only release with
// api.db.driver=postgres and no connection of its own (spec 055 US1, FR-001):
// the chart creates the panel database with three copies beside the panel.
// The first administrator signs in, registers this Kind cluster, and the
// registration is still readable after the API restarts, so the data and the
// key outlive the Pod. The panel key is then rotated the way
// docs/standalone-panel.md describes for a generated Helm key, and the
// registered cluster still answers under the new key (FR-031). The cleanup
// deletes the namespace, and with it the database that `helm uninstall` keeps.
func TestStandaloneBundledDB_Lifecycle(t *testing.T) {
	requireBundledDB(t)
	p := &standalonePanel{t: t, password: recoveryRandom(t), extraSets: []string{"api.db.driver=postgres"}}
	p.install(standaloneAllowedCIDR(t))
	p.checkDeployment()
	bundledDBWaitHealthy(t, standaloneNamespace, 3, 5*time.Minute)

	p.bootstrapAdmin()
	admin := p.login()
	defer admin.Close()
	var installation struct {
		Standalone bool `json:"standalone"`
	}
	p.decode(p.expect(admin, http.MethodGet, "/admin/installation", nil, http.StatusOK), &installation)
	if !installation.Standalone {
		t.Fatal("the panel does not report a standalone install")
	}
	p.requireNoClusters(admin)

	account := standaloneRemoteAccount(t, "standalone-bundled-db-"+strconv.FormatInt(time.Now().UnixNano(), 36), true)
	p.expect(admin, http.MethodPost, "/clusters", map[string]any{
		"name": standaloneCluster, "displayName": "Kind remote",
		"kubeconfig": standaloneKubeconfig(t, "https://kubernetes.default.svc", account, false),
	}, http.StatusCreated)
	p.waitHealthy(admin)

	p.restart()
	admin.Close()
	admin = p.login()
	defer admin.Close()
	p.waitHealthy(admin)

	admin.Close()
	p.rotateKey("panel-rotated.key")
	admin = p.login()
	defer admin.Close()
	// The stored kubeconfig decrypts with the new key, or the cluster would
	// not be reached.
	p.waitHealthy(admin)

	// The administrator is a row in the bundled database, not in a file.
	cluster, err := bundledDBGet(t.Context(), standaloneNamespace)
	if err != nil {
		t.Fatal(err)
	}
	primary, _, _ := unstructured.NestedString(cluster.Object, "status", "currentPrimary")
	out, err := bundledDBQuery(t.Context(), standaloneNamespace, primary, "SELECT count(*) FROM users WHERE username = 'admin'")
	if err != nil || out != "1" {
		t.Fatalf("administrator in the database: %q (%v)", out, err)
	}
}

type rotationScope struct {
	Cluster, Namespace, RegistrationUID, NamespaceUID string
	Unknown                                           bool
}

// Keep the old and new recovery records outside the panel and its backup PVC.
type rotationCheckpoint struct {
	Version                     int
	Policy, Boundary, AuditHash string
	AuditID                     int64
	raw                         []byte
	dump                        string
	scope                       rotationScope
	originalKeyDigest           []byte
}

// Exercise the actual publisher in the maintenance pod with harmless data.
// Dropping just the final newline still delivers syntactically valid JSON.
func checkMaintenanceJSONTransfer(t *testing.T, run upgradeRun) {
	t.Helper()
	const dest = "/work/transfer-fixture.json"
	const original = "{\"state\":\"old\"}\n\n"
	const next = "{\"state\":\"new\"}\r\n\n"
	calls := 0
	unconfirmed := func(string, ...string) []byte {
		calls++
		return nil
	}
	if err := publishMaintenanceJSON(unconfirmed, dest, []byte("{")); err == nil || calls != 0 {
		t.Fatal("malformed JSON must be refused before transfer")
	}
	for _, invalid := range []string{"/work/../item.json", "/work/nested/item.json", "/work/api"} {
		if err := publishMaintenanceJSON(unconfirmed, invalid, []byte(next)); err == nil || calls != 0 {
			t.Fatal("maintenance input must stay in a JSON file directly under /work")
		}
	}
	if err := publishMaintenanceJSON(unconfirmed, dest, []byte(next)); err == nil || calls != 1 {
		t.Fatal("missing publication confirmation must fail without a retry")
	}
	check := func(want string) {
		t.Helper()
		got := run("", "python3", "-c", `import pathlib, stat, sys
fixture = pathlib.Path(sys.argv[1])
if stat.S_IMODE(fixture.stat().st_mode) != 0o600:
    raise SystemExit("unexpected maintenance input permissions")
sys.stdout.buffer.write(fixture.read_bytes())`, dest)
		if string(got) != want {
			t.Fatal("maintenance transfer changed the verified bytes")
		}
	}
	if err := publishMaintenanceJSON(run, dest, []byte(original)); err != nil {
		t.Fatal(err)
	}
	check(original)
	attempts, failures := 0, 3
	transfer := func(input string, cmd ...string) []byte {
		attempts++
		if attempts > 3 || input != next || strings.Contains(strings.Join(cmd, " "), `"state"`) {
			t.Fatal("expected bounded retries with the original input only on stdin")
		}
		if attempts > failures {
			return run(input, cmd...)
		}
		if attempts == 2 {
			return run(strings.Replace(input, "new", "bad", 1), cmd...)
		}
		return run(strings.TrimSuffix(input, "\n"), cmd...)
	}
	if err := publishMaintenanceJSON(transfer, dest, []byte(next)); err == nil || attempts != 3 {
		t.Fatalf("damaged maintenance input was not rejected after three attempts, got %d", attempts)
	}
	check(original)
	attempts, failures = 0, 1
	if err := publishMaintenanceJSON(transfer, dest, []byte(next)); err != nil || attempts < 2 {
		t.Fatalf("maintenance transfer did not recover from a short write in %d attempts: %v", attempts, err)
	}
	check(next)
}

func (p *standalonePanel) checkpointKey(template corev1.PodSpec, fileName string, previous *rotationCheckpoint) rotationCheckpoint {
	t := p.t
	t.Helper()
	api := template.Containers[0]
	cidrs := "--remote-allowed-cidrs=" + standaloneAllowedCIDR(t)
	if api.Name != "api" || !slices.Contains(api.Args, "--standalone") || !slices.Contains(api.Args, cidrs) ||
		!slices.Contains(api.Args, "--panel-key-file=/keys/panel.key") ||
		template.AutomountServiceAccountToken == nil || *template.AutomountServiceAccountToken {
		t.Fatal("standalone maintenance requires the deployed panel's restricted remote access settings")
	}
	job := startAccessMaintenanceIn(t, standaloneNamespace, template, api.Image)
	defer job.close()
	command := func(op string, extra ...string) []string {
		return append([]string{"/work/api", "access-reset", op, "--local-admin=admin", "--standalone",
			"--namespace=" + standaloneNamespace, "--panel-key-file=/keys/" + fileName, cidrs}, extra...)
	}
	password := p.password + "\n"
	var report struct {
		Scopes []rotationScope
	}
	p.decode(job.run(password, command("dry-run")...), &report)
	if len(report.Scopes) != 1 || report.Scopes[0].Unknown || report.Scopes[0].Cluster != standaloneCluster ||
		report.Scopes[0].Namespace != standaloneGames || report.Scopes[0].RegistrationUID == "" || report.Scopes[0].NamespaceUID == "" {
		t.Fatal("standalone key did not resolve the registered cluster and game namespace")
	}
	current := rotationCheckpoint{
		scope:             report.Scopes[0],
		originalKeyDigest: job.run("", "sha256sum", "/keys/panel.key"),
	}

	verify := command("verify-recovery", "--checkpoint-file=/work/checkpoint.json")
	if previous == nil {
		checkMaintenanceJSONTransfer(t, job.run)
	} else {
		if previous.scope != current.scope || !bytes.Equal(previous.originalKeyDigest, current.originalKeyDigest) {
			t.Fatal("rotation changed the registered scope identity or the key needed by the old backup")
		}
		job.publishJSON(t, "/work/checkpoint.json", previous.raw)
		out, diagnostic, err := job.execute(password, verify...)
		if err == nil || len(out) != 0 || !strings.Contains(diagnostic, "recovered access or audit position differs") {
			t.Fatal("the rotated database must reject the pre-rotation checkpoint as stale")
		}
	}
	current.raw = job.run(password, command("checkpoint")...)
	p.decode(current.raw, &current)
	if current.Version != 2 || current.Boundary == "" || len(current.Policy) != 64 || current.AuditID <= 0 || len(current.AuditHash) != 64 {
		t.Fatal("invalid standalone recovery checkpoint")
	}
	if previous != nil && (previous.Policy == current.Policy || previous.Boundary != current.Boundary ||
		previous.AuditID != current.AuditID || previous.AuditHash != current.AuditHash) {
		t.Fatal("rotation must change the credential fingerprint and preserve the access boundary and audit head")
	}
	current.dump = bundledDBBackupNow(t, standaloneNamespace)
	job.publishJSON(t, "/work/checkpoint.json", current.raw)
	if !bytes.Equal(job.run(password, verify...), current.raw) {
		t.Fatal("standalone access checkpoint changed during the backup")
	}
	return current
}

// Rehearse the generated Helm key procedure with an already active database.
// Keep the existing access boundary throughout the offline maintenance window.
func (p *standalonePanel) rotateKey(fileName string) {
	t := p.t
	t.Helper()
	ctx := t.Context()
	chart := filepath.Join("..", "..", "charts", "gameplane")
	base := []string{"upgrade", standaloneRelease, chart, "--namespace", standaloneNamespace,
		"--kube-context", envInstance.Context, "--reuse-values", "--wait", "--timeout", "10m"}
	upgrade := func(stage string, args ...string) {
		t.Helper()
		if out, err := exec.CommandContext(ctx, "helm", append(base, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v: %s", stage, err, out)
		}
	}
	bundledDBScaleAPI(t, standaloneNamespace, 0)
	keyValue := "api.panelKey.fileName=" + fileName
	// Protocol 1 at zero also describes an older cutover fence. Changing
	// the key filename must not grant an exception to the checkpoint gate.
	migrationDryRun(ctx, t, append(base, "--set-string", keyValue), "rotation without a checkpoint", "The API is fenced")
	upgrade("fence standalone key rotation", "--set", "api.accessMaintenance=true", "--set-string", "api.accessResetCheckpoint=")
	deployments := envInstance.K8s.AppsV1().Deployments(standaloneNamespace)
	deployment, err := deployments.Get(ctx, "gameplane-api", metav1.GetOptions{})
	if err != nil || deployment.Spec.Replicas == nil || *deployment.Spec.Replicas != 0 ||
		deployment.Annotations["gameplane.local/access-reset-protocol"] != "pending" {
		t.Fatalf("missing standalone maintenance fence: %v", err)
	}

	before := p.checkpointKey(deployment.Spec.Template.Spec, "panel.key", nil)
	pod := *deployment.Spec.Template.Spec.DeepCopy()
	pod.RestartPolicy = corev1.RestartPolicyNever
	pod.InitContainers = nil
	var api corev1.Container
	for _, container := range pod.Containers {
		if container.Name == "api" {
			api = container
		}
	}
	if api.Name == "" {
		t.Fatal("the API Deployment has no container named api")
	}
	api.Command = []string{"/api", "rotate-panel-key", "--old-key-file=/keys/panel.key", "--new-key-file=/keys/" + fileName}
	api.Args = nil
	api.Ports = nil
	api.LivenessProbe, api.ReadinessProbe, api.StartupProbe = nil, nil, nil
	pod.Containers = []corev1.Container{api}
	ok, logs := bundledDBRunJob(t, standaloneNamespace, "rotate-panel-key", batchv1.JobSpec{
		BackoffLimit: new(int32),
		Template: corev1.PodTemplateSpec{
			// Reach PostgreSQL without selecting this Job as a serving API.
			ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app.kubernetes.io/name": bundledDBBackupJob}},
			Spec:       pod,
		},
	})
	if !ok {
		t.Fatalf("rotate-panel-key failed: %s", logs)
	}

	after := p.checkpointKey(deployment.Spec.Template.Spec, fileName, &before)
	files := bundledDBBackupFiles(t, standaloneNamespace)
	if before.dump == after.dump || !slices.Contains(files, before.dump) || !slices.Contains(files, after.dump) {
		t.Fatal("rotation must retain separate backups for both keys")
	}
	migrationDryRun(ctx, t, append(base, "--set", "api.accessMaintenance=false", "--set-string", keyValue,
		"--set-string", "api.accessResetCheckpoint=fresh"), "reuse fresh for a rotated key", "The API is fenced")
	upgrade("upgrade to the rotated key", "--set", "api.accessMaintenance=false", "--set-string", keyValue,
		"--set-string", "api.accessResetCheckpoint="+after.Policy)
	p.checkDeployment()
	deployment, err = deployments.Get(ctx, "gameplane-api", metav1.GetOptions{})
	if err != nil || deployment.Status.ReadyReplicas != 1 || deployment.Annotations["gameplane.local/access-reset-protocol"] != "1" ||
		!slices.Contains(deployment.Spec.Template.Spec.Containers[0].Args, "--panel-key-file=/keys/"+fileName) {
		t.Fatalf("Helm did not reopen the standalone API with the rotated key: %v", err)
	}
}
