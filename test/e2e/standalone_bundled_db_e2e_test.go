//go:build e2e

package e2e

import (
	"net/http"
	"os/exec"
	"path/filepath"
	"strconv"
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

	p.rotateKey("panel-rotated.key")
	admin.Close()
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

// rotateKey rotates the panel key of a Helm install with a generated key: the
// API is stopped, a Job with the API's own database settings and key volume
// runs `rotate-panel-key` into fileName, and the release is upgraded to that
// file, which starts the API again.
func (p *standalonePanel) rotateKey(fileName string) {
	t := p.t
	t.Helper()
	ctx := t.Context()
	deployment, err := envInstance.K8s.AppsV1().Deployments(standaloneNamespace).Get(ctx, "gameplane-api", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get the API Deployment: %v", err)
	}
	bundledDBScaleAPI(t, standaloneNamespace, 0)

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
			// The API's labels: the database's NetworkPolicy lets these in.
			ObjectMeta: metav1.ObjectMeta{Labels: deployment.Spec.Template.Labels},
			Spec:       pod,
		},
	})
	if !ok {
		t.Fatalf("rotate-panel-key failed: %s", logs)
	}

	chart := filepath.Join("..", "..", "charts", "gameplane")
	cmd := exec.CommandContext(ctx, "helm", "upgrade", standaloneRelease, chart,
		"--namespace", standaloneNamespace, "--kube-context", envInstance.Context,
		"--reuse-values", "--set", "api.panelKey.fileName="+fileName, "--wait", "--timeout", "10m")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("upgrade to the rotated key: %v: %s", err, out)
	}
	bundledDBScaleAPI(t, standaloneNamespace, 1)
}
