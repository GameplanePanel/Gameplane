//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/GameplanePanel/gameplane/pki"
	"github.com/GameplanePanel/gameplane/pki/issuer"
)

const (
	tlsSystemNS = "gameplane-system"
	tlsGamesNS  = "gameplane-games"
	tlsServer   = "e2e-internal-tls"
	tlsMarker   = "e2e-internal-tls-tick"
	tlsProbe    = "e2e-tls-callers"
	tlsTap      = "e2e-tls-tap"
	tapFile     = "/tmp/recorded"
	bridge      = "gameplane-audit-syslog-bridge"
)

// TestInternalTLS_InUse walks spec 057 on the bucket's own cluster, with the
// SFTP endpoint, the syslog bridge and the telemetry receiver installed: every
// certificate against every port, a recording of the traffic between the Pods,
// one deleted certificate, and a replacement of the CA while a log stream and
// an SFTP session stay open. One admin login, one inside the recording and two
// over SFTP.
func TestInternalTLS_InUse(t *testing.T) {
	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	admin := envInstance.cleanupAPIClient(t, adminUsername, adminPassword)

	// Nobody listens at the collector's address, a documentation one. Over UDP
	// the bridge cannot tell, so it takes every event the API delivers.
	uninstallAddonAfter(t, bridge, tlsSystemNS)
	uninstallAddonAfter(t, sftpRelease, tlsSystemNS)
	upgradeAddon(t, bridge, tlsSystemNS, "syslog.network=udp,syslog.addr=192.0.2.1:514")
	// The endpoint has a metrics port only when something scrapes it.
	ensureMonitoringAddon(t)
	upgradeAddon(t, sftpRelease, tlsSystemNS,
		`serviceMonitor.enabled=true,serviceMonitor.scrapeNamespaceSelector.matchLabels.kubernetes\.io/metadata\.name=`+tlsSystemNS)
	applyBusyboxLogTickerTemplate(t, tlsServer, tlsMarker)
	applyBusyboxGameServer(t, tlsGamesNS, tlsServer, tlsServer)
	requireAgentReady(t, tlsGamesNS, tlsServer)
	waitLocalSFTPToken(t, admin)

	startTLSProbes(t)

	t.Run("callers", checkCallers)
	t.Run("nothing-readable", func(t *testing.T) { checkNothingReadable(t, admin) })
	if !t.Run("deleted-certificate", checkDeletedCertificate) {
		return
	}
	t.Run("replace-ca", func(t *testing.T) { checkReplaceCA(t, admin) })
}

func tlsFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("fixtures", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func tlsPod(t *testing.T, ns, part string) corev1.Pod {
	t.Helper()
	pods, err := envInstance.K8s.CoreV1().Pods(ns).List(t.Context(), metav1.ListOptions{LabelSelector: "app.kubernetes.io/name=" + part})
	if err != nil {
		t.Fatal(err)
	}
	for _, pod := range pods.Items {
		if pod.Status.Phase == corev1.PodRunning && pod.DeletionTimestamp == nil && pod.Status.PodIP != "" {
			return pod
		}
	}
	t.Fatalf("no Pod of %s runs", part)
	return corev1.Pod{}
}

func gamePod(t *testing.T) corev1.Pod {
	t.Helper()
	pod, err := envInstance.K8s.CoreV1().Pods(tlsGamesNS).Get(t.Context(), tlsServer+"-0", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return *pod
}

// startTLSProbes runs two Pods: one holds a certificate of every role, the
// other sees what the Pods of the node send each other.
func startTLSProbes(t *testing.T) {
	t.Helper()
	core := envInstance.K8s.CoreV1()
	secret, err := core.Secrets(tlsSystemNS).Get(t.Context(), issuer.CASecret, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ca, err := pki.ParseCA(secret.Data[pki.CAFile], secret.Data[issuer.CAKeyFile])
	if err != nil {
		t.Fatal(err)
	}
	// A second install in the same cluster has a CA with the same name.
	other, _, _, err := pki.NewCA(issuer.CASecret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{pki.CAFile: ca.Bundle(), "callers.py": tlsFixture(t, "tls-callers.py")}
	add := func(name string, ca *pki.CA, role pki.Role) {
		id := pki.Identity{Role: role, Namespace: tlsSystemNS}
		if role.PerServer() {
			id = pki.Identity{Role: role, Namespace: tlsGamesNS, Server: tlsServer}
		}
		m, err := ca.Issue(pki.Request{Identity: id, Calls: true, Lifetime: time.Hour}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		files[name+".crt"], files[name+".key"] = m.Cert, m.Key
	}
	for _, role := range pki.Roles() {
		add(string(role), ca, role)
	}
	add("other-install-api", other, pki.RoleAPI)
	add("other-install-web", other, pki.RoleWeb)
	add("other-install-monitoring", other, pki.RoleMonitoring)

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		for _, name := range []string{tlsProbe, tlsTap} {
			_ = core.Pods(tlsSystemNS).Delete(ctx, name, metav1.DeleteOptions{})
			_ = core.Secrets(tlsSystemNS).Delete(ctx, name, metav1.DeleteOptions{})
		}
		for _, ns := range []string{tlsSystemNS, tlsGamesNS} {
			_ = envInstance.K8s.NetworkingV1().NetworkPolicies(ns).Delete(ctx, tlsProbe, metav1.DeleteOptions{})
		}
	})
	for name, data := range map[string]map[string][]byte{tlsProbe: files, tlsTap: {"tap.py": tlsFixture(t, "wire-tap.py")}} {
		probe := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: tlsSystemNS}, Data: data}
		if _, err := core.Secrets(tlsSystemNS).Create(t.Context(), probe, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: tlsSystemNS, Labels: map[string]string{"e2e": name}},
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{{
					Name: "probe", Image: "python:3.14-alpine", Command: []string{"sleep", "7200"},
					VolumeMounts: []corev1.VolumeMount{{Name: "probe", MountPath: "/probe", ReadOnly: true}},
				}},
				Volumes: []corev1.Volume{{Name: "probe", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: name}}}},
			},
		}
		if name == tlsTap {
			pod.Spec.HostNetwork = true
			pod.Spec.Containers[0].SecurityContext = &corev1.SecurityContext{Capabilities: &corev1.Capabilities{Add: []corev1.Capability{"NET_RAW"}}}
		}
		if _, err := core.Pods(tlsSystemNS).Create(t.Context(), pod, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	// The certificates are under test, not the shipped policies: let the
	// probe reach every port of the parts that have one. The API and the
	// operator have none and are open: a policy here would shut out every
	// other caller, the SFTP endpoint included.
	for ns, parts := range map[string][]string{
		tlsSystemNS: {sftpRelease, bridge, "gameplane-telemetry-receiver"},
		tlsGamesNS:  {gamePod(t).Labels["app.kubernetes.io/name"]},
	} {
		policy := &networkingv1.NetworkPolicy{
			ObjectMeta: metav1.ObjectMeta{Name: tlsProbe, Namespace: ns},
			Spec: networkingv1.NetworkPolicySpec{
				PodSelector: metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{{
					Key: "app.kubernetes.io/name", Operator: metav1.LabelSelectorOpIn, Values: parts,
				}}},
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
				Ingress: []networkingv1.NetworkPolicyIngressRule{{From: []networkingv1.NetworkPolicyPeer{{
					NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": tlsSystemNS}},
					PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"e2e": tlsProbe}},
				}}}},
			},
		}
		if _, err := envInstance.K8s.NetworkingV1().NetworkPolicies(ns).Create(t.Context(), policy, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{tlsProbe, tlsTap} {
		envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
			ready, err := envInstance.PodIsReady(t.Context(), tlsSystemNS, name)
			return ready, fmt.Sprintf("Pod %s: %v", name, err)
		})
	}
}

// callerTarget is one port and who may pass its handshake. forbidden are the
// roles that pass it and are then refused on this path. A nil roles means that
// the port asks for no certificate.
type callerTarget struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	Port    int    `json:"port"`
	Path    string `json:"path"`

	roles, forbidden []pki.Role
}

// checkCallers is the matrix of contracts/allowed-callers.md.
func checkCallers(t *testing.T) {
	game := gamePod(t)
	monitoring := []pki.Role{pki.RoleMonitoring}
	agent := func(name, path string, roles, forbidden []pki.Role) callerTarget {
		return callerTarget{Name: name, Address: game.Status.PodIP, Port: 8090, Path: path, roles: roles, forbidden: forbidden}
	}
	part := func(name string, port int, roles []pki.Role) callerTarget {
		return callerTarget{
			Name: fmt.Sprintf("%s:%d", name, port), Address: tlsPod(t, tlsSystemNS, name).Status.PodIP, Port: port, Path: "/", roles: roles,
		}
	}
	targets := []callerTarget{
		part("gameplane-api", 8443, []pki.Role{pki.RoleWeb, pki.RoleSFTP}),
		part("gameplane-api", 8444, nil),
		part("gameplane-api", 9090, monitoring),
		part("gameplane-operator", 8080, monitoring),
		part(sftpRelease, 9102, monitoring),
		part(bridge, 8515, []pki.Role{pki.RoleAPI}),
		part("gameplane-telemetry-receiver", 8443, []pki.Role{pki.RoleAPI}),
		part("gameplane-telemetry-receiver", 9090, monitoring),
		agent("agent, operator routes", "/v2/pods/"+string(game.UID)+"/identity", []pki.Role{pki.RoleOperator}, []pki.Role{pki.RoleAPI, pki.RoleGateway}),
		agent("agent, target routes", "/v1/targets/"+string(game.UID)+"/status", []pki.Role{pki.RoleAPI, pki.RoleGateway}, []pki.Role{pki.RoleOperator}),
		agent("agent, panel routes", "/status", []pki.Role{pki.RoleAPI}, []pki.Role{pki.RoleOperator, pki.RoleGateway}),
		{Name: "agent metrics", Address: game.Status.PodIP, Port: 9090, Path: "/metrics", roles: monitoring},
	}
	question, err := json.Marshal(targets)
	if err != nil {
		t.Fatal(err)
	}
	out, err := envInstance.KubectlWithStdin(t.Context(), string(question), "exec", "-i", "-n", tlsSystemNS, tlsProbe, "--", "python", "/probe/callers.py")
	if err != nil {
		t.Fatalf("probe: %v\n%s", err, out)
	}
	var outcomes map[string]map[string]any
	if err := json.Unmarshal([]byte(out), &outcomes); err != nil {
		t.Fatalf("probe printed %q: %v", out, err)
	}
	callers := []string{"none", "other-install-api", "other-install-web", "other-install-monitoring"}
	for _, role := range pki.Roles() {
		callers = append(callers, string(role))
	}
	for _, target := range targets {
		for _, caller := range callers {
			got := outcomes[target.Name][caller]
			status, answered := got.(float64)
			ok := got == "refused"
			switch role := pki.Role(caller); {
			case target.roles == nil:
				ok = answered
			case slices.Contains(target.forbidden, role):
				ok = status == http.StatusForbidden
			case slices.Contains(target.roles, role):
				ok = answered && status != http.StatusForbidden
			}
			if !ok {
				t.Errorf("%s: %s got %v", target.Name, caller, got)
			}
		}
	}
}

// signIn is run beside the panel, so that a sign-in crosses the Pod network as
// it does from the web front end. It prints the session cookie.
const signIn = `import http.client, json, ssl, sys
context = ssl.create_default_context(cafile="/probe/ca.crt")
connection = http.client.HTTPSConnection("gameplane-api", 8443, timeout=20, context=context)
context.load_cert_chain("/probe/web.crt", "/probe/web.key")
connection.request("POST", "/auth/login", sys.stdin.read(), {"Content-Type": "application/json"})
response = connection.getresponse()
assert response.status == 200, response.status
cookies = [value for name, value in response.getheaders() if name.lower() == "set-cookie"]
print(next(c for c in cookies if c.startswith("gameplane_session=")).split(";")[0].split("=", 1)[1])
`

// checkNothingReadable records the traffic between Pods during a sign-in on
// the panel, one over SFTP and an audit delivery (FR-037, SC-001, SC-002).
func checkNothingReadable(t *testing.T, admin *APIClient) {
	const control = "e2e-readable-on-purpose"
	ctx := t.Context()
	run := func(stdin, pod string, command ...string) string {
		t.Helper()
		out, err := envInstance.KubectlWithStdin(ctx, stdin, append([]string{"exec", "-i", "-n", tlsSystemNS, pod, "--"}, command...)...)
		if err != nil {
			t.Fatalf("%s: %v\n%s", command[0], err, out)
		}
		return strings.TrimSpace(out)
	}
	needles := map[string]string{"control": control, "panel password": adminPassword}
	needles["SFTP password"] = sftpGeneratePassword(t, admin, 24)
	token, err := envInstance.K8s.CoreV1().Secrets(tlsSystemNS).Get(ctx, "gameplane-sftp-service-token", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	needles["SFTP service token"] = strings.TrimSpace(string(token.Data["token"]))

	pods := map[string]string{gamePod(t).Status.PodIP: "agent"}
	for _, part := range []string{"gameplane-api", "gameplane-operator", sftpRelease, bridge, "gameplane-telemetry-receiver"} {
		pods[tlsPod(t, tlsSystemNS, part).Status.PodIP] = part
	}

	tapCtx, stopTap := context.WithTimeout(ctx, 5*time.Minute)
	defer stopTap()
	tapEnded := make(chan error, 1)
	go func() {
		out, err := envInstance.KubectlWithStdin(tapCtx, "", "exec", "-i", "-n", tlsSystemNS, tlsTap, "--", "python", "/probe/tap.py", "record", tapFile)
		if err == nil && !strings.Contains(out, "done") {
			err = errors.New(out)
		}
		tapEnded <- err
	}()
	envInstance.Eventually(t, time.Minute, func() (bool, string) {
		_, err := envInstance.KubectlWithStdin(ctx, "", "exec", "-i", "-n", tlsSystemNS, tlsTap, "--", "test", "-e", tapFile)
		return err == nil, "the recording has not begun"
	})

	login, err := json.Marshal(map[string]string{"username": adminUsername, "password": adminPassword})
	if err != nil {
		t.Fatal(err)
	}
	needles["session cookie"] = run(string(login), tlsProbe, "python", "-c", signIn)
	port, stop := envInstance.PortForward(t, sftpSystemNS, sftpService, sftpServicePort)
	defer stop()
	conn, files, err := sftpDial(port, adminUsername, ssh.Password(needles["SFTP password"]), sftpHostKey(t))
	if err != nil {
		t.Fatalf("SFTP sign-in: %v", err)
	}
	if _, err := sftpEntryNames(files, "/"+tlsServer); err != nil {
		t.Errorf("list the server's files over SFTP: %v", err)
	}
	_ = conn.Close()
	// A health port is plain on purpose. Reading the control there proves that
	// the recording would have shown the others.
	api := tlsPod(t, tlsSystemNS, "gameplane-api").Status.PodIP
	run("", tlsProbe, "python", "-c",
		"import urllib.request as r; r.urlopen(r.Request('http://"+api+":8081/healthz', headers={'X-Control': '"+control+"'}), timeout=10)")
	// Audit events leave in the background.
	time.Sleep(10 * time.Second)
	run("", tlsTap, "touch", tapFile+".stop")
	if err := <-tapEnded; err != nil {
		t.Fatalf("recording: %v", err)
	}

	question, err := json.Marshal(map[string]any{"pods": pods, "needles": needles})
	if err != nil {
		t.Fatal(err)
	}
	var found struct{ Links, Readable []string }
	out := run(string(question), tlsTap, "python", "/probe/tap.py", "search", tapFile)
	if err := json.Unmarshal([]byte(out), &found); err != nil {
		t.Fatalf("search printed %q: %v", out, err)
	}
	for _, link := range []string{
		"other -> gameplane-api:8443", sftpRelease + " -> gameplane-api:8443", "gameplane-api -> " + bridge + ":8515",
	} {
		if !slices.Contains(found.Links, link) {
			t.Errorf("the recording shows no TLS on %q, only %q", link, found.Links)
		}
	}
	sawControl := false
	for _, text := range found.Readable {
		switch {
		case strings.HasPrefix(text, "control: ") && strings.HasSuffix(text, "gameplane-api:8081"):
			sawControl = true
		case strings.HasPrefix(text, "plain HTTP: ") && strings.HasSuffix(text, ":8081"):
			// The health ports, which say healthy or not.
		default:
			t.Errorf("readable on the wire: %s", text)
		}
	}
	if !sawControl {
		t.Errorf("the recording missed the control request, so it proves nothing: %q", found.Readable)
	}
}

// checkDeletedCertificate removes one part's Secret and expects a new one
// without anybody's help (FR-031).
func checkDeletedCertificate(t *testing.T) {
	name := issuer.Part{Role: pki.RoleSFTP}.SecretName()
	secrets := envInstance.K8s.CoreV1().Secrets(tlsSystemNS)
	before, err := secrets.Get(t.Context(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := secrets.Delete(t.Context(), name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	envInstance.Eventually(t, time.Minute, func() (bool, string) {
		after, err := secrets.Get(t.Context(), name, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		return !bytes.Equal(after.Data[pki.KeyFile], before.Data[pki.KeyFile]), "the old key came back"
	})
}

type podState struct {
	uid      types.UID
	restarts int32
}

// podStates returns every Pod of the panel and its servers.
func podStates(ctx context.Context) (map[string]podState, error) {
	states := map[string]podState{}
	for _, ns := range []string{tlsSystemNS, tlsGamesNS} {
		pods, err := envInstance.K8s.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, fmt.Errorf("list Pods in %s: %w", ns, err)
		}
		for _, pod := range pods.Items {
			if !strings.HasPrefix(pod.Labels["app.kubernetes.io/name"], "gameplane") && pod.Name != tlsServer+"-0" {
				continue
			}
			// A finished Job's Pod may go at any time.
			if pod.Status.Phase == corev1.PodSucceeded {
				continue
			}
			state := podState{uid: pod.UID}
			for _, status := range pod.Status.ContainerStatuses {
				state.restarts += status.RestartCount
			}
			states[ns+"/"+pod.Name] = state
		}
	}
	return states, nil
}

// checkReplaceCA runs the command of docs/certificates.md on an install in use
// (FR-030, FR-040, SC-006, SC-008): no request fails, the log stream and the
// SFTP session stay, no Pod restarts, and it takes under 15 minutes.
func checkReplaceCA(t *testing.T, admin *APIClient) {
	ctx := t.Context()
	core := envInstance.K8s.CoreV1()
	before, err := podStates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	status := func() map[string]string {
		configMap, err := core.ConfigMaps(tlsSystemNS).Get(ctx, issuer.Status, metav1.GetOptions{})
		if err != nil {
			return map[string]string{"problem": err.Error()}
		}
		return configMap.Data
	}
	old := status()["installCAFingerprint"]

	use := useDuring(t, admin)
	if out, err := envInstance.Kubectl(ctx, "-n", tlsSystemNS, "annotate", "secret", issuer.CASecret,
		issuer.ReplaceKey+"="+issuer.ReplaceStart, "--overwrite"); err != nil {
		t.Fatalf("annotate: %v\n%s", err, out)
	}
	start := time.Now()
	envInstance.Eventually(t, time.Minute, func() (bool, string) {
		got := status()
		return got["phase"] == issuer.PhaseRotating, fmt.Sprint(got)
	})
	envInstance.Eventually(t, 15*time.Minute-time.Since(start), func() (bool, string) {
		got := status()
		return got["phase"] == issuer.PhaseCurrent && got["problem"] == "", fmt.Sprint(got)
	})
	t.Logf("the CA was replaced in %s", time.Since(start).Round(time.Second))
	if now := status()["installCAFingerprint"]; now == old || now == "" {
		t.Errorf("the CA is still %s", old)
	}
	// One more minute on the new CA alone, while the files reach the Pods.
	onOldCA := use.count()
	time.Sleep(time.Minute)
	use.stop(t)
	if now := use.count(); now.requests == onOldCA.requests || now.listings == onOldCA.listings {
		t.Errorf("nothing used the panel on the new CA: %+v, before %+v", now, onOldCA)
	}

	after, err := podStates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for name, was := range before {
		if now, ok := after[name]; !ok || now != was {
			t.Errorf("%s restarted: %+v, before %+v", name, now, was)
		}
	}
	for _, ref := range [][2]string{{tlsSystemNS, "gameplane-pki-api"}, {tlsSystemNS, "gameplane-pki-sftp"}, {tlsGamesNS, tlsServer + "-agent-tls"}, {tlsGamesNS, tlsServer + "-capture-tls"}} {
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			secret, err := core.Secrets(ref[0]).Get(ctx, ref[1], metav1.GetOptions{})
			if err != nil {
				return false, err.Error()
			}
			trusted, err := pki.ParseCertificates(secret.Data[pki.CAFile])
			return err == nil && len(trusted) == 1 && secret.Annotations[issuer.FingerprintKey] == status()["installCAFingerprint"],
				fmt.Sprintf("%s trusts %d CAs, signed by %s", ref[1], len(trusted), secret.Annotations[issuer.FingerprintKey])
		})
	}
}

// inUse keeps the panel busy and collects what went wrong.
type inUse struct {
	cancel   context.CancelFunc
	done     sync.WaitGroup
	mu       sync.Mutex
	good     uses
	problems []string
}

// uses counts what succeeded.
type uses struct{ requests, listings int }

func (u *inUse) count() uses {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.good
}

func (u *inUse) add(requests, listings int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.good.requests += requests
	u.good.listings += listings
}

func (u *inUse) problem(format string, args ...any) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.problems) < 20 {
		u.problems = append(u.problems, time.Now().UTC().Format(time.TimeOnly)+" "+fmt.Sprintf(format, args...))
	}
}

func (u *inUse) stop(t *testing.T) {
	t.Helper()
	u.cancel()
	u.done.Wait()
	t.Logf("%+v during the replacement", u.count())
	for _, problem := range u.problems {
		t.Error(problem)
	}
}

// useDuring opens a log stream, which runs from the API to the agent, and an
// SFTP session, whose every listing runs from the endpoint to the API. Beside
// them a request a second opens a connection of its own to the API and lists
// files through the agent.
func useDuring(t *testing.T, admin *APIClient) *inUse {
	t.Helper()
	line, key := sftpNewKey(t)
	sftpAddKey(t, admin, "e2e-internal-tls", line)
	sftpPort, stopSFTP := envInstance.PortForward(t, sftpSystemNS, sftpService, sftpServicePort)
	conn, files, err := sftpDial(sftpPort, adminUsername, key, sftpHostKey(t))
	if err != nil {
		t.Fatalf("SFTP sign-in: %v", err)
	}
	stream, closeStream := dialAuthedWS(t, admin, "/ws/servers/"+tlsServer+"/logs")
	// The Service has this port only while no web front end runs.
	apiPort, stopAPI := envInstance.PortForward(t, tlsSystemNS, "pod/"+tlsPod(t, tlsSystemNS, "gameplane-api").Name, 8444)

	ctx, cancel := context.WithCancel(t.Context())
	u := &inUse{cancel: cancel}
	// A listing knows no context: closing the session ends one that hangs.
	context.AfterFunc(ctx, func() { _ = conn.Close() })
	t.Cleanup(func() {
		cancel()
		u.done.Wait()
		closeStream()
		stopSFTP()
		stopAPI()
	})
	u.done.Go(func() {
		for {
			if err := readTick(ctx, stream); err != nil {
				if ctx.Err() == nil {
					u.problem("log stream: %v", err)
				}
				return
			}
		}
	})
	u.done.Go(func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			if err := freshRequest(ctx, admin, apiPort); err == nil {
				u.add(1, 0)
			} else if ctx.Err() == nil {
				u.problem("request: %v", err)
			}
			// A listing that hangs would end only with the test, and look like it.
			hangs := time.AfterFunc(30*time.Second, func() {
				u.problem("SFTP session: a listing took over 30 seconds")
				_ = conn.Close()
			})
			_, err := sftpEntryNames(files, "/"+tlsServer)
			hangs.Stop()
			if err == nil {
				u.add(0, 1)
			} else if ctx.Err() == nil {
				u.problem("SFTP session: %v", err)
			}
		}
	})
	return u
}

// readTick waits for the next line of the server's log, which comes every
// second.
func readTick(ctx context.Context, stream *websocket.Conn) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	for {
		_, frame, err := stream.Read(ctx)
		if err != nil {
			return fmt.Errorf("read: %w", err)
		}
		if strings.Contains(string(frame), tlsMarker) {
			return nil
		}
	}
}

// freshRequest trusts what gameplane-ca-bundle says now, as docs/networking.md
// asks of an Ingress controller.
func freshRequest(ctx context.Context, admin *APIClient, port int) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	config, err := envInstance.partTLS(ctx, tlsSystemNS, "gameplane-api", "")
	if err != nil {
		return err
	}
	transport := &http.Transport{TLSClientConfig: config, DisableKeepAlives: true, TLSNextProto: map[string]func(string, *tls.Conn) http.RoundTripper{}}
	client := &http.Client{Jar: admin.HTTP.Jar, Transport: transport}
	url := fmt.Sprintf("https://127.0.0.1:%d/servers/%s/files/list?namespace=%s&path=/", port, tlsServer, tlsGamesNS)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("list files: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(response.Body, 512))
	if err != nil {
		return fmt.Errorf("read files: %w", err)
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("list files: %s: %s", response.Status, body)
	}
	return nil
}
