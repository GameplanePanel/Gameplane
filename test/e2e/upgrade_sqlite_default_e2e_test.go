//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const sqliteKept = "e2e-sqlite-kept"

// sqliteKeptRecords prints what the database holds as JSON. The audit log
// grows with every sign-in and sessions come and go, so it reads the events up
// to argv[1] and the sessions whose id is in argv[2:].
const sqliteKeptRecords = `import hashlib,json,sqlite3,sys
last,sessions=int(sys.argv[1]),sys.argv[2:]
def digest(rows): return hashlib.sha256(json.dumps(rows).encode()).hexdigest()
with sqlite3.connect("file:/data/gameplane.db?mode=ro",uri=True) as db:
    rows=lambda query,*args: [list(r) for r in db.execute(query,args)]
    last=last or rows("SELECT MAX(id) FROM audit_events")[0][0]
    print(json.dumps({
        "users": digest(rows("SELECT id,username,pw_hash,role FROM users ORDER BY id")),
        "logins": digest(rows("SELECT id,username,pw_hash FROM users ORDER BY id")),
        "roles": digest(rows("SELECT role_name,permission FROM role_permissions WHERE role_name='kept-reader' ORDER BY 2")),
        "settings": digest(rows("SELECT value FROM config WHERE value LIKE '%kept by the upgrade%'")),
        "sessions": rows("SELECT COUNT(*) FROM sessions")[0][0],
        "events": digest(rows("SELECT id,hash FROM audit_events WHERE id<=? ORDER BY id",last)),
        "lastEvent": last,
        "integrity": rows("PRAGMA integrity_check")[0][0]}))`

type sqliteKeptState struct {
	Users, Logins, Roles, Settings, Events, Integrity string
	Sessions                                          int
	LastEvent                                         int64
}

// sqliteKeptPanel is a panel-only install of the last published release with
// its default database, which the working-tree chart then upgrades.
type sqliteKeptPanel struct {
	*standalonePanel
	chart string
	base  []string
}

func (p *sqliteKeptPanel) helm(args ...string) (string, error) {
	out, err := exec.CommandContext(p.t.Context(), "helm", args...).CombinedOutput()
	return string(out), err
}

func (p *sqliteKeptPanel) api(ctx context.Context) *appsv1.Deployment {
	p.t.Helper()
	d, err := envInstance.K8s.AppsV1().Deployments(sqliteKept).Get(ctx, "gameplane-api", metav1.GetOptions{})
	if err != nil {
		p.t.Fatalf("read the API Deployment: %v", err)
	}
	return d
}

func (p *sqliteKeptPanel) scale(replicas int) {
	p.t.Helper()
	ctx := p.t.Context()
	if out, err := envInstance.Kubectl(ctx, "-n", sqliteKept, "scale", "deployment/gameplane-api", "--replicas="+strconv.Itoa(replicas)); err != nil {
		p.t.Fatalf("scale the API: %v: %s", err, out)
	}
	envInstance.Eventually(p.t, 3*time.Minute, func() (bool, string) {
		pods, err := envInstance.K8s.CoreV1().Pods(sqliteKept).List(ctx, metav1.ListOptions{LabelSelector: "app.kubernetes.io/name=gameplane-api"})
		if err != nil {
			return false, err.Error()
		}
		ready := int(p.api(ctx).Status.ReadyReplicas)
		return len(pods.Items) == replicas && ready == replicas, fmt.Sprintf("API: %d Pods, %d ready, want %d", len(pods.Items), ready, replicas)
	})
}

// keepsSQLite fails unless the API runs on the same SQLite volume as before
// and the release rendered no PostgreSQL database.
func (p *sqliteKeptPanel) keepsSQLite(stage, volume string) {
	t := p.t
	t.Helper()
	d := p.api(t.Context())
	if !slices.Contains(d.Spec.Template.Spec.Containers[0].Args, "--db-driver=sqlite") {
		t.Fatalf("%s: the API no longer runs on SQLite: %v", stage, d.Spec.Template.Spec.Containers[0].Args)
	}
	claim, err := envInstance.K8s.CoreV1().PersistentVolumeClaims(sqliteKept).Get(t.Context(), "gameplane-api-data", metav1.GetOptions{})
	if err != nil || string(claim.UID) != volume {
		t.Fatalf("%s: the SQLite volume was replaced: %v", stage, err)
	}
	if out, err := p.helm("get", "manifest", sqliteKept, "--namespace", sqliteKept, "--kube-context", envInstance.Context); err != nil || rendersBundledDatabase(out) {
		t.Fatalf("%s: the release holds a PostgreSQL database (%v)", stage, err)
	}
}

// records reads the database while the API is stopped.
func (p *sqliteKeptPanel) records(job *accessMaintenance, lastEvent int64) sqliteKeptState {
	p.t.Helper()
	var state sqliteKeptState
	p.decode(job.run("", "python3", "-c", sqliteKeptRecords, strconv.FormatInt(lastEvent, 10)), &state)
	if state.Integrity != "ok" {
		p.t.Fatalf("SQLite integrity check: %s", state.Integrity)
	}
	return state
}

// accessReset runs one step of the access reset CLI while the API is stopped.
func (p *sqliteKeptPanel) accessReset(job *accessMaintenance, op string, extra ...string) []byte {
	p.t.Helper()
	return job.run(p.password+"\n", append([]string{"/work/api", "access-reset", op, "--local-admin=admin", "--standalone",
		"--namespace=" + sqliteKept, "--panel-key-file=/keys/panel.key"}, extra...)...)
}

// policy returns the digest of the active access policy.
func (p *sqliteKeptPanel) policy(job *accessMaintenance) string {
	p.t.Helper()
	var checkpoint struct{ Policy string }
	p.decode(p.accessReset(job, "checkpoint"), &checkpoint)
	if len(checkpoint.Policy) != 64 {
		p.t.Fatal("the activated database has no policy digest")
	}
	return checkpoint.Policy
}

// activate does the access cutover that every install from before per-server
// access goes through (docs/upgrades/per-server-access.md) and returns the
// policy digest that reopens the panel.
func (p *sqliteKeptPanel) activate(job *accessMaintenance) string {
	t := p.t
	t.Helper()
	var backup struct {
		SHA256  string
		AuditID int64
		Hash    string
	}
	p.decode(job.run("", "python3", "-c", `import hashlib,json,sqlite3
with sqlite3.connect("file:/data/gameplane.db?mode=ro",uri=True) as src, sqlite3.connect("/work/recovery.db") as dst:
    src.backup(dst)
    last=dst.execute("SELECT id,hash FROM audit_events ORDER BY id DESC LIMIT 1").fetchone()
with open("/work/recovery.db","rb") as f:
    print(json.dumps({"sha256":hashlib.file_digest(f,"sha256").hexdigest(),"auditId":last[0],"hash":last[1]}))`), &backup)
	var report struct{ Digest string }
	p.decode(p.accessReset(job, "dry-run"), &report)
	fence, err := json.Marshal(map[string]any{
		"window": "ci-sqlite-default", "writersIsolated": true, "oldReadersDrained": true,
		"digest": report.Digest, "backupSha256": backup.SHA256, "auditId": backup.AuditID, "auditHash": backup.Hash,
	})
	if err != nil {
		t.Fatal(err)
	}
	job.publishJSON(t, "/work/fence.json", fence)
	p.accessReset(job, "activate", "--fence-file=/work/fence.json", "--backup-file=/work/recovery.db")
	return p.policy(job)
}

// TestUpgrade_KeepsSQLiteByDefault upgrades an install of the last published
// release that never named a database (spec 055 FR-012 to FR-014, FR-029 and
// SC-004). Users, roles, settings, the audit log and an open session stay, for
// every way Helm treats earlier values and for a rendered chart applied with
// kubectl. A render that cannot see the cluster stops until the database is
// named, and the running panel is not touched.
//
// It runs in a namespace of its own beside the release that
// TestUpgrade_FromPreviousRelease upgrades. Two logins against its own limiter.
func TestUpgrade_KeepsSQLiteByDefault(t *testing.T) {
	from := upgradeFromVersion()
	if isPre040Release(from) {
		t.Skipf("%s is upgraded by TestUpgrade_FromPreviousRelease; this test starts from the releases after it", from)
	}
	if os.Getenv("GAMEPLANE_PUBLISHED_CHART") != "" {
		t.Skip("the published release candidate is checked by TestUpgrade_FromPreviousRelease")
	}
	ctx := t.Context()
	tag := envInstance.Tag
	if tag == "" {
		tag = "e2e"
	}
	chart, err := findRepoRel("charts/gameplane")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if t.Failed() && os.Getenv("GITHUB_ACTIONS") == "true" {
			return // kept for the workflow's failure dump
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
		defer cancel()
		_ = exec.CommandContext(cleanup, "helm", "uninstall", sqliteKept, "--namespace", sqliteKept,
			"--kube-context", envInstance.Context, "--wait", "--timeout", "2m").Run()
		_ = envInstance.K8s.CoreV1().Namespaces().Delete(cleanup, sqliteKept, metav1.DeleteOptions{})
	})
	const shape = "operator.enabled=false,api.standalone=true,web.enabled=false,ingress.enabled=false,crds.autoApply.enabled=false,api.resources.limits.memory=1Gi"
	p := &sqliteKeptPanel{standalonePanel: &standalonePanel{t: t, password: recoveryRandom(t)}, chart: chart,
		base: []string{sqliteKept, chart, "--namespace", sqliteKept,
			"--set", shape + ",image.registry=gameplane-test,image.tag=" + tag}}
	live := []string{"--kube-context", envInstance.Context, "--wait", "--timeout", "6m"}
	upgrade := func(more ...string) []string {
		return slices.Concat([]string{"upgrade"}, p.base, live, more)
	}

	// ---- the published release, with its defaults, and data in it --------
	if out, err := p.helm("install", sqliteKept, "oci://ghcr.io/gameplanepanel/charts/gameplane", "--version", from,
		"--namespace", sqliteKept, "--create-namespace", "--set", shape,
		"--kube-context", envInstance.Context, "--wait", "--timeout", "6m"); err != nil {
		t.Fatalf("install the published release %s: %v: %s", from, err, out)
	}
	if out, err := envInstance.KubectlWithStdin(ctx, p.password+"\n", "exec", "-i", "-n", sqliteKept, "deploy/gameplane-api", "-c", "api", "--",
		"/api", "bootstrap-admin", "--username=admin", "--password-stdin", "--force"); err != nil {
		t.Fatalf("bootstrap the administrator: %v: %s", err, out)
	}
	admin := p.loginIn(sqliteKept)
	envInstance.CreateUser(t, admin, "viewer", "kept")
	checkedWorkloadRequest(t, admin, http.MethodPost, "/roles", map[string]any{"name": "kept-reader", "permissions": []string{"servers:read"}}, http.StatusCreated)
	if got := bundledDBInstanceName(t, admin, "kept by the upgrade"); got != "kept by the upgrade" {
		t.Fatalf("saved setting: %q", got)
	}
	admin.Close()
	claim, err := envInstance.K8s.CoreV1().PersistentVolumeClaims(sqliteKept).Get(ctx, "gameplane-api-data", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("read the SQLite volume: %v", err)
	}
	volume := string(claim.UID)

	// ---- every way Helm treats the earlier values ------------------------
	// From v0.7.0 on an install has per-server access and upgrades without the
	// access cutover.
	cutover := isPre070Release(from)
	var first []string
	if cutover {
		first = []string{"--set", "api.accessMaintenance=true"}
	}
	flags := []string{"", "--reset-values", "--reuse-values", "--reset-then-reuse-values"}
	for _, flag := range flags {
		args := upgrade(append([]string{"--dry-run=server"}, first...)...)
		if flag != "" {
			args = append(args, flag)
		}
		out, err := p.helm(args...)
		if err != nil {
			t.Fatalf("dry run of the first upgrade %s: %v", flag, err)
		}
		if !strings.Contains(out, "--db-driver=sqlite") || rendersBundledDatabase(out) {
			t.Fatalf("the first upgrade %s would leave SQLite", flag)
		}
	}

	// ---- the upgrade, for an older release through the access cutover ----
	p.scale(0)
	if cutover {
		if out, err := p.helm(upgrade(first...)...); err != nil {
			t.Fatalf("upgrade the published release: %v: %s", err, out)
		}
		p.keepsSQLite("first upgrade", volume)
	}
	maintenance := func() *accessMaintenance {
		t.Helper()
		return startAccessMaintenanceIn(t, sqliteKept, p.api(t.Context()).Spec.Template.Spec, "gameplane-test/api:"+tag)
	}
	job := maintenance()
	published := p.records(job, 0)
	activated := published
	var open []string
	if cutover {
		open = []string{"--set", "api.accessMaintenance=false", "--set-string", "api.accessResetCheckpoint=" + p.activate(job)}
		activated = p.records(job, published.LastEvent)
	}
	job.close()
	if !cutover {
		p.scale(1)
	}
	// The cutover decides about access, so roles and grants may change with it.
	// Accounts, settings and the events written before it may not.
	if published.Logins != activated.Logins || published.Settings != activated.Settings || published.Events != activated.Events {
		t.Fatalf("the upgrade changed records of the published release:\nbefore %+v\nafter  %+v", published, activated)
	}

	var session *APIClient
	stillSignedIn := func(stage string) {
		t.Helper()
		port, stop := envInstance.PortForward(t, sqliteKept, "svc/gameplane-api", 80)
		defer stop()
		again := &APIClient{BaseURL: fmt.Sprintf("http://127.0.0.1:%d", port), HTTP: session.HTTP, CSRF: session.CSRF}
		if got := bundledDBInstanceName(t, again, ""); got != "kept by the upgrade" {
			t.Fatalf("%s: setting read with the earlier session: %q", stage, got)
		}
	}
	for i, flag := range flags {
		args := upgrade(open...)
		if flag != "" {
			args = append(args, flag)
		}
		// A changed value gives every pass a new API Pod.
		args = append(args, "--set", fmt.Sprintf("api.resources.requests.memory=%dMi", 128+i))
		if out, err := p.helm(args...); err != nil {
			t.Fatalf("upgrade %s: %v: %s", flag, err, out)
		}
		p.keepsSQLite("upgrade "+flag, volume)
		if session == nil {
			session = p.loginIn(sqliteKept)
			session.Close()
		}
		stillSignedIn("upgrade " + flag)
	}

	// ---- a rendered chart ------------------------------------------------
	if !cutover {
		// A render that cannot see the cluster has to name the active policy.
		p.scale(0)
		job = maintenance()
		open = []string{"--set-string", "api.accessResetCheckpoint=" + p.policy(job)}
		job.close()
		p.scale(1)
	}
	before := p.api(t.Context())
	template := slices.Concat([]string{"template"}, p.base, open, []string{"--no-hooks"})
	if out, err := p.helm(template...); err == nil || !strings.Contains(out, "Set api.db.driver to sqlite") {
		t.Fatalf("an offline render without a database must stop and name the setting (%v)", err)
	}
	if after := p.api(t.Context()); after.UID != before.UID || after.Generation != before.Generation || after.Status.ReadyReplicas != 1 {
		t.Fatal("the refused render touched the running panel")
	}
	stillSignedIn("refused render")
	cmd := exec.CommandContext(ctx, "helm", append(template, "--set", "api.db.driver=sqlite")...)
	rendered, err := cmd.Output()
	if err != nil {
		t.Fatalf("render the chart with the database named: %v", err)
	}
	path := filepath.Join(t.TempDir(), "rendered.yaml")
	if err := os.WriteFile(path, rendered, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := envInstance.Kubectl(ctx, "-n", sqliteKept, "apply", "--server-side", "--force-conflicts", "-f", path); err != nil {
		t.Fatalf("apply the rendered chart: %v: %s", err, out)
	}
	if out, err := envInstance.Kubectl(ctx, "-n", sqliteKept, "rollout", "status", "deployment/gameplane-api", "--timeout=4m"); err != nil {
		t.Fatalf("roll out the rendered chart: %v: %s", err, out)
	}
	p.keepsSQLite("rendered chart", volume)
	stillSignedIn("rendered chart")

	// ---- the same records at the end -------------------------------------
	p.scale(0)
	job = maintenance()
	defer job.close()
	final := p.records(job, published.LastEvent)
	if final.Users != activated.Users || final.Roles != activated.Roles || final.Settings != activated.Settings || final.Events != activated.Events || final.Sessions == 0 {
		t.Fatalf("records changed:\nafter the first upgrade %+v\nat the end %+v", activated, final)
	}
}
