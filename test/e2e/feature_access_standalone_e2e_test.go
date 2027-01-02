//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// A panel of this area's own: lockout, recovery, sign-in settings and audit
// history surgery would break the shared release.
const (
	featureAccessPanelNS      = "e2e-features-access"
	featureAccessPanelRelease = "e2e-features-access"
	featureAccessPublicURL    = "https://panel.e2e.invalid"
)

type featureAccessPanel struct {
	*standalonePanel
}

func (p featureAccessPanel) helm(args ...string) {
	t := p.t
	t.Helper()
	args = append(args, "--namespace", featureAccessPanelNS, "--kube-context", envInstance.Context, "--wait", "--timeout", "5m")
	if out, err := exec.CommandContext(t.Context(), "helm", args...).CombinedOutput(); err != nil {
		t.Fatalf("helm %s: %v: %s", args[0], err, out)
	}
}

// upgrade changes release values; the API pod is replaced.
func (p featureAccessPanel) upgrade(sets string) {
	p.t.Helper()
	p.helm("upgrade", featureAccessPanelRelease, filepath.Join("..", "..", "charts", "gameplane"), "--reuse-values", "--set", sets)
}

func (p featureAccessPanel) install() {
	t := p.t
	t.Helper()
	namespaces := envInstance.K8s.CoreV1().Namespaces()
	t.Cleanup(func() {
		if t.Failed() && os.Getenv("GITHUB_ACTIONS") == "true" {
			return
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 3*time.Minute)
		defer cancel()
		if out, err := exec.CommandContext(ctx, "helm", "uninstall", featureAccessPanelRelease, "--namespace", featureAccessPanelNS,
			"--kube-context", envInstance.Context, "--wait", "--timeout", "2m").CombinedOutput(); err != nil {
			t.Errorf("uninstall: %v: %s", err, out)
		}
		if err := namespaces.Delete(ctx, featureAccessPanelNS, metav1.DeleteOptions{}); err != nil {
			t.Errorf("delete namespace: %v", err)
		}
	})
	if _, err := namespaces.Create(t.Context(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: featureAccessPanelNS}}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create namespace: %v", err)
	}
	// The same fixture CA and client secret the shared release signs in with.
	ca, err := envInstance.K8s.CoreV1().ConfigMaps(featureAccessSystemNS).Get(t.Context(), "gameplane-e2e-trusted-ca", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("fixture CA: %v", err)
	}
	ca.ObjectMeta = metav1.ObjectMeta{Name: ca.Name}
	if _, err := envInstance.K8s.CoreV1().ConfigMaps(featureAccessPanelNS).Create(t.Context(), ca, metav1.CreateOptions{}); err != nil {
		t.Fatalf("copy fixture CA: %v", err)
	}
	secret, err := envInstance.K8s.CoreV1().Secrets(featureAccessSystemNS).Get(t.Context(), "gameplane-oidc", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("OIDC client secret: %v", err)
	}
	secret.ObjectMeta = metav1.ObjectMeta{Name: secret.Name}
	if _, err := envInstance.K8s.CoreV1().Secrets(featureAccessPanelNS).Create(t.Context(), secret, metav1.CreateOptions{}); err != nil {
		t.Fatalf("copy OIDC client secret: %v", err)
	}
	tag := envInstance.Tag
	if tag == "" {
		tag = "e2e"
	}
	p.helm("install", featureAccessPanelRelease, filepath.Join("..", "..", "charts", "gameplane"),
		"--set", "image.registry=gameplane-test,image.tag="+tag+",operator.enabled=false,api.standalone=true,web.enabled=false,ingress.enabled=false,crds.autoApply.enabled=false,api.db.driver=sqlite",
		"--set", "api.remoteAllowedCIDRs[0]="+standaloneAllowedCIDR(t),
		"--set", "api.invitations.publicURL="+featureAccessPublicURL,
		"--set", "api.trustedCA.configMapName=gameplane-e2e-trusted-ca",
		"--set", "api.resources.limits.memory=1Gi",
		"--set", "api.oidc.enabled=true",
		"--set", "api.oidc.issuer=https://gameplane-test-fakeoidc.gameplane-system.svc.cluster.local:8080",
		"--set", "api.oidc.clientID=gameplane-e2e-helm-oidc",
		"--set", "api.oidc.redirectURL=https://gameplane.e2e.invalid/auth/oidc/helm/callback",
		"--set", "api.oidc.clientSecretRef.name=gameplane-oidc",
		"--set", "api.oidc.clientSecretRef.key=clientSecret",
		"--set", "api.oidc.roleMappings.admin[0]="+oidcHelmAdminGroup)
}

func (p featureAccessPanel) port() string {
	port, stop := envInstance.PortForward(p.t, featureAccessPanelNS, "svc/gameplane-api", 80)
	p.t.Cleanup(stop)
	return fmt.Sprintf("http://127.0.0.1:%d", port)
}

func (p featureAccessPanel) anonymous() *APIClient {
	return &APIClient{BaseURL: p.port(), HTTP: &http.Client{Jar: newInsecureCookieJar(), Timeout: 30 * time.Second}, retryMutationLimit: true}
}

// status sends one request and returns only the status code.
func (p featureAccessPanel) status(c *APIClient, method, path string, body any) int {
	p.t.Helper()
	resp, _, err := c.DoContext(p.t.Context(), method, path, body)
	if err != nil {
		p.t.Fatalf("%s %s: %v", method, path, err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

// signIn tries a local login and returns the status.
func (p featureAccessPanel) signIn(user, password string) int {
	p.t.Helper()
	return p.status(p.anonymous(), http.MethodPost, "/auth/login", map[string]string{"username": user, "password": password})
}

// recover runs `api bootstrap-admin` in the API pod.
func (p featureAccessPanel) recover(stdin string, args ...string) (string, error) {
	command := append([]string{"exec", "-i", "-n", featureAccessPanelNS, "deploy/gameplane-api", "-c", "api", "--", "/api", "bootstrap-admin"}, args...)
	return envInstance.KubectlWithStdin(p.t.Context(), stdin, command...)
}

// python runs a script against the panel's database and returns its output.
func (p featureAccessPanel) python(script string) string {
	p.t.Helper()
	out, err := envInstance.KubectlWithStdin(p.t.Context(), script, "exec", "-i", "-n", featureAccessPanelNS, "e2e-features-db", "--", "python", "-")
	if err != nil {
		p.t.Fatalf("database script: %v: %s", err, out)
	}
	return strings.TrimSpace(out)
}

// sql runs one statement and returns the rows as JSON.
func (p featureAccessPanel) sql(statement string) string {
	p.t.Helper()
	return p.python(fmt.Sprintf(`import json, sqlite3
db = sqlite3.connect("/data/gameplane.db", timeout=60)
rows = db.execute(%q).fetchall()
db.commit()
print(json.dumps(rows))`, statement))
}

func (p featureAccessPanel) role(c *APIClient) string {
	p.t.Helper()
	var me oidcPanelUser
	p.decode(p.expect(c, http.MethodGet, "/users/me", nil, http.StatusOK), &me)
	return me.Role
}

// localLoginBody is the sign-in settings with password login on or off.
func featureAccessLocalLogin(enabled bool) map[string]any {
	return map[string]any{"providers": []any{map[string]any{"name": "local", "kind": "local", "displayName": "Password", "enabled": enabled}}}
}

func TestFeatureAccess_IsolatedPanel(t *testing.T) {
	t.Parallel()
	p := featureAccessPanel{&standalonePanel{t: t, password: recoveryRandom(t)}}
	p.install()
	if out, err := p.recover(p.password+"\n", "--username=admin", "--password-stdin", "--force"); err != nil {
		t.Fatalf("bootstrap admin: %v: %s", err, out)
	}
	featureAccessApply(t, "db-pod.yaml", map[string]string{"NS": featureAccessPanelNS})
	if out, err := envInstance.Kubectl(t.Context(), "wait", "-n", featureAccessPanelNS, "--for=condition=Ready", "pod/e2e-features-db", "--timeout=3m"); err != nil {
		t.Fatalf("database pod: %v: %s", err, out)
	}
	admin := p.loginIn(featureAccessPanelNS)
	admin.retryMutationLimit = true
	var me struct {
		ID          int64  `json:"id"`
		DisplayName string `json:"displayName"`
		Email       string `json:"email"`
		Role        string `json:"role"`
	}
	p.decode(p.expect(admin, http.MethodGet, "/users/me", nil, http.StatusOK), &me)
	self := "/users/" + strconv.FormatInt(me.ID, 10)
	// Subtests share p, so point its failures at whichever is running.
	run := func(name string, test func(t *testing.T)) {
		t.Run(name, func(sub *testing.T) {
			parent := p.t
			p.t = sub
			defer func() { p.t = parent }()
			test(sub)
		})
	}

	run("passwords_are_stored_with_argon2id", func(t *testing.T) {
		got := p.sql("SELECT pw_hash FROM users WHERE username='admin'")
		if !strings.HasPrefix(got, `[["$argon2id$`) || strings.Contains(got, p.password) {
			t.Fatal("the stored admin password is not an argon2id hash")
		}
	})

	run("last_primary_admin_cannot_be_locked_out", func(t *testing.T) {
		p.expect(admin, http.MethodPost, "/roles", map[string]any{"name": "usermanager", "permissions": []string{"users:read", "users:manage"}}, http.StatusCreated)
		change := func(role string) map[string]any {
			return map[string]any{"displayName": me.DisplayName, "email": me.Email, "role": role}
		}
		// A role that still manages users passes the self-demotion guard and
		// meets the last-primary-admin guard.
		p.expect(admin, http.MethodPatch, self, change("usermanager"), http.StatusConflict)
		for _, request := range []struct {
			method, path string
			body         any
		}{
			{http.MethodPatch, self, change("viewer")},
			{http.MethodDelete, self, nil},
			{http.MethodPost, self + "/disable", nil},
		} {
			if code := p.status(admin, request.method, request.path, request.body); code < 400 || code >= 500 {
				t.Errorf("%s %s: %d, want a refusal", request.method, request.path, code)
			}
		}
		// The only usable admin signs in with a password.
		p.expect(admin, http.MethodPut, "/admin/config/auth", featureAccessLocalLogin(false), http.StatusConflict)
		if role := p.role(admin); role != "admin" {
			t.Fatalf("admin role after refused changes: %s", role)
		}
	})

	invite := func(name string) (id int64, token string) {
		var out struct {
			Account struct {
				UserID   int64  `json:"userId"`
				Status   string `json:"status"`
				SetupURL string `json:"setupUrl"`
			} `json:"account"`
		}
		raw := p.expect(admin, http.MethodPost, "/users",
			map[string]any{"username": name, "displayName": name, "role": "viewer"}, http.StatusOK)
		p.decode(raw, &out)
		token, ok := strings.CutPrefix(out.Account.SetupURL, featureAccessPublicURL+"/login#invite=")
		if !ok || token == "" {
			p.t.Fatalf("no setup link for %s, account status %q", name, out.Account.Status)
		}
		return out.Account.UserID, token
	}
	redeem := func(token, password string) int {
		return p.status(p.anonymous(), http.MethodPost, "/auth/accept-invitation", map[string]string{"token": token, "password": password})
	}
	invited := recoveryRandom(t)
	var inviteeID int64

	run("setup_link_works_once_and_expires_after_an_hour", func(t *testing.T) {
		id, token := invite("invitee")
		inviteeID = id
		var rows [][]float64
		p.decode([]byte(p.sql("SELECT expires_at FROM member_account_invitations WHERE user_id="+strconv.FormatInt(id, 10))), &rows)
		if len(rows) != 1 {
			t.Fatalf("invitation rows: %v", rows)
		}
		if left := time.Until(time.Unix(int64(rows[0][0]), 0)); left < 55*time.Minute || left > 61*time.Minute {
			t.Fatalf("setup link expires in %s, want one hour", left)
		}
		if code := redeem(token, invited); code != http.StatusNoContent {
			t.Fatalf("redeem: %d", code)
		}
		if code := redeem(token, recoveryRandom(t)); code != http.StatusForbidden {
			t.Fatalf("second redeem: %d, want 403", code)
		}
		if code := p.signIn("invitee", invited); code != http.StatusOK {
			t.Fatalf("login with the chosen password: %d", code)
		}
		late, expired := invite("latecomer")
		p.sql(fmt.Sprintf("UPDATE member_account_invitations SET expires_at=%d WHERE user_id=%d", time.Now().Add(-time.Minute).Unix(), late))
		if code := redeem(expired, invited); code != http.StatusForbidden {
			t.Fatalf("redeem of an expired link: %d, want 403", code)
		}
	})

	run("bootstrap_refuses_to_promote_a_pending_invitation", func(t *testing.T) {
		out, err := p.recover(p.password+"\n", "--username=latecomer", "--password-stdin", "--force")
		if err == nil || !strings.Contains(out+err.Error(), "pending invitation") {
			t.Fatalf("bootstrap-admin on a pending invitation: %v: %s", err, out)
		}
		if got := p.sql("SELECT role FROM users WHERE username='latecomer'"); got != `[["viewer"]]` {
			t.Fatalf("pending account role: %s", got)
		}
		if out, err := p.recover(p.password+"\n", "--username=rescue", "--password-stdin"); err != nil {
			t.Fatalf("bootstrap-admin with a new name: %v: %s", err, out)
		}
		if got := p.sql("SELECT role FROM users WHERE username='rescue'"); got != `[["admin"]]` {
			t.Fatalf("recovery account role: %s", got)
		}
		id := strings.Trim(p.sql("SELECT id FROM users WHERE username='rescue'"), "[]")
		p.expect(admin, http.MethodDelete, "/users/"+id, nil, http.StatusNoContent)
	})

	run("access_review_history_survives_account_removal", func(t *testing.T) {
		if inviteeID == 0 {
			t.Fatal("no invited account")
		}
		p.sql(fmt.Sprintf("INSERT INTO access_reset_review(id,source,subject_id,cluster,namespace,prior_role) VALUES ('fa-review','e2e',%d,'local','gameplane-games','operator')", inviteeID))
		p.expect(admin, http.MethodDelete, "/users/"+strconv.FormatInt(inviteeID, 10), nil, http.StatusNoContent)
		got := p.sql("SELECT subject_id,prior_role,disposition,decided_by FROM access_reset_review WHERE id='fa-review'")
		if want := fmt.Sprintf(`[[%d, "operator", "account-deleted", %d]]`, inviteeID, me.ID); got != want {
			t.Fatalf("review row after removal = %s, want %s", got, want)
		}
	})

	run("verified_idp_can_demote_its_last_admin_and_recovery_restores_local_login", func(t *testing.T) {
		apiBase := p.port()
		idpPort, stop := envInstance.PortForward(t, featureAccessSystemNS, "svc/gameplane-test-fakeoidc", 8080)
		t.Cleanup(stop)
		idpBase := fmt.Sprintf("https://127.0.0.1:%d", idpPort)
		_, alice := oidcHelmSession(t, apiBase, idpBase, "fa-alice", "fa-alice@example.invalid", []string{oidcHelmAdminGroup})
		if alice.Role != "admin" {
			t.Fatalf("SSO admin role: %s", alice.Role)
		}
		// With a second, SSO administrator, password login may go.
		p.expect(admin, http.MethodPut, "/admin/config/auth", featureAccessLocalLogin(false), http.StatusOK)
		if code := p.signIn("admin", p.password); code < 400 || code == http.StatusTooManyRequests {
			t.Fatalf("local login while disabled: %d", code)
		}
		_, demoted := oidcHelmSession(t, apiBase, idpBase, "fa-alice", "fa-alice@example.invalid", []string{"no-such-group"})
		if demoted.ID != alice.ID || demoted.Role == "admin" {
			t.Fatalf("the IdP did not demote its last admin: %+v", demoted)
		}
		if out, err := p.recover("", "--enable-local-login"); err != nil {
			t.Fatalf("bootstrap-admin --enable-local-login: %v: %s", err, out)
		}
		if code := p.signIn("admin", p.password); code != http.StatusOK {
			t.Fatalf("local login after recovery: %d", code)
		}
	})

	run("malformed_sign_in_settings_must_be_archived", func(t *testing.T) {
		p.sql("INSERT OR REPLACE INTO config(key,value) VALUES ('auth','{broken')")
		out, err := p.recover("", "--enable-local-login")
		if err == nil || !strings.Contains(out+err.Error(), "--archive-invalid-auth") {
			t.Fatalf("recovery over malformed settings: %v: %s", err, out)
		}
		if got := p.sql("SELECT value FROM config WHERE key='auth'"); got != `[["{broken"]]` {
			t.Fatalf("refused recovery changed the settings: %s", got)
		}
		if out, err := p.recover("", "--enable-local-login", "--archive-invalid-auth"); err != nil {
			t.Fatalf("archive: %v: %s", err, out)
		}
		if got := p.sql("SELECT value FROM config WHERE key LIKE 'authRecoveryArchive-%'"); got != `[["{broken"]]` {
			t.Fatalf("archived settings: %s", got)
		}
		if code := p.signIn("admin", p.password); code != http.StatusOK {
			t.Fatalf("local login after archiving: %d", code)
		}
	})

	run("retention_and_tamper_detection", func(t *testing.T) { featureAccessRetention(t, p) })
}

// featureAccessRetention ages the whole history, walks the retention settings,
// then breaks the chain.
func featureAccessRetention(t *testing.T, p featureAccessPanel) {
	t.Helper()
	newest := func() int {
		var rows [][]int
		p.decode([]byte(p.sql("SELECT MAX(id) FROM audit_events")), &rows)
		return rows[0][0]
	}
	// The webhook owes only what happens after it is turned on.
	before := newest()
	p.upgrade("api.audit.webhook.url=https://nowhere.e2e.invalid/audit")
	anon := p.anonymous()
	for range 3 {
		featureAccessLogout(t, anon, "undelivered", nil)
	}
	envInstance.Eventually(t, time.Minute, func() (bool, string) {
		n := newest()
		return n >= before+3, fmt.Sprintf("newest event %d, want %d or later", n, before+3)
	})
	script, err := os.ReadFile(filepath.Join("testdata", "features", "access", "age-audit.py"))
	if err != nil {
		t.Fatal(err)
	}
	var count, last int
	if _, err := fmt.Sscan(p.python(string(script)), &count, &last); err != nil || count < 3 {
		t.Fatalf("aged %d events: %v", count, err)
	}
	// old counts the aged events after the one with id from.
	old := func(from int) int {
		var rows [][]int
		p.decode([]byte(p.sql(fmt.Sprintf("SELECT COUNT(*) FROM audit_events WHERE id>%d AND id<=%d", from, last))), &rows)
		return rows[0][0]
	}
	stays := func(why string, from, want int) {
		envInstance.Consistently(t, 20*time.Second, 5*time.Second, func() (bool, string) {
			n := old(from)
			return n == want, fmt.Sprintf("%s: %d of %d old events left", why, n, want)
		})
	}
	owed := old(before)
	verify := func() (ok bool, firstBad int64) {
		c := p.loginIn(featureAccessPanelNS)
		var out struct {
			OK         bool  `json:"ok"`
			FirstBadID int64 `json:"firstBadId"`
		}
		p.decode(p.expect(c, http.MethodGet, "/admin/audit/verify", nil, http.StatusOK), &out)
		return out.OK, out.FirstBadID
	}
	// A sweep runs when the API starts.
	if out, err := envInstance.Kubectl(t.Context(), "rollout", "restart", "-n", featureAccessPanelNS, "deploy/gameplane-api"); err != nil {
		t.Fatalf("restart: %v: %s", err, out)
	}
	featureAccessRollout(t, featureAccessPanelNS, "gameplane-api")
	stays("default retention 0", 0, count)

	p.upgrade("api.audit.retentionDays=1,api.audit.retentionKeepUndelivered=true")
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		out, err := envInstance.Kubectl(t.Context(), "logs", "-n", featureAccessPanelNS, "deploy/gameplane-api")
		if err != nil {
			return false, err.Error()
		}
		return strings.Contains(out, "audit retention kept events"), "no retention sweep that kept events yet"
	})
	stays("keep undelivered", 0, owed)

	p.upgrade("api.audit.retentionKeepUndelivered=false")
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		n := old(0)
		return n == 0, fmt.Sprintf("%d old events left after retention of one day", n)
	})
	if ok, bad := verify(); !ok {
		t.Fatalf("chain after pruning is broken at %d", bad)
	}

	// The newest event is inside the window; rewrite its actor.
	victim := int64(newest())
	p.sql("UPDATE audit_events SET actor='intruder' WHERE id=" + strconv.FormatInt(victim, 10))
	if ok, bad := verify(); ok || bad != victim {
		t.Fatalf("verify of a rewritten event %d: ok=%t firstBadId=%d", victim, ok, bad)
	}
}
