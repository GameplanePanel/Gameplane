//go:build e2e

package e2e

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

func (p *gatewayParity) newFileMember(t *testing.T) (string, *APIClient, int64) {
	t.Helper()
	name, password, id := envInstance.CreateUser(t, p.admin, "@assigned-servers-only", "e2e-remote-sftp")
	t.Cleanup(func() {
		if resp, _, _ := p.admin.Delete("/users/" + id); resp != nil {
			_ = resp.Body.Close()
		}
	})
	subject, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	panel := envInstance.APIClient(t, name, password)
	t.Cleanup(panel.Close)
	return name, panel, subject
}

func (p *gatewayParity) assignFileMember(t *testing.T, subject int64, cluster, op string, grants []any) {
	t.Helper()
	changeDirectMemberAt(t, p.admin, "/servers/"+p.name+"/access/members",
		"?namespace=gameplane-games&cluster="+url.QueryEscape(cluster), subject, op, nil, grants...)
}

func (p *gatewayParity) remoteFileMember(t *testing.T) (string, *APIClient, func(string, []any)) {
	t.Helper()
	name, panel, subject := p.newFileMember(t)
	return name, panel, func(op string, grants []any) {
		t.Helper()
		p.assignFileMember(t, subject, p.cluster, op, grants)
	}
}

func (p *gatewayParity) remoteSSH(t *testing.T) {
	port, hostKey := p.startRemoteSFTP(t)
	name, panel, assign := p.remoteFileMember(t)
	line, login := sftpNewKey(t)
	keyID := sftpAddKey(t, panel, "remote", line)
	files := []any{map[string]string{"action": "server.view"}}
	for _, action := range []string{"files.stat", "files.list", "files.download", "files.read"} {
		files = append(files, map[string]any{"action": action, "selectors": []map[string]string{{"path": "site.txt", "mode": "exact"}}})
	}
	withConnect := append(append([]any{}, files...), map[string]string{"action": "sftp.connect"})
	assign("invite", withConnect)

	dial := func() *sftp.Client {
		t.Helper()
		conn, sc, err := sftpDial(port, name+"+"+p.name, login, hostKey)
		if err != nil {
			t.Fatalf("SSH to the remote workload: %v", err)
		}
		t.Cleanup(func() { _ = sc.Close(); _ = conn.Close() })
		return sc
	}
	sc := dial()
	names, err := sftpEntryNames(sc, "/")
	if err != nil || len(names) != 1 || names[0] != "site.txt" {
		t.Fatalf("remote listing: %v %v", names, err)
	}
	f, err := sc.Open("/site.txt")
	if err != nil {
		t.Fatal(err)
	}
	marker, err := io.ReadAll(f)
	_ = f.Close()
	if err != nil || string(marker) != "SITE:remote\n" {
		t.Fatalf("selected remote file: %q %v", marker, err)
	}
	// Both namesake servers have game.log. Verify it exists on B before
	// checking that the selected user's SSH session cannot open or stat it.
	p.expect(t, p.client, http.MethodGet, p.route("/files/stat?path=/game.log"), nil, http.StatusOK)
	if f, err := sc.Open("/game.log"); err == nil {
		_ = f.Close()
		t.Fatal("opened sibling outside the remote grant")
	}
	if _, err := sc.Stat("/game.log"); err == nil {
		t.Fatal("statted sibling outside the remote grant")
	}
	assertReadRevoked := func(sc *sftp.Client, revoke func()) {
		t.Helper()
		file, err := sc.Open("/site.txt")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = file.Close() }()
		first := make([]byte, 5)
		if _, err := io.ReadFull(file, first); err != nil || string(first) != "SITE:" {
			t.Fatalf("first frame: %q %v", first, err)
		}
		revoke()
		p.remote.Eventually(t, 5*time.Second, func() (bool, string) {
			var next [1]byte
			_, err := file.ReadAt(next[:], int64(len(first)))
			return err != nil, "open remote transfer still returned data"
		})
	}
	assertReadRevoked(sc, func() { assign("edit", files) })
	if got := p.expect(t, panel, http.MethodGet, p.route("/files/read?path=/site.txt"), nil, http.StatusOK); string(got) != "SITE:remote\n" {
		t.Fatal("removing SFTP transport affected the independent Files grant")
	}
	assign("edit", withConnect)
	assertReadRevoked(dial(), func() {
		p.expect(t, panel, http.MethodDelete, fmt.Sprintf("/users/me/sftp/keys/%d", keyID), nil, http.StatusNoContent)
	})
	requireSFTPRefusal(t, p.admin, port, name+"+"+p.name, login, hostKey)
}

// Exercise both the preview and the actual remote file operation with no
// cluster-wide rights. The two namesakes have independent server UIDs.
func (p *gatewayParity) scopedMovePreview(t *testing.T) {
	_, panel, assign := p.remoteFileMember(t)
	const from, to, victim = "map.zip", "move/selected.zip", "move/existing.zip"
	p.expect(t, p.client, http.MethodPost, p.route("/files/mkdir?path=/move"), nil, http.StatusNoContent)
	write := func(path, contents string) {
		t.Helper()
		p.raw(t, http.MethodPost, p.route("/files/write?path=/"+path), "application/octet-stream", []byte(contents), http.StatusNoContent)
	}
	write(from, "selected map")
	write(victim, "keep this map")
	assign("invite", []any{
		map[string]string{"action": "server.view"},
		exactFileGrant("files.rename", from, to, victim),
		exactFileGrant("files.delete", from), exactFileGrant("files.read", from),
		exactFileGrant("files.create", to, victim), exactFileGrant("files.list", to, victim),
	})
	panel.serverUID = p.remoteUID
	move := func(destination string, overwrite bool, want int, status string) {
		t.Helper()
		request := func(transport, name string) map[string]any {
			return map[string]any{
				"action":    "files.rename",
				"operation": map[string]string{"transport": transport, "name": name},
				"selector":  map[string]string{"path": from, "mode": "exact"},
				"value":     map[string]any{"kind": "file", "to": destination, "overwrite": overwrite},
			}
		}
		body := map[string]any{"expectedUid": p.remoteUID, "requests": []any{
			request("HTTP", "POST /servers/{name}/files/rename"), request("SFTP", "rename"),
		}}
		data := p.expect(t, panel, http.MethodPost, p.route("/access/preview"), body, http.StatusOK)
		var decisions []struct{ Status string }
		if json.Unmarshal(data, &decisions) != nil || len(decisions) != 2 || decisions[0].Status != status || decisions[1].Status != "denied" {
			t.Fatalf("move to %s: %s, want HTTP %s and SSH denied", destination, data, status)
		}
		p.expect(t, panel, http.MethodPost, p.route("/files/rename"), map[string]any{
			"from": from, "to": destination, "overwrite": overwrite,
		}, want)
	}
	move("move/other.zip", false, http.StatusForbidden, "denied")
	move(victim, true, http.StatusForbidden, "denied")
	move(to, false, http.StatusNoContent, "permitted")
	for path, want := range map[string]string{to: "selected map", victim: "keep this map"} {
		raw := p.expect(t, p.client, http.MethodGet, p.route("/files/read?path=/"+path), nil, http.StatusOK)
		if string(raw) != want {
			t.Fatalf("wrong remote contents for %s: %q", path, raw)
		}
	}
	p.expect(t, panel, http.MethodGet, "/servers/"+p.name+"/files/read?cluster=local&namespace=gameplane-games&path=/"+from, nil, http.StatusNotFound)
}

func (p *gatewayParity) sftpServiceToken(t *testing.T, cluster string) string {
	t.Helper()
	endpoint := "/clusters/" + cluster + "/sftp-token"
	resp, raw, err := p.admin.Post(endpoint, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	var minted struct {
		ID    int64
		Token string
	}
	if resp.StatusCode != http.StatusCreated || json.Unmarshal(raw, &minted) != nil || minted.ID == 0 || minted.Token == "" {
		t.Fatalf("mint registration's service credential: status %d", resp.StatusCode)
	}
	t.Cleanup(func() {
		resp, _, err := p.admin.Delete(endpoint + "/" + strconv.FormatInt(minted.ID, 10))
		if err != nil {
			t.Errorf("revoke SFTP service credential: %v", err)
			return
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			t.Errorf("revoke SFTP service credential: status %d", resp.StatusCode)
		}
	})
	return minted.Token
}

// startRemoteSFTP starts the CI-built daemon in B with no service account or
// central browser credentials. The private SSH host key and service token are
// mounted from a test-only Secret. The client pins the generated public key.
func (p *gatewayParity) startRemoteSFTP(t *testing.T) (int, ssh.PublicKey) {
	t.Helper()
	token := p.sftpServiceToken(t, p.cluster)
	relay, ca := remoteSFTPRelay(t, p.admin.BaseURL, p.name, token)
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostKey, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM, err := ssh.MarshalPrivateKey(private, "remote e2e")
	if err != nil {
		t.Fatal(err)
	}
	const mount = "/etc/gameplane/e2e"
	name := "sftp-" + p.name
	k := p.remote.K8s.CoreV1()
	secrets := k.Secrets(sftpSystemNS)
	_, err = secrets.Create(t.Context(), &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Data:       map[string][]byte{"host_key": pem.EncodeToMemory(keyPEM), "ca.crt": ca, "token": []byte(token)},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = secrets.Delete(context.Background(), name, metav1.DeleteOptions{}) })
	pods := k.Pods(sftpSystemNS)
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: corev1.PodSpec{
		RestartPolicy: corev1.RestartPolicyNever, AutomountServiceAccountToken: ptr.To(false),
		SecurityContext: &corev1.PodSecurityContext{RunAsUser: ptr.To[int64](65532), RunAsNonRoot: ptr.To(true),
			FSGroup: ptr.To[int64](65532), SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}},
		Volumes: []corev1.Volume{{Name: "credentials", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{
			SecretName: name, DefaultMode: ptr.To[int32](0440),
		}}}},
		Containers: []corev1.Container{{Name: "sftp", Image: "gameplane-test/sftp:e2e", ImagePullPolicy: corev1.PullNever, Args: []string{"serve"},
			VolumeMounts: []corev1.VolumeMount{{Name: "credentials", MountPath: mount, ReadOnly: true}},
			SecurityContext: &corev1.SecurityContext{AllowPrivilegeEscalation: ptr.To(false), ReadOnlyRootFilesystem: ptr.To(true),
				Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}},
			Env: []corev1.EnvVar{
				{Name: "GAMEPLANE_SFTP_API_URL", Value: relay},
				{Name: "GAMEPLANE_SFTP_CA_FILE", Value: mount + "/ca.crt"},
				{Name: "GAMEPLANE_SFTP_SERVICE_TOKEN_FILE", Value: mount + "/token"},
				{Name: "GAMEPLANE_SFTP_HOST_KEY", Value: mount + "/host_key"},
				{Name: "GAMEPLANE_SFTP_DEFAULT_NAMESPACE", Value: sftpGamesNS},
			},
		}},
	}}
	if _, err = pods.Create(t.Context(), pod, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pods.Delete(context.Background(), name, metav1.DeleteOptions{}) })
	p.remote.Eventually(t, time.Minute, func() (bool, string) {
		ready, err := p.remote.PodIsReady(t.Context(), sftpSystemNS, name)
		return ready && err == nil, fmt.Sprintf("remote SFTP pod readiness: %v", err)
	})
	port, stop := p.remote.PortForward(t, sftpSystemNS, "pod/"+name, sftpServicePort)
	t.Cleanup(stop)
	return port, hostKey
}
