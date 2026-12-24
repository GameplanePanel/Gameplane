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

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// bundledDBAPIPod returns the name, UID and restart count of the one API Pod.
func bundledDBAPIPod(t *testing.T) (string, string, int32) {
	t.Helper()
	pods, err := envInstance.K8s.CoreV1().Pods(bundledDBNamespace).List(t.Context(), metav1.ListOptions{LabelSelector: "app.kubernetes.io/name=gameplane-api"})
	if err != nil || len(pods.Items) != 1 {
		t.Fatalf("list API Pods: %v (found %d, want 1)", err, len(pods.Items))
	}
	var restarts int32
	for _, status := range pods.Items[0].Status.ContainerStatuses {
		restarts += status.RestartCount
	}
	return pods.Items[0].Name, string(pods.Items[0].UID), restarts
}

// TestBundledDB_UninstallKeepsDatabase uninstalls the release and installs it
// again with the same values. The database, its volumes and the login Secret
// stay, and the new install finds the same users (spec 055 FR-017). It runs
// last in its bucket: the API Pod and every port-forward are replaced.
func TestBundledDB_UninstallKeepsDatabase(t *testing.T) {
	requireBundledDB(t)
	ctx := t.Context()
	bundledDBWaitHealthy(t, bundledDBNamespace, 3, 5*time.Minute)
	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	admin := envInstance.APIClient(t, adminUsername, adminPassword)
	username, _, _ := envInstance.CreateUser(t, admin, "viewer", "bdb-kept")
	admin.Close()

	chart, err := findRepoRel("charts/gameplane")
	if err != nil {
		t.Fatal(err)
	}
	helm := func(args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(ctx, "helm", append(args, "--kube-context", envInstance.Context, "--namespace", bundledDBNamespace)...).CombinedOutput()
		if err != nil {
			t.Fatalf("helm %s: %v: %s", args[0], err, out)
		}
		return string(out)
	}
	values := filepath.Join(t.TempDir(), "values.yaml")
	if err := os.WriteFile(values, []byte(helm("get", "values", "gameplane", "--output", "yaml")), 0o600); err != nil {
		t.Fatal(err)
	}
	before, err := bundledDBGet(ctx, bundledDBNamespace)
	if err != nil {
		t.Fatal(err)
	}

	helm("uninstall", "gameplane", "--wait", "--timeout", "5m")
	after, err := bundledDBGet(ctx, bundledDBNamespace)
	if err != nil {
		t.Fatalf("the database is gone after uninstall: %v", err)
	}
	if after.GetUID() != before.GetUID() {
		t.Fatal("the database was replaced by uninstall")
	}
	claims, err := envInstance.K8s.CoreV1().PersistentVolumeClaims(bundledDBNamespace).List(ctx, metav1.ListOptions{LabelSelector: "cnpg.io/cluster=" + bundledDBName})
	if err != nil || len(claims.Items) != 3 {
		t.Fatalf("database volumes after uninstall: %d, want 3 (%v)", len(claims.Items), err)
	}
	if _, err := envInstance.K8s.CoreV1().Secrets(bundledDBNamespace).Get(ctx, bundledDBName+"-app", metav1.GetOptions{}); err != nil {
		t.Fatalf("login Secret after uninstall: %v", err)
	}
	if _, err := envInstance.K8s.AppsV1().Deployments(bundledDBNamespace).Get(ctx, "gameplane-api", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("API Deployment after uninstall: %v", err)
	}

	helm("install", "gameplane", chart, "--values", values, "--wait", "--timeout", "8m")
	again, err := bundledDBGet(ctx, bundledDBNamespace)
	if err != nil || again.GetUID() != before.GetUID() {
		t.Fatalf("the new install did not keep the database: %v", err)
	}
	bundledDBWaitHealthy(t, bundledDBNamespace, 3, 5*time.Minute)
	// The administrator created before the uninstall signs in without a new
	// bootstrap, and the user is still there.
	admin = envInstance.APIClient(t, adminUsername, adminPassword)
	defer admin.Close()
	out, err := bundledDBQuery(ctx, bundledDBNamespace, bundledDBPrimary(t), "SELECT count(*) FROM users WHERE username = '"+username+"'")
	if err != nil || out != "1" {
		t.Fatalf("user %s after the new install: %q (%v)", username, out, err)
	}
}

// TestBundledDB_MissingCloudNativePG asks for the bundled database on a
// cluster without CloudNativePG. The install stops before it creates anything
// and says what to do (spec 055 FR-010). It runs in the standalone bucket,
// whose cluster has no CloudNativePG.
func TestBundledDB_MissingCloudNativePG(t *testing.T) {
	ctx := t.Context()
	if _, err := envInstance.Dyn.Resource(cnpgClusters).Namespace("default").List(ctx, metav1.ListOptions{}); err == nil {
		t.Skip("CloudNativePG is installed in this cluster")
	}
	const namespace, release = "e2e-bundled-db-missing", "e2e-bundled-db-missing"
	chart, err := findRepoRel("charts/gameplane")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = envInstance.K8s.CoreV1().Namespaces().Delete(context.WithoutCancel(ctx), namespace, metav1.DeleteOptions{})
	})
	out, err := exec.CommandContext(ctx, "helm", "install", release, chart,
		"--namespace", namespace, "--kube-context", envInstance.Context, "--create-namespace",
		"--set", "operator.enabled=false,api.standalone=true,web.enabled=false,ingress.enabled=false,crds.autoApply.enabled=false",
		"--set", "api.db.driver=postgres").CombinedOutput()
	if err == nil {
		t.Fatalf("the install went through without CloudNativePG: %s", out)
	}
	for _, want := range []string{"needs CloudNativePG 1.30 or newer", "api.db.driver=sqlite", "https://gameplane.net/docs/installation/#database"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("the refusal does not mention %q: %s", want, out)
		}
	}
	if status, err := exec.CommandContext(ctx, "helm", "status", release, "--namespace", namespace, "--kube-context", envInstance.Context).CombinedOutput(); err == nil {
		t.Errorf("a release was recorded: %s", status)
	}
	core := envInstance.K8s.CoreV1()
	deployments, err := envInstance.K8s.AppsV1().Deployments(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	secrets, err := core.Secrets(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	claims, err := core.PersistentVolumeClaims(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(deployments.Items)+len(secrets.Items)+len(claims.Items) != 0 {
		t.Errorf("the refused install created %d Deployments, %d Secrets and %d volumes",
			len(deployments.Items), len(secrets.Items), len(claims.Items))
	}
}
