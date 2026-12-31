//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

const featureAlertsSinkLabel = "gameplane.local/notification-sink"

// featureAlertsSinks is the state the notification subtests share: the sinks
// of this run, their Secrets and where the API stores them.
type featureAlertsSinks struct {
	admin    *APIClient
	id       string
	instance string
	ns       string
	secrets  []string
}

// sink is one entry of the notifications settings section.
func (s *featureAlertsSinks) sink(name, kind string, events ...string) map[string]any {
	full := "fa-" + name + "-" + s.id
	out := map[string]any{"name": full, "kind": kind, "enabled": true, "configRef": "gameplane-notify-" + full}
	if len(events) > 0 {
		out["events"] = events
	}
	return out
}

func (s *featureAlertsSinks) path(prefix, name string) string {
	return "/" + prefix + "/" + s.id + "/" + name
}

func (s *featureAlertsSinks) url(path string) string {
	return "https://" + featureAlertsSinkHost + ":8443" + path
}

// put stores one sink's credentials through the API, which creates the Secret.
func (s *featureAlertsSinks) put(t *testing.T, name string, body map[string]string) {
	t.Helper()
	full := "fa-" + name + "-" + s.id
	featureAlertsDo(t, s.admin, http.MethodPut, "/admin/notifications/sinks/"+full+"/secret", body, http.StatusOK)
	s.secrets = append(s.secrets, full)
}

func (s *featureAlertsSinks) webhook(t *testing.T, name, url string) {
	t.Helper()
	s.put(t, name, map[string]string{"kind": "webhook", "url": url})
}

func (s *featureAlertsSinks) mail(t *testing.T, name, port, mode string, auth bool) {
	t.Helper()
	body := map[string]string{"kind": "smtp", "host": featureAlertsSinkHost, "port": port, "tls": mode,
		"from": name + "-" + s.id + "@example.test", "to": "ops@example.test, second@example.test"}
	if auth {
		body["username"], body["password"] = "mailer-"+name, "mail-secret-"+s.id
	}
	s.put(t, name, body)
}

func (s *featureAlertsSinks) save(t *testing.T, sinks ...map[string]any) {
	t.Helper()
	if sinks == nil {
		sinks = []map[string]any{} // null is refused
	}
	featureAlertsDo(t, s.admin, http.MethodPut, "/admin/config/notifications", map[string]any{"sinks": sinks}, http.StatusOK)
}

// testSend calls the test endpoint, waiting out its rate limit, and returns
// the response body.
func (s *featureAlertsSinks) testSend(t *testing.T, name string, want int) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	resp, body, err := i18nNotifyTestSend(ctx, s.admin, "fa-"+name+"-"+s.id)
	if err != nil {
		t.Fatalf("test send %s: %v", name, err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != want {
		t.Fatalf("test send %s = %d %s, want %d", name, resp.StatusCode, body, want)
	}
	return string(body)
}

// waitReachable retries a test send to a sink of its own until the API reaches
// the sink's Service. A Pod can be ready a moment before its Service forwards
// to it, and no other check may read that as a refused delivery.
func (s *featureAlertsSinks) waitReachable(t *testing.T, name string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		resp, body, err := i18nNotifyTestSend(ctx, s.admin, "fa-"+name+"-"+s.id)
		if err != nil {
			t.Fatalf("test send %s: %v", name, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusBadGateway {
			t.Fatalf("test send %s = %d %s, want 200 or 502", name, resp.StatusCode, body)
		}
		return resp.StatusCode == http.StatusOK, fmt.Sprintf("test send %s = %d %s", name, resp.StatusCode, body)
	})
}

// mailFrom matches a delivered mail of one SMTP sink that contains part.
func (s *featureAlertsSinks) mailFrom(name, part string) func(featureAlertsRecord) bool {
	return func(r featureAlertsRecord) bool {
		return r.Proto == "smtp" && r.Sender == name+"-"+s.id+"@example.test" && strings.Contains(r.Data, part)
	}
}

// featureAlertsDeliveries reads gameplane_notify_deliveries_total from the
// API's metrics port.
func featureAlertsDeliveries(t *testing.T, port int, kind, result string) float64 {
	t.Helper()
	status, body := featureAlertsGet(t, fmt.Sprintf("http://127.0.0.1:%d/metrics", port), "")
	if status != http.StatusOK {
		t.Fatalf("GET /metrics = %d", status)
	}
	v, _ := featureAlertsSeries(body, "gameplane_notify_deliveries_total", `kind="`+kind+`"`, `result="`+result+`"`)
	return v
}

// featureAlertsInstanceName sets general.instanceName and restores it.
func featureAlertsInstanceName(t *testing.T, admin *APIClient, name string) {
	t.Helper()
	prior, had := i18nConfigSection(t, admin, "general")
	if !had {
		prior = json.RawMessage(`{"instanceName":"","externalURL":"","defaultNamespace":"gameplane-games"}`)
	}
	t.Cleanup(func() {
		featureAlertsDo(t, admin, http.MethodPut, "/admin/config/general", prior, http.StatusOK)
	})
	var general map[string]any
	if err := json.Unmarshal(prior, &general); err != nil {
		t.Fatalf("decode general settings: %v", err)
	}
	general["instanceName"] = name
	featureAlertsDo(t, admin, http.MethodPut, "/admin/config/general", general, http.StatusOK)
}

func featureAlertsFailingBackup(t *testing.T, name, server string) {
	t.Helper()
	createBackup(t, ocGamesNS, name, server, "e2e-restic-creds", "repo")
}

func featureAlertsSecret(t *testing.T, ns, name string) *corev1.Secret {
	t.Helper()
	secret, err := envInstance.K8s.CoreV1().Secrets(ns).Get(t.Context(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get Secret %s/%s: %v", ns, name, err)
	}
	return secret
}

// TestFeatureAlerts_Notifications runs the notification claims in order. It is
// not parallel: it owns the notifications and general settings, and every
// enabled sink receives every event of the cluster.
func TestFeatureAlerts_Notifications(t *testing.T) {
	admin := featureAdmin(t)
	id := featureAlertsID()
	s := &featureAlertsSinks{admin: admin, id: id, instance: "fa-inst-" + id}
	s.ns = "gameplane-system"
	api, err := envInstance.K8s.AppsV1().Deployments("gameplane-system").Get(t.Context(), "gameplane-api", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get the API deployment: %v", err)
	}
	for _, env := range api.Spec.Template.Spec.Containers[0].Env {
		if env.Name == "GAMEPLANE_CREDENTIALS_NAMESPACE" && env.Value != "" {
			s.ns = env.Value
		}
	}
	featureAlertsStartSink(t)
	featureAlertsInstanceName(t, admin, s.instance)
	t.Cleanup(func() {
		featureAlertsDo(t, admin, http.MethodPut, "/admin/config/notifications", map[string]any{"sinks": []any{}}, http.StatusOK)
		for _, name := range s.secrets {
			resp, _, err := admin.Delete("/admin/notifications/sinks/" + name + "/secret")
			if err == nil {
				_ = resp.Body.Close()
			}
		}
	})
	metricsPort, stop := envInstance.PortForward(t, "gameplane-system", "deploy/gameplane-api", 9090)
	defer stop()

	// A Secret made by hand, as an external controller or GitOps would.
	external := "fa-external-" + id
	secrets := envInstance.K8s.CoreV1().Secrets(s.ns)
	handMade := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: external, Namespace: s.ns, Labels: map[string]string{featureAlertsSinkLabel: "true"}},
		StringData: map[string]string{"url": s.url(s.path("hook", "external"))},
	}
	if _, err := secrets.Create(t.Context(), handMade, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create external Secret: %v", err)
	}
	t.Cleanup(func() { _ = secrets.Delete(context.WithoutCancel(t.Context()), external, metav1.DeleteOptions{}) })

	s.put(t, "hook", map[string]string{"kind": "webhook", "url": s.url(s.path("hook", "webhook")), "authorization": "Token hook-" + id})
	s.put(t, "discord", map[string]string{"kind": "discord", "url": s.url(s.path("hook", "discord"))})
	s.put(t, "slack", map[string]string{"kind": "slack", "url": s.url(s.path("hook", "slack"))})
	s.put(t, "ntfy", map[string]string{"kind": "ntfy", "url": s.url(s.path("hook", "ntfy")), "token": "ntfy-token-" + id})
	s.mail(t, "smtpstart", "2525", "", true)
	s.mail(t, "smtpimplicit", "2465", "implicit", true)
	s.mail(t, "smtpnone", "2526", "none", false)
	s.mail(t, "authplain", "2526", "none", true)
	s.mail(t, "nostarttls", "2526", "", false)
	s.webhook(t, "optin", s.url(s.path("hook", "optin")))
	s.webhook(t, "retry", s.url(s.path("fail/2", "retry")))
	s.webhook(t, "refused", s.url(s.path("status/404", "refused")))
	s.webhook(t, "ready", s.url(s.path("hook", "ready")))

	disabled := func(name, kind string) map[string]any {
		out := s.sink(name, kind)
		out["enabled"] = false
		return out
	}
	externalSink := s.sink("ext", "webhook")
	externalSink["configRef"] = external
	noSecret := s.sink("nosecret", "webhook")
	delete(noSecret, "configRef")
	// Order matters: one worker delivers to the sinks in this order.
	s.save(t,
		s.sink("hook", "webhook"), s.sink("discord", "discord"), s.sink("slack", "slack"), s.sink("ntfy", "ntfy"),
		s.sink("smtpstart", "smtp"), s.sink("smtpimplicit", "smtp"), s.sink("smtpnone", "smtp"),
		disabled("authplain", "smtp"), disabled("nostarttls", "smtp"), disabled("ready", "webhook"), externalSink,
		s.sink("optin", "webhook", "backup.succeeded", "restore.succeeded"),
		s.sink("retry", "webhook"), s.sink("refused", "webhook"), noSecret,
	)
	s.waitReachable(t, "ready")

	t.Run("the API stores webhook, ntfy and SMTP settings in labelled Secrets", func(t *testing.T) {
		for name, want := range map[string]map[string]string{
			"hook": {"url": s.url(s.path("hook", "webhook")), "authorization": "Token hook-" + id},
			"ntfy": {"url": s.url(s.path("hook", "ntfy")), "authorization": "Bearer ntfy-token-" + id},
			"smtpimplicit": {"host": featureAlertsSinkHost, "port": "2465", "tls": "implicit", "username": "mailer-smtpimplicit",
				"password": "mail-secret-" + id, "from": "smtpimplicit-" + id + "@example.test"},
		} {
			secret := featureAlertsSecret(t, s.ns, "gameplane-notify-fa-"+name+"-"+id)
			if secret.Labels[featureAlertsSinkLabel] != "true" || secret.Labels["gameplane.local/managed-by"] != "gameplane-api" {
				t.Errorf("%s: labels = %v, want the sink and managed-by labels", name, secret.Labels)
			}
			for key, value := range want {
				if got := string(secret.Data[key]); got != value {
					t.Errorf("%s: Secret key %s = %q, want %q", name, key, got, value)
				}
			}
		}
	})

	t.Run("each kind gets its own payload format", func(t *testing.T) {
		for _, name := range []string{"hook", "discord", "slack", "ntfy", "smtpstart", "smtpimplicit", "smtpnone"} {
			s.testSend(t, name, http.StatusOK)
		}
		hook := featureAlertsSinkWait(t, "the webhook test", featureAlertsPost(s.path("hook", "webhook"), `"type":"test"`))[0]
		var payload map[string]any
		if err := json.Unmarshal([]byte(hook.Body), &payload); err != nil {
			t.Fatalf("webhook body %q: %v", hook.Body, err)
		}
		if payload["instance"] != s.instance || payload["test"] != true || payload["ts"] == nil {
			t.Errorf("webhook payload = %s, want instance %q, test true and ts", hook.Body, s.instance)
		}
		if hook.Headers["Authorization"] != "Token hook-"+id || hook.Headers["Content-Type"] != "application/json" {
			t.Errorf("webhook headers = %v", hook.Headers)
		}
		discord := featureAlertsSinkWait(t, "the Discord test", featureAlertsPost(s.path("hook", "discord")))[0]
		var embeds struct {
			Embeds []struct {
				Title       string `json:"title"`
				Description string `json:"description"`
				Color       int    `json:"color"`
				Timestamp   string `json:"timestamp"`
			} `json:"embeds"`
		}
		if err := json.Unmarshal([]byte(discord.Body), &embeds); err != nil || len(embeds.Embeds) != 1 ||
			embeds.Embeds[0].Title != "["+s.instance+"] test notification" || embeds.Embeds[0].Color != 0x5865F2 ||
			embeds.Embeds[0].Description == "" || embeds.Embeds[0].Timestamp == "" {
			t.Errorf("Discord body = %s, want one blurple embed", discord.Body)
		}
		slack := featureAlertsSinkWait(t, "the Slack test", featureAlertsPost(s.path("hook", "slack")))[0]
		var message map[string]string
		if err := json.Unmarshal([]byte(slack.Body), &message); err != nil || len(message) != 1 ||
			!strings.HasPrefix(message["text"], ":white_check_mark: ["+s.instance+"] test notification") {
			t.Errorf("Slack body = %s, want one text field", slack.Body)
		}
		ntfy := featureAlertsSinkWait(t, "the ntfy test", featureAlertsPost(s.path("hook", "ntfy")))[0]
		if ntfy.Headers["Title"] != "["+s.instance+"] test notification" || ntfy.Headers["Priority"] != "default" ||
			ntfy.Headers["Tags"] != "white_check_mark" || ntfy.Headers["Authorization"] != "Bearer ntfy-token-"+id ||
			!strings.HasPrefix(ntfy.Headers["Content-Type"], "text/plain") || strings.HasPrefix(ntfy.Body, "{") || ntfy.Body == "" {
			t.Errorf("ntfy request: headers %v body %q, want metadata in headers and a plain body", ntfy.Headers, ntfy.Body)
		}
	})

	t.Run("SMTP delivers with starttls by default, implicit TLS and none", func(t *testing.T) {
		for _, c := range []struct {
			name, user string
			port       int
			tls        bool
		}{
			{"smtpstart", "mailer-smtpstart", 2525, true},
			{"smtpimplicit", "mailer-smtpimplicit", 2465, true},
			{"smtpnone", "", 2526, false},
		} {
			mail := featureAlertsSinkWait(t, "the mail of "+c.name, s.mailFrom(c.name, "Type:      test"))[0]
			if mail.Port != c.port || mail.TLS != c.tls || mail.User != c.user ||
				!slices.Equal(mail.To, []string{"ops@example.test", "second@example.test"}) {
				t.Errorf("%s: port %d tls %v user %q to %v", c.name, mail.Port, mail.TLS, mail.User, mail.To)
			}
			if !strings.Contains(mail.Data, "Subject: ["+s.instance+"] test notification") ||
				!strings.Contains(mail.Data, "Content-Type: text/plain") {
				t.Errorf("%s: mail = %q, want a plain-text mail with the subject", c.name, mail.Data)
			}
		}
		// The default mode never falls back to plain text.
		s.testSend(t, "nostarttls", http.StatusBadGateway)
		if got := featureAlertsSinkRecords(t, s.mailFrom("nostarttls", "")); len(got) != 0 {
			t.Errorf("a default-mode sink sent mail without STARTTLS: %+v", got)
		}
	})

	t.Run("authentication is refused with tls none", func(t *testing.T) {
		s.testSend(t, "authplain", http.StatusBadGateway)
		got := featureAlertsSinkRecords(t, func(r featureAlertsRecord) bool {
			return r.User == "mailer-authplain" || r.Sender == "authplain-"+id+"@example.test"
		})
		if len(got) != 0 {
			t.Errorf("credentials or mail crossed an unencrypted connection: %+v", got)
		}
	})

	sent := featureAlertsDeliveries(t, metricsPort, "webhook", "sent")
	failed := featureAlertsDeliveries(t, metricsPort, "webhook", "failed")
	skipped := featureAlertsDeliveries(t, metricsPort, "webhook", "skipped_no_secret")

	backup, restore := "fa-bk-"+id, "fa-rs-"+id

	t.Run("failed backups and restores alert every default sink", func(t *testing.T) {
		featureAlertsFailingBackup(t, backup, "fa-missing-"+id)
		createRestore(t, ocGamesNS, restore, "fa-missing-"+id, "fa-missing-"+id)
		for kind, object := range map[string]string{"Backup": backup, "Restore": restore} {
			event := strings.ToLower(kind) + ".failed"
			for _, path := range []string{s.path("hook", "webhook"), s.path("hook", "external")} {
				got := featureAlertsSinkWait(t, event+" on "+path, featureAlertsPost(path, `"name":"`+object+`"`))[0]
				var p map[string]any
				if err := json.Unmarshal([]byte(got.Body), &p); err != nil {
					t.Fatalf("payload %q: %v", got.Body, err)
				}
				message, _ := p["message"].(string)
				if p["type"] != event || p["kind"] != kind || p["namespace"] != ocGamesNS || message == "" ||
					p["instance"] != s.instance || p["ts"] == nil {
					t.Errorf("payload = %s, want type %s, kind, name, namespace, message, instance and ts", got.Body, event)
				}
			}
		}
		discord := featureAlertsSinkWait(t, "the Discord alert", featureAlertsPost(s.path("hook", "discord"), backup))[0]
		if !strings.Contains(discord.Body, `"color":15548997`) || !strings.Contains(discord.Body, "backup failed") {
			t.Errorf("Discord alert = %s, want a red embed", discord.Body)
		}
		slack := featureAlertsSinkWait(t, "the Slack alert", featureAlertsPost(s.path("hook", "slack"), backup))[0]
		if !strings.Contains(slack.Body, `:red_circle:`) {
			t.Errorf("Slack alert = %s, want the red marker", slack.Body)
		}
		ntfy := featureAlertsSinkWait(t, "the ntfy alert", func(r featureAlertsRecord) bool {
			return r.Path == s.path("hook", "ntfy") && strings.Contains(r.Headers["Title"], backup)
		})[0]
		if ntfy.Headers["Priority"] != "high" || ntfy.Headers["Tags"] != "rotating_light" {
			t.Errorf("ntfy alert headers = %v, want high priority", ntfy.Headers)
		}
		mail := featureAlertsSinkWait(t, "the mail alert", s.mailFrom("smtpstart", backup))[0]
		for _, want := range []string{"Type:      backup.failed", "Resource:  Backup " + ocGamesNS + "/" + backup, "Instance:  " + s.instance} {
			if !strings.Contains(mail.Data, want) {
				t.Errorf("mail lacks %q: %s", want, mail.Data)
			}
		}
	})

	t.Run("5xx responses are retried twice with backoff, 4xx are not", func(t *testing.T) {
		var tries []featureAlertsRecord
		envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
			// Both events reaching the sink after "retry" proves they are
			// through it, so later attempts can no longer appear.
			last := featureAlertsSinkRecords(t, featureAlertsPost(s.path("status/404", "refused"), restore))
			both := featureAlertsSinkRecords(t, featureAlertsPost(s.path("status/404", "refused"), backup))
			tries = featureAlertsSinkRecords(t, featureAlertsPost(s.path("fail/2", "retry")))
			return len(last) > 0 && len(both) > 0, fmt.Sprintf("%d attempts on the retry sink", len(tries))
		})
		// Whichever event comes first meets the two 500s; the other gets 204.
		if len(tries) != 4 || tries[1].Body != tries[0].Body || tries[2].Body != tries[0].Body || tries[3].Body == tries[0].Body {
			t.Fatalf("attempts = %+v, want 3 of the first event (two 500s, then 204) and 1 of the second", tries)
		}
		if first, second := tries[1].At-tries[0].At, tries[2].At-tries[1].At; first < 1.9 || second < 7.9 {
			t.Errorf("backoffs = %.1fs and %.1fs, want 2s and 8s", first, second)
		}
		if got := featureAlertsSinkRecords(t, featureAlertsPost(s.path("status/404", "refused"), backup)); len(got) != 1 {
			t.Errorf("a 404 sink got %d attempts, want 1", len(got))
		}
	})

	t.Run("deliveries are counted as sent, failed and skipped", func(t *testing.T) {
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			a := featureAlertsDeliveries(t, metricsPort, "webhook", "sent")
			b := featureAlertsDeliveries(t, metricsPort, "webhook", "failed")
			c := featureAlertsDeliveries(t, metricsPort, "webhook", "skipped_no_secret")
			// Two events: hook, external and retry send, refused fails and
			// nosecret is skipped.
			return a >= sent+6 && b >= failed+2 && c >= skipped+2,
				fmt.Sprintf("sent %v->%v failed %v->%v skipped %v->%v", sent, a, failed, b, skipped, c)
		})
	})

	t.Run("backup and restore success are opt-in", func(t *testing.T) {
		ensureResticRepo(t)
		template, server := "fa-ok-tmpl-"+id, "fa-ok-"+id
		applyBusyboxTemplate(t, template)
		applyBusyboxGameServer(t, ocGamesNS, server, template)
		waitPVCBound(t, ocGamesNS, server+"-data", 2*time.Minute)
		envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
			ready, err := envInstance.PodIsReady(t.Context(), ocGamesNS, server+"-0")
			return ready, fmt.Sprint(err)
		})
		good, back := "fa-goodbk-"+id, "fa-goodrs-"+id
		createBackup(t, ocGamesNS, good, server, "e2e-restic-creds", "repo")
		waitBackupSucceeded(t, ocGamesNS, good, 5*time.Minute)
		createRestore(t, ocGamesNS, back, server, good)
		waitRestoreSucceeded(t, ocGamesNS, back, 5*time.Minute)
		for _, c := range [][2]string{{"backup.succeeded", good}, {"restore.succeeded", back}} {
			featureAlertsSinkWait(t, c[0], featureAlertsPost(s.path("hook", "optin"), `"type":"`+c[0]+`"`, c[1]))
			// hook is delivered before optin, so it was already passed over.
			if got := featureAlertsSinkRecords(t, featureAlertsPost(s.path("hook", "webhook"), c[1], `"type":"`+c[0]+`"`)); len(got) != 0 {
				t.Errorf("a sink with no event filter received %s", c[0])
			}
		}
		if got := featureAlertsSinkRecords(t, featureAlertsPost(s.path("hook", "optin"), backup)); len(got) != 0 {
			t.Errorf("a sink that selected only successes received a failure: %s", got[0].Body)
		}
	})

	t.Run("an unhealthy server alerts and then recovers", func(t *testing.T) {
		template, server := "fa-sick-tmpl-"+id, "fa-sick-"+id
		tmpl := newBusyboxTemplate(template)
		if err := unstructured.SetNestedSlice(tmpl.Object,
			[]any{"sh", "-c", `[ "$FEATURE_OK" = yes ] && exec sleep 100000; exit 1`}, "spec", "command"); err != nil {
			t.Fatal(err)
		}
		applyBusyboxResource(t, envInstance.Dyn.Resource(gameTemplateGVR), tmpl)
		applyBusyboxGameServer(t, ocGamesNS, server, template)
		path := s.path("hook", "webhook")
		sick := featureAlertsSinkWait(t, "server.unhealthy", featureAlertsPost(path, `"type":"server.unhealthy"`, server))[0]
		if !strings.Contains(sick.Body, `"kind":"GameServer"`) || !strings.Contains(sick.Body, `"reason":"`) {
			t.Errorf("unhealthy payload = %s", sick.Body)
		}
		if _, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(ocGamesNS).Patch(t.Context(), server, types.MergePatchType,
			[]byte(`{"spec":{"env":[{"name":"FEATURE_OK","value":"yes"}]}}`), metav1.PatchOptions{}); err != nil {
			t.Fatalf("fix the server: %v", err)
		}
		featureAlertsSinkWait(t, "server.recovered", featureAlertsPost(path, `"type":"server.recovered"`, server))
		if got := featureAlertsSinkRecords(t, featureAlertsPost(path, `"type":"server.unhealthy"`, server)); len(got) != 1 {
			t.Errorf("server.unhealthy was sent %d times for one outage", len(got))
		}
	})

	t.Run("hand-made Secrets are used, rotated in Kubernetes and left alone by the panel", func(t *testing.T) {
		rotated := s.path("hook", "rotated")
		patch := fmt.Sprintf(`{"stringData":{"url":%q}}`, s.url(rotated))
		if _, err := secrets.Patch(t.Context(), external, types.MergePatchType, []byte(patch), metav1.PatchOptions{}); err != nil {
			t.Fatalf("rotate external Secret: %v", err)
		}
		s.testSend(t, "ext", http.StatusOK)
		featureAlertsSinkWait(t, "the rotated URL", featureAlertsPost(rotated))
		route := "/admin/notifications/sinks/fa-ext-" + id + "/secret"
		featureAlertsDo(t, admin, http.MethodPut, route,
			map[string]string{"kind": "webhook", "url": s.url(s.path("hook", "takeover"))}, http.StatusConflict)
		featureAlertsDo(t, admin, http.MethodDelete, route, nil, http.StatusConflict)
		if got := string(featureAlertsSecret(t, s.ns, external).Data["url"]); got != s.url(rotated) {
			t.Errorf("the panel changed the external Secret: url = %q", got)
		}
		// Its own credential it does replace and remove.
		own := "fa-own-" + id
		s.webhook(t, "own", s.url(s.path("hook", "one")))
		s.webhook(t, "own", s.url(s.path("hook", "two")))
		if got := string(featureAlertsSecret(t, s.ns, "gameplane-notify-"+own).Data["url"]); got != s.url(s.path("hook", "two")) {
			t.Errorf("replaced url = %q", got)
		}
		featureAlertsDo(t, admin, http.MethodDelete, "/admin/notifications/sinks/"+own+"/secret", nil, http.StatusNoContent)
		if _, err := secrets.Get(t.Context(), "gameplane-notify-"+own, metav1.GetOptions{}); err == nil {
			t.Error("the panel's own Secret still exists after DELETE")
		}
	})

	t.Run("blocked destinations are refused at dial time and tokens stay out of errors", func(t *testing.T) {
		featureAlertsGuard(t, s)
	})

	t.Run("a stalled sink blocks no request and the bounded queue drops", func(t *testing.T) {
		s.webhook(t, "stall", s.url(s.path("stall/60", "slow")))
		healthy := s.sink("hook", "webhook")
		healthy["enabled"] = false
		label := "feature-alerts-flood-" + id
		backups := envInstance.Dyn.Resource(backupGVR).Namespace(ocGamesNS)
		t.Cleanup(func() {
			s.save(t)
			ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 3*time.Minute)
			defer cancel()
			if err := backups.DeleteCollection(ctx, metav1.DeleteOptions{}, metav1.ListOptions{LabelSelector: "feature=" + label}); err != nil {
				t.Errorf("delete the flood of backups: %v", err)
			}
		})
		s.save(t, s.sink("stall", "webhook"), healthy)
		before := featureAlertsDeliveries(t, metricsPort, "queue", "dropped")
		// More than the 256 queued events plus the one being delivered.
		var manifest strings.Builder
		for i := range 290 {
			fmt.Fprintf(&manifest, "---\napiVersion: gameplane.local/v1alpha1\nkind: Backup\n"+
				"metadata: {name: fa-flood-%s-%d, namespace: %s, labels: {feature: %s}}\n"+
				"spec: {serverRef: {name: fa-missing}, repoRef: {name: e2e-restic-creds, key: repo}, strategy: restic-snapshot, quiesce: false}\n",
				id, i, ocGamesNS, label)
		}
		if out, err := envInstance.KubectlWithStdin(t.Context(), manifest.String(), "apply", "-f", "-"); err != nil {
			t.Fatalf("create the flood of backups: %v\n%s", err, out)
		}
		envInstance.Eventually(t, 5*time.Minute, func() (bool, string) {
			got := featureAlertsDeliveries(t, metricsPort, "queue", "dropped")
			return got > before, fmt.Sprintf("dropped = %v, before %v", got, before)
		})
		featureAlertsSinkWait(t, "the stalled delivery", featureAlertsPost(s.path("stall/60", "slow")))
		// The worker is stuck on the stalled sink; requests still work.
		s.testSend(t, "hook", http.StatusOK)
		start := time.Now()
		featureAlertsDo(t, admin, http.MethodGet, "/admin/config/", nil, http.StatusOK)
		if took := time.Since(start); took > 5*time.Second {
			t.Errorf("a request took %v while a sink stalled", took)
		}
	})
}

// featureAlertsGuard points sinks at addresses netguard refuses and checks
// the API log for the refusal and for the absence of the URLs' token.
func featureAlertsGuard(t *testing.T, s *featureAlertsSinks) {
	t.Helper()
	token := "capability-" + s.id + "-token"
	// A hostname that resolves to a blocked (multicast) address: only a check
	// at dial time can see it.
	name := "fa-blocked-" + s.id
	services := envInstance.K8s.CoreV1().Services("gameplane-system")
	if _, err := services.Create(t.Context(), &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       corev1.ServiceSpec{ClusterIP: corev1.ClusterIPNone, Ports: []corev1.ServicePort{{Name: "https", Port: 8443}}},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create Service: %v", err)
	}
	t.Cleanup(func() { _ = services.Delete(context.WithoutCancel(t.Context()), name, metav1.DeleteOptions{}) })
	epSlices := envInstance.K8s.DiscoveryV1().EndpointSlices("gameplane-system")
	portName, port := "https", int32(8443)
	if _, err := epSlices.Create(t.Context(), &discoveryv1.EndpointSlice{
		ObjectMeta:  metav1.ObjectMeta{Name: name, Labels: map[string]string{discoveryv1.LabelServiceName: name}},
		AddressType: discoveryv1.AddressTypeIPv4,
		Endpoints:   []discoveryv1.Endpoint{{Addresses: []string{"239.255.0.1"}}},
		Ports:       []discoveryv1.EndpointPort{{Name: &portName, Port: &port}},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create EndpointSlice: %v", err)
	}
	t.Cleanup(func() { _ = epSlices.Delete(context.WithoutCancel(t.Context()), name, metav1.DeleteOptions{}) })
	host := name + ".gameplane-system.svc"
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		out, err := envInstance.Kubectl(t.Context(), "exec", "-n", "gameplane-system", "deploy/feature-alerts-sink", "--",
			"python", "-c", "import socket,sys; print(socket.gethostbyname(sys.argv[1]))", host)
		return err == nil && strings.TrimSpace(out) == "239.255.0.1", out
	})

	blocked := map[string]string{
		"linklocal":   "169.254.1.1",
		"metadata":    "169.254.169.254",
		"unspecified": "0.0.0.0",
		"multicast":   "224.0.0.1",
		"nat64":       "[64:ff9b::a9fe:a9fe]",
		"resolved":    host + ":8443",
	}
	var sinks []map[string]any
	for sink, address := range blocked {
		s.webhook(t, sink, "https://"+address+"/"+token)
		sinks = append(sinks, s.sink(sink, "webhook"))
	}
	// A transient failure is logged too, after its retries.
	s.webhook(t, "nowhere", "https://fa-nowhere-"+s.id+".invalid/"+token)
	control := s.path("hook", token)
	s.webhook(t, "control", s.url(control))
	sinks = append(sinks, s.sink("nowhere", "webhook"), s.sink("control", "webhook"))
	s.save(t, sinks...)

	s.testSend(t, "multicast", http.StatusBadGateway)
	if body := s.testSend(t, "nowhere", http.StatusBadGateway); strings.Contains(body, token) {
		t.Errorf("the test response carries the URL token: %s", body)
	}

	backup := "fa-guardbk-" + s.id
	featureAlertsFailingBackup(t, backup, "fa-missing-"+s.id)
	// The last sink, so every other delivery has ended when it arrives.
	featureAlertsSinkWait(t, "the allowed control delivery", featureAlertsPost(control, backup))

	logs := featureAlertsKubectl(t, "logs", "-n", "gameplane-system", "deploy/gameplane-api", "--since=15m")
	failures := map[string][]string{}
	for _, line := range strings.Split(logs, "\n") {
		var entry struct {
			Msg  string `json:"msg"`
			Sink string `json:"sink"`
			Err  string `json:"err"`
		}
		if json.Unmarshal([]byte(line), &entry) == nil && entry.Msg == "notification delivery failed" {
			failures[entry.Sink] = append(failures[entry.Sink], entry.Err)
		}
	}
	for sink := range blocked {
		got := failures["fa-"+sink+"-"+s.id]
		if len(got) == 0 || !strings.Contains(got[0], "address is not an allowed destination") {
			t.Errorf("%s: logged failures = %q, want the dial-time refusal", sink, got)
		}
	}
	if len(failures["fa-nowhere-"+s.id]) == 0 {
		t.Error("the unresolvable sink logged no failure")
	}
	if strings.Contains(logs, token) {
		t.Error("the API log carries a sink URL token")
	}
}
