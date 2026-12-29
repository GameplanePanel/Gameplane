//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const featureAccessHook = "e2e-features-audit-hook"

type featureAccessPost struct {
	Target string `json:"target"`
	Status int    `json:"status"`
	ID     int64  `json:"id"`
	Hash   string `json:"hash"`
	Key    string `json:"key"`
}

// featureAccessPosts returns the webhook requests for one target, oldest first.
func featureAccessPosts(t *testing.T, target string) []featureAccessPost {
	t.Helper()
	out, err := envInstance.Kubectl(t.Context(), "logs", "-n", featureAccessSystemNS, "deploy/"+featureAccessHook)
	if err != nil {
		t.Fatalf("receiver logs: %v", err)
	}
	var posts []featureAccessPost
	for line := range strings.Lines(out) {
		var p featureAccessPost
		if strings.Contains(line, target) && json.Unmarshal([]byte(line), &p) == nil && p.Target == target {
			posts = append(posts, p)
		}
	}
	return posts
}

func featureAccessWaitPost(t *testing.T, target string, status, count int) []featureAccessPost {
	t.Helper()
	var posts []featureAccessPost
	envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
		posts = featureAccessPosts(t, target)
		n := 0
		for _, p := range posts {
			if p.Status == status {
				n++
			}
		}
		return n >= count, fmt.Sprintf("%d of %d %d answers for %s", n, count, status, target)
	})
	return posts
}

// featureAccessLogout records one anonymous audit event with the given target.
func featureAccessLogout(t *testing.T, anon *APIClient, target string, header map[string]string) {
	t.Helper()
	resp, _ := featureAccessSend(t, anon.HTTP, http.MethodPost, anon.BaseURL+"/auth/logout?name="+target, "", header)
	if resp.StatusCode >= 400 {
		t.Fatalf("logout: %d", resp.StatusCode)
	}
}

// One Helm upgrade turns on every external audit sink, narrows the trusted
// proxies and adds a second game namespace. Not parallel: it changes the
// shared release, and rolls it back at the end.
func TestFeatureAccess_AuditSinksAndScopes(t *testing.T) {
	gameNS := featureAccessName("fa-ns")
	namespaces := envInstance.K8s.CoreV1().Namespaces()
	createNS := func() {
		if _, err := namespaces.Create(t.Context(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: gameNS}}, metav1.CreateOptions{}); err != nil {
			t.Fatalf("create namespace: %v", err)
		}
	}
	createNS()
	// Registered before the upgrade, so it runs after the rollback.
	t.Cleanup(func() {
		err := namespaces.Delete(context.WithoutCancel(t.Context()), gameNS, metav1.DeleteOptions{})
		if err != nil && !apierrors.IsNotFound(err) {
			t.Errorf("delete namespace: %v", err)
		}
	})

	featureAccessApply(t, "webhook-receiver.yaml", nil)
	featureAccessRollout(t, featureAccessSystemNS, featureAccessHook)
	featureAccessStore(t)

	featureHelm(t,
		"--set", "api.audit.stdout=true",
		"--set", "api.audit.webhook.url=https://"+featureAccessHook+"."+featureAccessSystemNS+".svc:8443",
		"--set", "api.trustedProxies=192.0.2.0/24",
		"--set", "api.audit.s3.endpoint="+s3aEndpoint,
		"--set", "api.audit.s3.bucket="+s3aBucket,
		"--set", "api.audit.s3.prefix="+s3aPrefix,
		"--set", "api.audit.s3.region="+s3aRegion,
		"--set", "api.audit.s3.credentialsSecretRef.name="+s3aSecret,
		"--set", "operator.gameNamespaces[0]="+gameNS,
		"--set", "nativeRBAC.additionalAPIGameNamespaces[0]="+gameNS)
	anon := featureAnonymous(t)
	marker := featureAccessName("fa-sink")

	t.Run("stdout_json_lines", func(t *testing.T) {
		target := marker + "-stdout"
		featureAccessLogout(t, anon, target, nil)
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			out, err := envInstance.Kubectl(t.Context(), "logs", "-n", featureAccessSystemNS, "deploy/gameplane-api", "--since=5m")
			if err != nil {
				return false, err.Error()
			}
			for line := range strings.Lines(out) {
				var entry struct {
					Msg    string `json:"msg"`
					Method string `json:"method"`
					Path   string `json:"path"`
					Target string `json:"target"`
					Status int    `json:"status"`
				}
				if json.Unmarshal([]byte(line), &entry) == nil && entry.Msg == "audit" && entry.Target == target {
					return entry.Method == http.MethodPost && entry.Path == "/auth/logout" && entry.Status < 400,
						"audit line " + line
				}
			}
			return false, "no JSON audit line for " + target
		})
	})

	t.Run("webhook_retries_until_accepted", func(t *testing.T) {
		target := marker + "-flaky"
		featureAccessLogout(t, anon, target, nil)
		posts := featureAccessWaitPost(t, target, http.StatusOK, 1)
		if len(posts) != 3 || posts[0].Status != 500 || posts[1].Status != 500 {
			t.Fatalf("attempts: %+v", posts)
		}
		for _, p := range posts {
			if p.ID == 0 || p.Hash == "" || p.Key != p.Hash || p.Hash != posts[0].Hash {
				t.Fatalf("id, hash or Idempotency-Key differ between attempts: %+v", posts)
			}
		}
	})

	t.Run("webhook_outage_delays_events", func(t *testing.T) {
		dnsScale(t, featureAccessHook, 0)
		target := marker + "-outage"
		featureAccessLogout(t, anon, target, nil)
		dnsScale(t, featureAccessHook, 1)
		featureAccessWaitPost(t, target, http.StatusOK, 1)
	})

	for _, code := range []int{http.StatusBadRequest, http.StatusRequestEntityTooLarge} {
		t.Run("webhook_skips_events_answered_"+strconv.Itoa(code), func(t *testing.T) {
			rejected := marker + "-rej" + strconv.Itoa(code)
			after := marker + "-after" + strconv.Itoa(code)
			featureAccessLogout(t, anon, rejected, nil)
			featureAccessWaitPost(t, rejected, code, 1)
			featureAccessLogout(t, anon, after, nil)
			featureAccessWaitPost(t, after, http.StatusOK, 1)
			// Delivery is in order, so a second accepted event means the
			// refused one is settled.
			featureAccessLogout(t, anon, after+"-next", nil)
			featureAccessWaitPost(t, after+"-next", http.StatusOK, 1)
			settled := len(featureAccessPosts(t, rejected))
			envInstance.Consistently(t, 20*time.Second, 5*time.Second, func() (bool, string) {
				n := len(featureAccessPosts(t, rejected))
				return n == settled, fmt.Sprintf("refused event sent again: %d then %d", settled, n)
			})
		})
	}

	t.Run("forwarded_address_from_untrusted_peer_is_ignored", func(t *testing.T) {
		admin := featureAdmin(t)
		target := marker + "-xff"
		featureAccessLogout(t, anon, target, map[string]string{"X-Forwarded-For": "203.0.113.77"})
		got := featureAccessWaitAudit(t, admin, target, func(e featureAccessEvent) bool { return e.Target == target })
		if got.IP == "" || got.IP == "203.0.113.77" {
			t.Fatalf("audit ip %q took the header of an untrusted peer", got.IP)
		}
	})

	t.Run("namespace_role_is_bound_to_the_namespace_uid", func(t *testing.T) {
		admin := featureAdmin(t)
		roleName := featureAccessName("fa-nsrole")
		user, password, id := featureAccessUser(t, admin, "@assigned-servers-only", "fa-nsuser")
		createE2EWorkloadRole(t, admin, roleName, "local", gameNS, []string{"servers:read"})
		assignE2EWorkloadRole(t, admin, id, roleName, "local", gameNS)
		member := envInstance.cleanupAPIClient(t, user, password)
		path := "/servers?namespace=" + gameNS
		tmpl, server := featureAccessName("fa-ns-tmpl"), featureAccessName("fa-ns-server")
		applyBusyboxTemplate(t, tmpl)
		lists := func(c *APIClient) (bool, string) {
			resp, raw, err := c.Get(path)
			if err != nil {
				return false, err.Error()
			}
			_ = resp.Body.Close()
			return resp.StatusCode == http.StatusOK && strings.Contains(string(raw), server), fmt.Sprintf("%d %s", resp.StatusCode, raw)
		}
		featureAccessBareServer(t, gameNS, server, tmpl)
		envInstance.Eventually(t, time.Minute, func() (bool, string) { return lists(member) })

		roles, bindings := envInstance.K8s.RbacV1().Roles(gameNS), envInstance.K8s.RbacV1().RoleBindings(gameNS)
		chartRoles, err := roles.List(t.Context(), metav1.ListOptions{})
		if err != nil {
			t.Fatalf("chart Roles in %s: %v", gameNS, err)
		}
		chart, err := bindings.List(t.Context(), metav1.ListOptions{})
		if err != nil || len(chart.Items) == 0 {
			t.Fatalf("chart RoleBindings in %s: %v", gameNS, err)
		}
		if err := namespaces.Delete(t.Context(), gameNS, metav1.DeleteOptions{}); err != nil {
			t.Fatalf("delete namespace: %v", err)
		}
		envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
			_, err := namespaces.Get(t.Context(), gameNS, metav1.GetOptions{})
			return apierrors.IsNotFound(err), fmt.Sprintf("namespace still there: %v", err)
		})
		createNS()
		// Same name, same permissions for the API: only the UID differs.
		for _, r := range chartRoles.Items {
			r.ObjectMeta = metav1.ObjectMeta{Name: r.Name, Labels: r.Labels, Annotations: r.Annotations}
			if _, err := roles.Create(t.Context(), &r, metav1.CreateOptions{}); err != nil {
				t.Fatalf("restore Role %s: %v", r.Name, err)
			}
		}
		for _, b := range chart.Items {
			b.ObjectMeta = metav1.ObjectMeta{Name: b.Name, Labels: b.Labels, Annotations: b.Annotations}
			if _, err := bindings.Create(t.Context(), &b, metav1.CreateOptions{}); err != nil {
				t.Fatalf("restore RoleBinding %s: %v", b.Name, err)
			}
		}
		featureAccessBareServer(t, gameNS, server, tmpl)
		envInstance.Eventually(t, time.Minute, func() (bool, string) { return lists(admin) })
		if seen, raw := lists(member); seen {
			t.Fatalf("grant reached a recreated namespace: %s", raw)
		}
		resp, raw, err := member.Get("/servers/" + server + "?namespace=" + gameNS)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode < 400 || resp.StatusCode >= 500 {
			t.Fatalf("server in a recreated namespace: %d %s", resp.StatusCode, raw)
		}
	})

	// Last: it fills the backlog of every sink.
	t.Run("s3_batches_are_bounded", func(t *testing.T) {
		featureAccessS3Limits(t, anon, marker)
	})
}

// featureAccessBareServer creates a stopped server. Its namespace, or the
// caller, removes it.
func featureAccessBareServer(t *testing.T, ns, name, tmpl string) {
	t.Helper()
	servers := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns)
	if _, err := servers.Create(t.Context(), &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1", "kind": "GameServer",
		"metadata": map[string]any{"name": name},
		"spec":     map[string]any{"templateRef": map[string]any{"name": tmpl}, "suspend": true},
	}}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create GameServer %s/%s: %v", ns, name, err)
	}
}

// featureAccessStore deploys the S3 fixture and makes the audit bucket.
func featureAccessStore(t *testing.T) {
	t.Helper()
	abs, err := filepath.Abs(filepath.Join("fixtures", s3aFixture))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if out, err := envInstance.Kubectl(context.WithoutCancel(t.Context()), "delete", "-f", abs, "--ignore-not-found"); err != nil {
			t.Errorf("delete the object store: %v\n%s", err, out)
		}
	})
	envInstance.ApplyYAML(t, s3aFixture)
	dnsRollout(t, s3aStore)
	client, stop := s3aClient(t.Context(), t, fixtureTLSTransport(t))
	defer stop()
	s3aMakeBucket(t.Context(), t, client)
}

// featureAccessS3Limits holds the store back while events pile up, then checks
// no object holds more than 100 events or runs past 1 MiB by more than the
// event that reaches it.
func featureAccessS3Limits(t *testing.T, anon *APIClient, marker string) {
	t.Helper()
	const maxBytes, bigTarget = 1 << 20, 30_000
	// The store keeps its data in an emptyDir: it comes back empty.
	dnsScale(t, s3aStore, 0)
	for i := range 150 {
		featureAccessLogout(t, anon, fmt.Sprintf("%s-small-%d", marker, i), nil)
	}
	for i := range 60 {
		featureAccessLogout(t, anon, fmt.Sprintf("%s-big-%d-%s", marker, i, strings.Repeat("x", bigTarget)), nil)
	}
	last := marker + "-last"
	featureAccessLogout(t, anon, last, nil)
	dnsScale(t, s3aStore, 1)
	store, stop := s3aClient(t.Context(), t, fixtureTLSTransport(t))
	defer stop()
	s3aMakeBucket(t.Context(), t, store)

	var objects []s3aObject
	cut := false
	envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
		got, err := s3aRead(t.Context(), t, store)
		if err != nil {
			return false, err.Error()
		}
		objects, cut = got, false
		for _, o := range objects {
			info, err := store.StatObject(t.Context(), s3aBucket, o.key, minio.StatObjectOptions{})
			if err != nil {
				return false, err.Error()
			}
			if info.Size > maxBytes+2*bigTarget {
				t.Fatalf("object %s holds %d bytes", o.key, info.Size)
			}
			if len(o.lines) > 100 {
				t.Fatalf("object %s holds %d events", o.key, len(o.lines))
			}
			cut = cut || info.Size >= maxBytes && len(o.lines) < 100
		}
		// Everything sent after the outage began: 211 events.
		n := 0
		for _, o := range objects {
			n += len(o.lines)
		}
		return n >= 211, fmt.Sprintf("%d events in %d objects", n, len(objects))
	})
	full := false
	for _, o := range objects {
		full = full || len(o.lines) == 100
	}
	if !full || !cut {
		t.Fatalf("a backlog of 211 events made %d objects, one of 100 events: %t, one ended by its size: %t", len(objects), full, cut)
	}
}
