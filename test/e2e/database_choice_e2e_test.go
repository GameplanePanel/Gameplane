//go:build e2e

package e2e

import (
	"context"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/utils/ptr"
)

const (
	databasePanelOnly = "operator.enabled=false,api.standalone=true,web.enabled=false,ingress.enabled=false,crds.autoApply.enabled=false"
	databaseCombined  = "web.enabled=false,ingress.enabled=false"
)

var bundledDatabaseObject = regexp.MustCompile(`(?m)^apiVersion: postgresql\.cnpg\.io/v1\nkind: Cluster$`)

// rendersBundledDatabase reports whether a render creates the panel database.
func rendersBundledDatabase(manifest string) bool {
	return bundledDatabaseObject.MatchString(manifest)
}

// renderDatabaseChoice renders the working-tree chart against the cluster, so
// the chart sees what namespace holds, and changes nothing. The objects a case
// puts there, and the cluster-wide ones of the suite's own release, do not
// belong to this release, so Helm is told not to refuse them.
func renderDatabaseChoice(t *testing.T, namespace, shape string, more ...string) (string, error) {
	t.Helper()
	chart, err := findRepoRel("charts/gameplane")
	if err != nil {
		t.Fatal(err)
	}
	args := append([]string{"template", "gameplane", chart, "--namespace", namespace, "--kube-context", envInstance.Context,
		"--dry-run=server", "--take-ownership", "--set-string", "image.tag=dev,api.accessResetCheckpoint=fresh", "--set", shape}, more...)
	out, err := exec.CommandContext(t.Context(), "helm", args...).CombinedOutput()
	return string(out), err
}

// databaseChoiceNamespace creates an empty namespace for one case.
func databaseChoiceNamespace(t *testing.T, name string) string {
	t.Helper()
	ctx := t.Context()
	namespaces := envInstance.K8s.CoreV1().Namespaces()
	if _, err := namespaces.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create namespace %s: %v", name, err)
	}
	t.Cleanup(func() { _ = namespaces.Delete(context.WithoutCancel(ctx), name, metav1.DeleteOptions{}) })
	return name
}

// holdSQLiteVolume creates the claim an install on SQLite leaves behind.
func holdSQLiteVolume(t *testing.T, namespace, name string) {
	t.Helper()
	claim := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: corev1.PersistentVolumeClaimSpec{
		AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
		Resources:   corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")}},
	}}
	if _, err := envInstance.K8s.CoreV1().PersistentVolumeClaims(namespace).Create(t.Context(), claim, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create the SQLite volume: %v", err)
	}
}

// holdBundledDatabase creates the Cluster object of the panel database. No
// node matches its selector, so no copy starts.
func holdBundledDatabase(t *testing.T, namespace string) {
	t.Helper()
	cluster := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "postgresql.cnpg.io/v1", "kind": "Cluster",
		"metadata": map[string]any{"name": bundledDBName, "namespace": namespace},
		"spec": map[string]any{
			"instances": int64(1),
			// The chart's own default. Without it CloudNativePG picks a newer
			// PostgreSQL, and the chart refuses to go back to an older one.
			"imageName": "ghcr.io/cloudnative-pg/postgresql:18-minimal-trixie",
			"storage":   map[string]any{"size": "1Gi"},
			"affinity":  map[string]any{"nodeSelector": map[string]any{"gameplane.local/e2e-no-such-node": "true"}},
		},
	}}
	if _, err := envInstance.Dyn.Resource(cnpgClusters).Namespace(namespace).Create(t.Context(), cluster, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create the database object: %v", err)
	}
}

// holdRunningPanel creates an API Deployment without Pods that was started
// with the given database driver and connection Secret.
func holdRunningPanel(t *testing.T, namespace, driver, secret string) {
	t.Helper()
	labels := map[string]string{"app.kubernetes.io/name": "gameplane-api"}
	container := corev1.Container{Name: "api", Image: "gameplane-test/api:dev", Args: []string{"--db-driver=" + driver}}
	if secret != "" {
		container.Env = []corev1.EnvVar{{Name: "GAMEPLANE_DB_DSN", ValueFrom: &corev1.EnvVarSource{
			SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: secret}, Key: "dsn"}}}}
	}
	panel := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "gameplane-api", Annotations: map[string]string{"gameplane.local/access-reset-protocol": "1"}},
		Spec: appsv1.DeploymentSpec{
			Replicas: ptr.To[int32](1), Paused: true,
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: labels}, Spec: corev1.PodSpec{Containers: []corev1.Container{container}}},
		},
	}
	if _, err := envInstance.K8s.AppsV1().Deployments(namespace).Create(t.Context(), panel, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create the running panel: %v", err)
	}
}

// TestDatabaseChoice_LiveCluster goes through the rows of
// specs/055-ha-postgres-default/contracts/database-choice.md that depend on
// what the cluster holds. It renders against the cluster and installs nothing.
func TestDatabaseChoice_LiveCluster(t *testing.T) {
	requireBundledDB(t)
	for _, shape := range []struct{ name, values string }{{"combined", databaseCombined}, {"standalone", databasePanelOnly}} {
		for _, c := range []struct {
			name    string
			prepare func(t *testing.T, ns string)
			values  []string
			// refused lists what the message names; empty means it renders.
			refused []string
			bundled bool
			sqlite  bool
		}{
			{name: "row1", values: []string{"--set", "api.db.driver=sqlite"}, sqlite: true,
				prepare: func(t *testing.T, ns string) { holdBundledDatabase(t, ns) }},
			{name: "row3", values: []string{"--set", "api.db.driver=postgres"}, bundled: true,
				prepare: func(t *testing.T, ns string) { holdSQLiteVolume(t, ns, "gameplane-api-data") }},
			{name: "row6", refused: []string{"PostgreSQL server of its own", "api.db.driver=postgres", "api.db.existingSecret"},
				prepare: func(t *testing.T, ns string) { holdRunningPanel(t, ns, "postgres", "own-db") }},
			{name: "row7", refused: []string{"gameplane-api-data", bundledDBName, "api.db.driver"},
				prepare: func(t *testing.T, ns string) {
					holdSQLiteVolume(t, ns, "gameplane-api-data")
					holdBundledDatabase(t, ns)
				}},
			{name: "row8-volume", sqlite: true,
				prepare: func(t *testing.T, ns string) { holdSQLiteVolume(t, ns, "gameplane-api-data") }},
			{name: "row8-own-claim", sqlite: true, values: []string{"--set", "api.storage.existingClaim=my-claim"},
				prepare: func(t *testing.T, ns string) { holdSQLiteVolume(t, ns, "my-claim") }},
			{name: "row8-running", sqlite: true,
				prepare: func(t *testing.T, ns string) { holdRunningPanel(t, ns, "sqlite", "") }},
			{name: "row9", bundled: true, prepare: holdBundledDatabase},
			{name: "row10", bundled: true, prepare: func(*testing.T, string) {}},
		} {
			t.Run(shape.name+"/"+c.name, func(t *testing.T) {
				ns := databaseChoiceNamespace(t, "e2e-db-choice-"+shape.name+"-"+c.name)
				c.prepare(t, ns)
				out, err := renderDatabaseChoice(t, ns, shape.values, c.values...)
				if len(c.refused) > 0 {
					if err == nil {
						t.Fatal("the render went through")
					}
					for _, want := range c.refused {
						if !strings.Contains(out, want) {
							t.Errorf("the refusal does not mention %q: %s", want, out)
						}
					}
					return
				}
				if err != nil {
					t.Fatalf("render: %v: %s", err, out)
				}
				if got := rendersBundledDatabase(out); got != c.bundled {
					t.Errorf("renders the bundled database: %t, want %t", got, c.bundled)
				}
				if got := strings.Contains(out, "--db-driver=sqlite"); got != c.sqlite {
					t.Errorf("runs on SQLite: %t, want %t", got, c.sqlite)
				}
			})
		}
	}

	// An own server stays the database whatever else the namespace holds.
	t.Run("own-server", func(t *testing.T) {
		ns := databaseChoiceNamespace(t, "e2e-db-choice-own")
		holdRunningPanel(t, ns, "postgres", "own-db")
		out, err := renderDatabaseChoice(t, ns, databasePanelOnly, "--set", "api.db.driver=postgres,api.db.existingSecret=own-db")
		if err != nil || rendersBundledDatabase(out) || !strings.Contains(out, `name: "own-db"`) {
			t.Fatalf("an install on its own server must keep it (%v): %s", err, out)
		}
	})

	// A volume that may not be read must not count as a volume that is not
	// there: the install would get an empty database.
	t.Run("no-right-to-read-volumes", func(t *testing.T) {
		ctx := t.Context()
		ns := databaseChoiceNamespace(t, "e2e-db-choice-rights")
		holdSQLiteVolume(t, ns, "gameplane-api-data")
		if _, err := envInstance.K8s.CoreV1().ServiceAccounts(ns).Create(ctx, &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "installer"}}, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		// Everything the chart looks up except PersistentVolumeClaims.
		read := []string{"get", "list"}
		role := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: ns}, Rules: []rbacv1.PolicyRule{
			{APIGroups: []string{""}, Resources: []string{"namespaces", "secrets", "configmaps", "services", "endpoints", "nodes"}, Verbs: read},
			{APIGroups: []string{"apps", "batch", "networking.k8s.io", "discovery.k8s.io", "apiextensions.k8s.io", "postgresql.cnpg.io", "gameplane.local", "rbac.authorization.k8s.io", "admissionregistration.k8s.io"},
				Resources: []string{"*"}, Verbs: read},
		}}
		if _, err := envInstance.K8s.RbacV1().ClusterRoles().Create(ctx, role, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = envInstance.K8s.RbacV1().ClusterRoles().Delete(context.WithoutCancel(ctx), ns, metav1.DeleteOptions{})
		})
		binding := &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: ns},
			RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: ns},
			Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Namespace: ns, Name: "installer"}}}
		if _, err := envInstance.K8s.RbacV1().ClusterRoleBindings().Create(ctx, binding, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = envInstance.K8s.RbacV1().ClusterRoleBindings().Delete(context.WithoutCancel(ctx), ns, metav1.DeleteOptions{})
		})
		var out string
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			var err error
			out, err = renderDatabaseChoice(t, ns, databasePanelOnly, "--kube-as-user", "system:serviceaccount:"+ns+":installer")
			if err == nil {
				t.Fatal("the render went through without the right to read volumes")
			}
			return strings.Contains(out, `persistentvolumeclaims "gameplane-api-data" is forbidden`), out
		})
	})
}

// databaseChoicePanel installs a panel-only release that names no database.
type databaseChoicePanel struct {
	*standalonePanel
	namespace string
	base      []string
}

func newDatabaseChoicePanel(t *testing.T, namespace string) *databaseChoicePanel {
	t.Helper()
	p := newBundledDBPanel(t, namespace)
	return &databaseChoicePanel{standalonePanel: &standalonePanel{t: t, password: recoveryRandom(t)}, namespace: namespace,
		base: withoutValue(p.base, "api.db.driver=postgres")}
}

// withoutValue drops one "--set value" pair from Helm arguments.
func withoutValue(args []string, value string) []string {
	i := slices.Index(args, value)
	return slices.Concat(args[:i-1], args[i+1:])
}

func (p *databaseChoicePanel) helm(verb string, more ...string) {
	p.t.Helper()
	if out, err := exec.CommandContext(p.t.Context(), "helm", slices.Concat([]string{verb}, p.base, more)...).CombinedOutput(); err != nil {
		p.t.Fatalf("helm %s %v: %v: %s", verb, more, err, out)
	}
}

func (p *databaseChoicePanel) runsOn(driver string) {
	p.t.Helper()
	d, err := envInstance.K8s.AppsV1().Deployments(p.namespace).Get(p.t.Context(), "gameplane-api", metav1.GetOptions{})
	if err != nil {
		p.t.Fatal(err)
	}
	if args := d.Spec.Template.Spec.Containers[0].Args; !slices.Contains(args, "--db-driver="+driver) {
		p.t.Fatalf("the API runs with %v, want --db-driver=%s", args, driver)
	}
	_, err = bundledDBGet(p.t.Context(), p.namespace)
	if driver == "postgres" && err != nil {
		p.t.Fatalf("read the panel database: %v", err)
	}
	if driver == "sqlite" && !apierrors.IsNotFound(err) {
		p.t.Fatalf("a panel on SQLite got a PostgreSQL database (%v)", err)
	}
}

func (p *databaseChoicePanel) bootstrap() {
	p.t.Helper()
	if out, err := envInstance.KubectlWithStdin(p.t.Context(), p.password+"\n", "exec", "-i", "-n", p.namespace, "deploy/gameplane-api", "-c", "api", "--",
		"/api", "bootstrap-admin", "--username=admin", "--password-stdin", "--force"); err != nil {
		p.t.Fatalf("bootstrap the administrator: %v: %s", err, out)
	}
}

// TestDatabaseChoice_NewInstall installs a panel with no database value. It
// gets the bundled PostgreSQL, and an upgrade with no database value keeps it
// (spec 055 FR-001, contract rows 9 and 10). One login on its own limiter.
func TestDatabaseChoice_NewInstall(t *testing.T) {
	requireBundledDB(t)
	p := newDatabaseChoicePanel(t, "e2e-db-new")
	p.helm("install", "--create-namespace", "--set", "api.db.bundled.instances=1")
	bundledDBWaitHealthy(t, p.namespace, 1, 5*time.Minute)
	p.runsOn("postgres")
	p.bootstrap()
	p.helm("upgrade", "--set", "api.db.bundled.instances=1,api.resources.requests.memory=130Mi")
	p.runsOn("postgres")
	p.loginIn(p.namespace).Close()
}

// TestDatabaseChoice_SQLiteVolumeSurvivesUninstall uninstalls a panel on
// SQLite and installs it again with no database value. The volume Helm kept
// decides: the panel is back on SQLite with its accounts (spec 055 FR-013 and
// contract row 8). One login on its own limiter.
func TestDatabaseChoice_SQLiteVolumeSurvivesUninstall(t *testing.T) {
	requireBundledDB(t)
	ctx := t.Context()
	p := newDatabaseChoicePanel(t, "e2e-db-kept")
	p.helm("install", "--create-namespace", "--set", "api.db.driver=sqlite")
	p.runsOn("sqlite")
	p.bootstrap()
	claims := envInstance.K8s.CoreV1().PersistentVolumeClaims(p.namespace)
	before, err := claims.Get(ctx, "gameplane-api-data", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(ctx, "helm", "uninstall", p.namespace, "--namespace", p.namespace,
		"--kube-context", envInstance.Context, "--wait", "--timeout", "3m").CombinedOutput(); err != nil {
		t.Fatalf("uninstall: %v: %s", err, out)
	}
	p.helm("install")
	p.runsOn("sqlite")
	if after, err := claims.Get(ctx, "gameplane-api-data", metav1.GetOptions{}); err != nil || after.UID != before.UID {
		t.Fatalf("the SQLite volume was replaced: %v", err)
	}
	p.loginIn(p.namespace).Close()
}

// TestDatabaseChoice_WithoutCloudNativePG covers a cluster without
// CloudNativePG (spec 055 FR-010 and SC-007). A new install with no database
// value stops and names both ways on, and an own PostgreSQL server needs no
// CloudNativePG. TestStandalone_HelmPanelLifecycle does the same for SQLite in
// this cluster. It runs in the standalone bucket.
func TestDatabaseChoice_WithoutCloudNativePG(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	if _, err := envInstance.Dyn.Resource(cnpgClusters).Namespace("default").List(ctx, metav1.ListOptions{}); err == nil {
		t.Skip("CloudNativePG is installed in this cluster")
	}
	const ns = "e2e-db-own-server"
	databaseChoiceNamespace(t, ns)
	out, err := renderDatabaseChoice(t, ns, databasePanelOnly)
	if err == nil {
		t.Fatal("a new install went through without CloudNativePG")
	}
	for _, want := range []string{"needs CloudNativePG 1.30 or newer", "api.db.driver=sqlite"} {
		if !strings.Contains(out, want) {
			t.Errorf("the refusal does not mention %q: %s", want, out)
		}
	}

	path, err := findRepoRel("deploy/kind/postgres.yaml")
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	manifest := strings.ReplaceAll(string(fixture), "gameplane-system", ns)
	if out, err := envInstance.KubectlWithStdin(ctx, manifest, "apply", "-f", "-"); err != nil {
		t.Fatalf("start the PostgreSQL server: %v: %s", err, out)
	}
	if out, err := envInstance.Kubectl(ctx, "-n", ns, "rollout", "status", "statefulset/gameplane-postgres", "--timeout=4m"); err != nil {
		t.Fatalf("PostgreSQL server: %v: %s", err, out)
	}
	p := newDatabaseChoicePanel(t, ns)
	p.helm("install", "--set", "api.db.driver=postgres,api.db.existingSecret=gameplane-postgres")
	p.bootstrap()
	p.loginIn(ns).Close()
	users, err := envInstance.Kubectl(ctx, "-n", ns, "exec", "statefulset/gameplane-postgres", "--",
		"psql", "-U", "gameplane", "-d", "gameplane", "-tAc", "SELECT count(*) FROM users WHERE username = 'admin'")
	if err != nil || strings.TrimSpace(users) != "1" {
		t.Fatalf("administrator on the own server: %q (%v)", users, err)
	}
}
