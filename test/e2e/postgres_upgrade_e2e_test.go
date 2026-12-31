//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os/exec"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// TestUpgrade_PostgresFromPreviousRelease upgrades a populated PostgreSQL
// install of the previous published release (deploy/kind/upgrade.sh with
// GAMEPLANE_UPGRADE_DB=postgres) to the working tree. Accounts, roles,
// settings, a live session and the audit chain must all survive the
// migrations, and the API must still run on PostgreSQL.
func TestUpgrade_PostgresFromPreviousRelease(t *testing.T) {
	t.Parallel()
	if envInstance.ClusterName != "gameplane-postgres-upgrade" {
		t.Skip("requires the dedicated postgres-upgrade kind cluster")
	}
	ctx := t.Context()
	const ns = "gameplane-system"
	deployments := envInstance.K8s.AppsV1().Deployments(ns)
	assertPostgres := func(when string) string {
		t.Helper()
		dep, err := deployments.Get(ctx, "gameplane-api", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		api := dep.Spec.Template.Spec.Containers[0]
		if !strings.Contains(strings.Join(api.Args, " "), "--db-driver=postgres") {
			t.Fatalf("%s: the API does not run on PostgreSQL: %v", when, api.Args)
		}
		for _, v := range api.Env {
			if v.Name == "GAMEPLANE_DB_DSN" && v.ValueFrom != nil {
				if ref := v.ValueFrom.SecretKeyRef; ref != nil && ref.Name == "gameplane-postgres" && ref.Key == "dsn" {
					return api.Image
				}
			}
		}
		t.Fatalf("%s: the API lost the external PostgreSQL connection Secret", when)
		return ""
	}

	oldImage := assertPostgres("previous release")
	if strings.HasPrefix(oldImage, "gameplane-test/") {
		t.Fatalf("the fixture runs %s, not a published release", oldImage)
	}
	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	admin := envInstance.APIClient(t, adminUsername, adminPassword)
	defer admin.Close()
	name, password, id := envInstance.CreateUser(t, admin, "operator", "e2e-pg-upgrade")
	const scopedRole = "e2e-pg-upgrade-reader"
	legacyAccess := isPre070Release(upgradeFromVersion())
	if legacyAccess {
		// Exercise the published API's supplemental binding model before cutover.
		checkedWorkloadRequest(t, admin, http.MethodPost, "/users/"+id+"/bindings",
			map[string]string{"roleName": "viewer", "namespace": "gameplane-games"}, http.StatusCreated)
	} else {
		createE2EWorkloadRole(t, admin, scopedRole, "local", "gameplane-games", []string{"servers:read"})
		assignE2EWorkloadRole(t, admin, id, scopedRole, "local", "gameplane-games")
	}
	const general = `{"instanceName":"before-upgrade","externalURL":"https://upgrade.example","defaultNamespace":"gameplane-games"}`
	resp, body, err := admin.DoContext(ctx, http.MethodPut, "/admin/config/general", json.RawMessage(general))
	if err == nil {
		_ = resp.Body.Close()
	}
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("save settings on the previous release: %v %s", err, body)
	}
	before := postgresAuditChecked(t, admin)

	chart, err := findRepoRel("charts/gameplane")
	if err != nil {
		t.Fatal(err)
	}
	tag := envInstance.Tag
	if tag == "" {
		tag = "e2e"
	}
	// Full values instead of --reuse-values: that is how install.md documents
	// an upgrade, and it brings the new chart's defaults in.
	upgradeArgs := []string{"upgrade", "gameplane", chart,
		"--kube-context", envInstance.Context, "--namespace", ns,
		"--set", "image.registry=gameplane-test", "--set", "image.tag=" + tag,
		"--set", "operator.agentImage=gameplane-test/agent:" + tag,
		"--set", "api.db.driver=postgres", "--set", "api.db.existingSecret=gameplane-postgres",
		"--set", "ingress.enabled=false", "--set", "web.enabled=false",
		"--set", "podSecurity.enforceRestricted=false",
		"--set", "api.resources.limits.memory=1Gi",
		"--set", "operator.leaderElect=false",
		"--set", "defaultModuleSource.enabled=false",
		"--wait", "--timeout", "6m"}
	if checkpoint := prepareUpgradeAccess(t, upgradeArgs, "gameplane-test/api:"+tag, adminUsername, adminPassword, ""); checkpoint != "" {
		upgradeArgs = append(upgradeArgs, "--set-string", "api.accessResetCheckpoint="+checkpoint)
	}
	upgrade := exec.CommandContext(ctx, "helm", upgradeArgs...)
	if out, err := upgrade.CombinedOutput(); err != nil {
		t.Fatalf("upgrade the PostgreSQL install from %s: %v\n%s", upgradeFromVersion(), err, out)
	}
	if image := assertPostgres("after the upgrade"); image != "gameplane-test/api:"+tag {
		t.Fatalf("API image after the upgrade = %s", image)
	}

	port, stop := envInstance.PortForward(t, ns, "svc/gameplane-api", 80)
	defer stop()
	// The cookie and CSRF token were issued by the previous release.
	client := &APIClient{BaseURL: fmt.Sprintf("http://127.0.0.1:%d", port), HTTP: admin.HTTP, CSRF: admin.CSRF}
	health := envInstance.APIHealthClient(t, ns, "deploy/gameplane-api")
	envInstance.Eventually(t, 30*time.Second, func() (bool, string) {
		return haStatus(ctx, health, "/readyz/postgres-ha", http.StatusOK)
	})
	assertAPIStatus(t, client, "/users/me", http.StatusOK)
	var bindings []struct{ Kind, RoleName, Cluster, Namespace string }
	if err := json.Unmarshal(assertAPIStatus(t, client, "/users/"+id+"/bindings", http.StatusOK), &bindings); err != nil {
		t.Fatal(err)
	}
	if legacyAccess {
		if len(bindings) != 1 || bindings[0].Kind != "primary" || bindings[0].RoleName != "operator" || bindings[0].Cluster != "local" || bindings[0].Namespace != "*" {
			t.Fatalf("only the primary operator role should survive: %+v", bindings)
		}
		var review struct {
			Items []struct {
				SubjectID                                          json.Number
				Source, PriorRole, Cluster, Namespace, Disposition string
			}
		}
		if err := json.Unmarshal(assertAPIStatus(t, client, "/access/review", http.StatusOK), &review); err != nil {
			t.Fatal(err)
		}
		retired := false
		for _, row := range review.Items {
			if row.SubjectID.String() == id && row.Source == "supplemental" && row.PriorRole == "viewer" && row.Cluster == "local" && row.Namespace == "gameplane-games" && row.Disposition == "pending" {
				retired = true
			}
		}
		if !retired {
			t.Fatal("missing review for the retired supplemental role")
		}
	} else {
		// Nothing is reset from v0.7.0 on: both roles stay.
		kept := map[string]string{}
		for _, b := range bindings {
			kept[b.Kind+"/"+b.RoleName] = b.Cluster + "/" + b.Namespace
		}
		want := map[string]string{"primary/operator": "local/*", "workload/" + scopedRole: "local/gameplane-games"}
		if !maps.Equal(kept, want) {
			t.Fatalf("roles after the upgrade = %+v, want %+v", kept, want)
		}
	}

	var settings struct {
		General struct {
			InstanceName string `json:"instanceName"`
			ExternalURL  string `json:"externalURL"`
		} `json:"general"`
	}
	if err := json.Unmarshal(assertAPIStatus(t, client, "/admin/config/", http.StatusOK), &settings); err != nil {
		t.Fatal(err)
	}
	if settings.General.InstanceName != "before-upgrade" || settings.General.ExternalURL != "https://upgrade.example" {
		t.Fatalf("settings after the upgrade = %+v", settings.General)
	}

	member := envInstance.APIClient(t, name, password)
	defer member.Close()
	var me struct {
		Role string `json:"role"`
	}
	if err := json.Unmarshal(assertAPIStatus(t, member, "/users/me", http.StatusOK), &me); err != nil {
		t.Fatal(err)
	}
	if me.Role != "operator" {
		t.Fatalf("role of %s after the upgrade = %q", name, me.Role)
	}
	resp, body, err = client.Patch("/users/"+id, map[string]string{"displayName": "after the PostgreSQL upgrade"})
	if err == nil {
		_ = resp.Body.Close()
	}
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("write after the upgrade: %v %s", err, body)
	}
	if after := postgresAuditChecked(t, client); after <= before {
		t.Fatalf("audit chain covers %d rows after the upgrade, %d before", after, before)
	}
}

// Use the fixture's own pg_dump and pg_restore. The connection settings come
// from the panel's Secret, keeping the password out of command arguments.
func configurePostgresUpgrade(t *testing.T, container *corev1.Container) {
	t.Helper()
	const fixture = "gameplane-postgres"
	db, err := envInstance.K8s.AppsV1().StatefulSets("gameplane-system").Get(t.Context(), fixture, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	container.Image = db.Spec.Template.Spec.Containers[0].Image
	container.Env = append(container.Env, corev1.EnvVar{Name: "PGHOST", Value: fixture})
	for name, key := range map[string]string{"PGDATABASE": "database", "PGUSER": "username", "PGPASSWORD": "password"} {
		container.Env = append(container.Env, corev1.EnvVar{Name: name, ValueFrom: &corev1.EnvVarSource{
			SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: fixture}, Key: key},
		}})
	}
}

func postgresUpgradeQuery(run upgradeRun, query string) string {
	return strings.TrimSpace(string(run("", "psql", "-XAt", "-v", "ON_ERROR_STOP=1", "-c", query)))
}

func postgresUpgradeBackup(run upgradeRun) (string, []byte) {
	sum := run("", "sh", "-ec", `umask 077
pg_dump -Fc -f /work/recovery.db
pg_restore -f /dev/null /work/recovery.db
sha256sum /work/recovery.db`)
	sha, _, _ := strings.Cut(string(sum), " ")
	// A separate query checks the last event against the durable audit
	// anchor. Activation independently compares both to the archive.
	head := postgresUpgradeQuery(run, `SELECT json_build_object('auditId',e.id,'auditHash',e.hash)
		FROM (SELECT id,hash FROM audit_events ORDER BY id DESC LIMIT 1) e
		JOIN config c ON c.key='audit.head' AND (c.value::json->>'lastID')::bigint=e.id AND (c.value::json->>'hash')=e.hash`)
	return sha, []byte(head)
}

func verifyPostgresUpgradeActivation(t *testing.T, run upgradeRun, before, after int64, hash string) {
	t.Helper()
	got := postgresUpgradeQuery(run, fmt.Sprintf(`SELECT id,hash,method,path,status,
		(SELECT count(*) FROM audit_events WHERE method='ACTIVATE' AND id>%d)
		FROM audit_events ORDER BY id DESC LIMIT 1`, before))
	if got != fmt.Sprintf("%d|%s|ACTIVATE|/access/reset|200|1", after, hash) {
		t.Fatal("the PostgreSQL checkpoint must end at exactly one activation event")
	}
}

// postgresAuditChecked verifies the audit chain and returns how many rows it covers.
func postgresAuditChecked(t *testing.T, client *APIClient) int64 {
	t.Helper()
	var result struct {
		OK      bool  `json:"ok"`
		Checked int64 `json:"checked"`
	}
	if err := json.Unmarshal(assertAPIStatus(t, client, "/admin/audit/verify", http.StatusOK), &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK || result.Checked == 0 {
		t.Fatalf("audit chain does not verify: %+v", result)
	}
	return result.Checked
}
