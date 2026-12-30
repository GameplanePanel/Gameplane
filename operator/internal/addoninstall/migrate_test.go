package addoninstall

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/addon"
)

const testRoleBinding = "gameplane-addon-migration"

func parseOld(t *testing.T, data string) OldValues {
	t.Helper()
	old, err := ParseOldValues([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	return old
}

func TestOldValues(t *testing.T) {
	const monitored = `"serviceMonitors":{"enabled":true,"interval":"30s","labels":{"a":"b"},"scrapeNamespaceSelector":{"matchLabels":{"c":"d"}}},"prometheusRules":{"enabled":"true","labels":{"e":"f"}}`
	const monitors = `"serviceMonitor":{"enabled":true,"labels":{"a":"b"},"scrapeNamespaceSelector":{"matchLabels":{"c":"d"}}},"prometheusRule":{"enabled":true,"labels":{"e":"f"}}`
	tests := []struct {
		name  string
		addon addon.Name
		old   string
		want  string
	}{
		{"dns", addon.DNS,
			`{"image":{"pullPolicy":"Always","digests":{"dns-hub":"sha256:1","api":"sha256:2"}},"dns":{"enabled":true,"image":"x/dns","clusterID":"home"},` + monitored + `}`,
			`{"managerImage":"x/dns","clusterID":"home","image":{"pullPolicy":"Always","digests":{"dns-hub":"sha256:1"}},` + monitors + `}`},
		{"sftp", addon.SFTP, `{"sftp":{"enabled":true,"image":"x/sftp:1","serviceType":"NodePort"}}`, `{"imageRef":"x/sftp:1","serviceType":"NodePort"}`},
		{"mcp server", addon.MCPServer, `{"mcpServer":{"enabled":true,"replicas":2}}`, `{"replicas":2}`},
		{"syslog bridge with a token", addon.AuditSyslogBridge,
			`{"webhook":{"authSecretRef":{"name":"token","key":"k"},"syslogBridge":{"enabled":true,"syslog":{"addr":"a:514"}}}}`,
			`{"authSecretRef":{"name":"token","key":"k"},"syslog":{"addr":"a:514"}}`},
		{"syslog bridge without a token", addon.AuditSyslogBridge, `{"webhook":{"authSecretRef":{"name":""},"syslogBridge":{"enabled":true}}}`, `{}`},
		{"receiver", addon.TelemetryReceiver, `{"telemetry":{"receiver":{"enabled":true,"storage":"5Gi"}},` + monitored + `}`, `{"storage":"5Gi"}`},
		{"receiver with a dashboard", addon.TelemetryReceiver,
			`{"telemetry":{"authSecretRef":{"name":"t"},"receiver":{"dashboard":{"tokenSecretRef":{"name":"d"}}}},` + monitored + `}`,
			`{"authSecretRef":{"name":"t"},"dashboard":{"tokenSecretRef":{"name":"d"}},` + monitors + `}`},
		{"monitoring", addon.Monitoring, `{"serviceMonitors":{"enabled":true,"interval":"30s"},"grafanaDashboards":{"enabled":false}}`,
			`{"serviceMonitors":{"enabled":true,"interval":"30s"},"rules":{"enabled":false},"dashboards":{"enabled":false}}`},
		{"node diagnostics", addon.NodeDiagnostics, `{"image":{"pullPolicy":"Always"},"nodeDiagnostics":{"enabled":true,"namespace":"n"}}`, `{"namespace":"n"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseOld(t, tt.old).For(tt.addon)
			if err != nil {
				t.Fatal(err)
			}
			// Through JSON, as Helm gets it.
			var gotJSON, want map[string]any
			if err := json.Unmarshal([]byte(encode(t, got)), &gotJSON); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(tt.want), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(gotJSON, want) {
				t.Fatalf("values = %v, want %v", gotJSON, want)
			}
		})
	}
	if _, err := (OldValues{}).For("grafana"); !errors.Is(err, addon.ErrUnknownName) {
		t.Fatalf("unknown add-on: %v", err)
	}
	if _, err := ParseOldValues([]byte(`{"dns":true}`)); err == nil {
		t.Fatal("a block that is no map was read")
	}
}

func TestLoadMigration(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := LoadMigration(dir); err == nil {
		t.Fatal("a folder without the old settings was read")
	}
	for name, data := range map[string]string{migrationValuesKey: `{"sftp":{"enabled":true}}`, "sftp": "pending", "monitoring": "pending"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old, pending, err := LoadMigration(dir)
	if err != nil || !slices.Equal(pending, []addon.Name{addon.SFTP, addon.Monitoring}) || old.SFTP == nil {
		t.Fatalf("migration = %v, pending %v, %v", old, pending, err)
	}
	if err := os.WriteFile(filepath.Join(dir, migrationValuesKey), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadMigration(dir); err == nil {
		t.Fatal("broken settings were read")
	}
}

// migrationOf is a migration of these add-ons with its Secret and its rights.
func migrationOf(t *testing.T, helm Helm, pending []addon.Name, objects ...runtime.Object) *Migration {
	t.Helper()
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: MigrationSecret, Namespace: testNamespace}, Data: map[string][]byte{migrationValuesKey: []byte("{}")}}
	for _, n := range pending {
		secret.Data[string(n)] = []byte("pending")
	}
	binding := &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: testRoleBinding}}
	return &Migration{
		Installer: newInstaller(t, helm, append(objects, secret, binding)...),
		Old:       parseOld(t, `{"sftp":{"enabled":true,"serviceType":"NodePort"}}`),
		Pending:   pending, RoleBinding: testRoleBinding, Retry: time.Millisecond,
	}
}

func requireNoRights(t *testing.T, m *Migration) {
	t.Helper()
	if _, err := m.Installer.Client.RbacV1().ClusterRoleBindings().Get(t.Context(), testRoleBinding, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("the rights are still there: %v", err)
	}
}

func TestMigration(t *testing.T) {
	helm := newFakeHelm()
	tries := 0
	helm.run = func(context.Context) error {
		if tries++; tries == 1 {
			return errors.New("the old object is still going")
		}
		return nil
	}
	m := migrationOf(t, helm, []addon.Name{addon.SFTP})
	m.Run(t.Context())

	if len(helm.calls) != 2 {
		t.Fatalf("helm ran %d times, want 2", len(helm.calls))
	}
	first, second := <-helm.calls, <-helm.calls
	if first.addon != addon.SFTP || first.action != addon.ActionInstall || first.values["serviceType"] != "NodePort" {
		t.Fatalf("helm call = %+v", first)
	}
	if !strings.HasPrefix(first.attempt, migrationAttempt) || first.attempt == second.attempt {
		t.Fatalf("attempts = %q, %q", first.attempt, second.attempt)
	}
	if _, err := m.Installer.Client.CoreV1().Secrets(testNamespace).Get(t.Context(), MigrationSecret, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("the old settings are still there: %v", err)
	}
	requireNoRights(t, m)
}

func TestMigrationFailure(t *testing.T) {
	helm := newFakeHelm()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	helm.run = func(context.Context) error {
		cancel() // the budget is used up
		return errors.New("a Role is in the way")
	}
	// Monitoring was installed by hand in the meantime.
	m := migrationOf(t, helm, []addon.Name{addon.SFTP, addon.Monitoring}, record(addon.Monitoring, testVersion), revision(addon.Monitoring, 1, "deployed", time.Minute))
	m.Run(ctx)

	core := m.Installer.Client.CoreV1()
	secret, err := core.Secrets(testNamespace).Get(t.Context(), MigrationSecret, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, left := secret.Data["sftp"]; !left || len(secret.Data) != 2 {
		t.Fatalf("the list for the next upgrade has %d keys, sftp among them: %v", len(secret.Data), left)
	}
	failures, err := core.ConfigMaps(testNamespace).Get(t.Context(), addon.MigrationConfigMap, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var run addon.Run
	if err := json.Unmarshal([]byte(failures.Data["sftp"]), &run); err != nil || len(failures.Data) != 1 {
		t.Fatalf("failures = %v, %v", failures.Data, err)
	}
	if run.State != addon.RunFailed || run.Version != testVersion || run.Error != "a Role is in the way. "+migrationAgain {
		t.Fatalf("run = %+v", run)
	}
	requireNoRights(t, m)

	// The same upgrade once more, with the cause gone.
	helm.run = nil
	again := &Migration{Installer: m.Installer, Old: m.Old, Pending: []addon.Name{addon.SFTP}, Retry: time.Millisecond}
	again.Run(t.Context())
	if failures, err = core.ConfigMaps(testNamespace).Get(t.Context(), addon.MigrationConfigMap, metav1.GetOptions{}); err != nil || len(failures.Data) != 0 {
		t.Fatalf("failures after the retry = %v, %v", failures, err)
	}
}

// failOnce makes the first call of this kind fail and returns how many came.
func failOnce(t *testing.T, m *Migration, verb, resource string) *int {
	t.Helper()
	client, ok := m.Installer.Client.(*fake.Clientset)
	if !ok {
		t.Fatalf("client is a %T", m.Installer.Client)
	}
	calls := 0
	client.PrependReactor(verb, resource, func(k8stesting.Action) (bool, runtime.Object, error) {
		calls++
		return calls == 1, nil, errors.New("the API server is busy")
	})
	return &calls
}

func TestMigrationRights(t *testing.T) {
	account := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "mover", Namespace: testNamespace}}
	helm := newFakeHelm()
	m := migrationOf(t, helm, []addon.Name{addon.SFTP}, account)
	m.ServiceAccount, m.JobName, m.JobUID = "mover", "move", "job-uid"
	deletes := failOnce(t, m, "delete", "clusterrolebindings")
	// Kubernetes stops the Pod in the middle of the work: the rights go all the same.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	helm.run = func(context.Context) error {
		cancel()
		return errors.New("stopped")
	}
	m.Run(ctx)

	if *deletes != 2 {
		t.Fatalf("the binding was deleted %d times, want a second try", *deletes)
	}
	requireNoRights(t, m)
	got, err := m.Installer.Client.CoreV1().ServiceAccounts(testNamespace).Get(t.Context(), "mover", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := []metav1.OwnerReference{{APIVersion: "batch/v1", Kind: "Job", Name: "move", UID: "job-uid"}}
	if !reflect.DeepEqual(got.OwnerReferences, want) {
		t.Fatalf("owners of the account = %+v, want %+v", got.OwnerReferences, want)
	}
}

// A failure that cannot be cleared keeps the add-on on the list.
func TestMigrationSettleOrder(t *testing.T) {
	m := migrationOf(t, newFakeHelm(), []addon.Name{addon.SFTP})
	failOnce(t, m, "patch", "configmaps")
	if err := m.settle(t.Context(), addon.SFTP); err == nil {
		t.Fatal("the failure was not cleared, and settle reports success")
	}
	left := func() bool {
		secret, err := m.Installer.Client.CoreV1().Secrets(testNamespace).Get(t.Context(), MigrationSecret, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		_, ok := secret.Data[string(addon.SFTP)]
		return ok
	}
	if !left() {
		t.Fatal("the add-on is off the list although its failure is still written down")
	}
	if err := m.settle(t.Context(), addon.SFTP); err != nil || left() {
		t.Fatalf("second try: %v, still on the list: %v", err, left())
	}
}
