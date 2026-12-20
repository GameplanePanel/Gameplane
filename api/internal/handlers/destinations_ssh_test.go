package handlers

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubefake "k8s.io/client-go/kubernetes/fake"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

// sshTestKeys returns an unencrypted private key, a passphrase-protected
// one, and a known_hosts line for nas.lan.
func sshTestKeys(t *testing.T) (string, string, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	locked, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	hostPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(plain)), string(pem.EncodeToMemory(locked)), knownhosts.Line([]string{"nas.lan"}, hostPub)
}

func TestSFTPHostPort(t *testing.T) {
	cases := []struct {
		repo, host, port, err string
	}{
		{repo: "sftp:backup@nas.lan:/srv/restic", host: "nas.lan", port: "22"},
		{repo: " sftp:backup@[fd00::1]:/srv ", host: "fd00::1", port: "22"},
		{repo: "sftp://backup@nas.lan:2222//srv/restic", host: "nas.lan", port: "2222"},
		{repo: "sftp://backup@nas.lan//srv", host: "nas.lan", port: "22"},
		{repo: "sftp:nas.lan:/srv", err: "no user"},
		{repo: "sftp://nas.lan//srv", err: "no user"},
		{repo: "sftp:backup@:/srv", err: "no host"},
		{repo: "sftp:backup@nas.lan", err: "not valid"},
		{repo: "sftp:backup@nas.lan:", err: "not valid"},
		{repo: "sftp:backup@[fd00::1/srv", err: "not valid"},
		{repo: "sftp://%zz", err: "not valid"},
	}
	for _, tc := range cases {
		host, port, err := sftpHostPort(tc.repo)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%q: err = %v, want %q", tc.repo, err, tc.err)
			}
			continue
		}
		if err != nil || host != tc.host || port != tc.port {
			t.Errorf("%q: got %q %q %v", tc.repo, host, port, err)
		}
	}
}

func TestCheckKnownHosts(t *testing.T) {
	_, _, line := sshTestKeys(t)
	key := strings.SplitN(line, " ", 2)[1]
	cases := []struct {
		name, text, addr, err string
	}{
		{name: "match", text: "# c\n\n" + line + "\n", addr: "nas.lan:22"},
		{name: "port entry", text: "[nas.lan]:2222 " + key, addr: "nas.lan:2222"},
		{name: "hashed accepted", text: knownhosts.HashHostname("nas.lan") + " " + key, addr: "nas.lan:22"},
		{name: "pattern accepted", text: "*.lan " + key, addr: "nas.lan:22"},
		{name: "other host", text: "other.lan " + key, addr: "nas.lan:22", err: "no entry for nas.lan"},
		{name: "marker only", text: "@revoked nas.lan " + key, addr: "nas.lan:22", err: "no host key"},
		{name: "empty", text: "# nothing\n", addr: "nas.lan:22", err: "no host key"},
		{name: "garbage", text: "nas.lan not-a-key", addr: "nas.lan:22", err: "not a known_hosts entry"},
	}
	for _, tc := range cases {
		err := checkKnownHosts(tc.text, tc.addr)
		if tc.err == "" && err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
		if tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.err)
		}
	}
}

func TestValidateDestinationSSH(t *testing.T) {
	key, locked, line := sshTestKeys(t)
	ok := "sftp:backup@nas.lan:/srv"
	cases := []struct {
		name string
		in   destinationCreate
		err  string
	}{
		{name: "s3 without ssh", in: destinationCreate{URL: "s3:host/bucket"}},
		{name: "s3 with key", in: destinationCreate{URL: "s3:host/bucket", SSHPrivateKey: key}, err: "only apply to sftp"},
		{name: "sftp ok", in: destinationCreate{URL: ok, SSHPrivateKey: key, KnownHosts: line}},
		{name: "sftp bad url", in: destinationCreate{URL: "sftp:nas.lan:/srv", SSHPrivateKey: key, KnownHosts: line}, err: "no user"},
		{name: "sftp no key", in: destinationCreate{URL: ok, KnownHosts: line}, err: "needs an SSH private key"},
		{name: "sftp no known hosts", in: destinationCreate{URL: ok, SSHPrivateKey: key}, err: "needs an SSH private key"},
		{name: "key too large", in: destinationCreate{URL: ok, SSHPrivateKey: strings.Repeat("a", maxDestinationSSHKeyBytes+1), KnownHosts: line}, err: "too large"},
		{name: "known hosts too large", in: destinationCreate{URL: ok, SSHPrivateKey: key, KnownHosts: strings.Repeat("a", maxDestinationKnownHostsBytes+1)}, err: "too large"},
		{name: "passphrase", in: destinationCreate{URL: ok, SSHPrivateKey: locked, KnownHosts: line}, err: "has a passphrase"},
		{name: "not a key", in: destinationCreate{URL: ok, SSHPrivateKey: "nope", KnownHosts: line}, err: "not a valid"},
		{name: "host not pinned", in: destinationCreate{URL: "sftp:backup@other.lan:/srv", SSHPrivateKey: key, KnownHosts: line}, err: "no entry for other.lan"},
	}
	for _, tc := range cases {
		err := validateDestinationSSH(&tc.in)
		if tc.err == "" && err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
		if tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.err)
		}
	}
}

func TestDestinations_CreateSFTP(t *testing.T) {
	key, _, line := sshTestKeys(t)
	typed := kubefake.NewClientset()
	r := mountDestRouter(t, &kube.Client{Dynamic: fakeKubeClient().Dynamic, Typed: typed})

	rr := do(t, r, "POST", "/backup-destinations/", map[string]string{
		"name": "nas", "url": "sftp:backup@nas.lan:/srv", "password": "pw",
		"sshPrivateKey": key, "knownHosts": line + "\r\n",
	})
	if rr.Code != 200 {
		t.Fatalf("create: %d %s", rr.Code, rr.Body)
	}
	body := rr.Body.String()
	var view destinationView
	if err := json.Unmarshal([]byte(body), &view); err != nil {
		t.Fatal(err)
	}
	if !view.HasSSHKey || strings.Contains(body, "PRIVATE KEY") || strings.Contains(body, "ssh-ed25519") {
		t.Fatalf("view = %+v body %s", view, body)
	}
	s, err := typed.CoreV1().Secrets("gameplane-games").Get(context.Background(), "nas", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if s.StringData[destinationKnownHostsKey] != line+"\n" || !strings.HasSuffix(s.StringData[destinationSSHKeyKey], "-----\n") {
		t.Fatalf("stringData = %q", s.StringData)
	}

	rr = do(t, r, "POST", "/backup-destinations/", map[string]string{"name": "nas2", "url": "sftp:backup@nas.lan:/srv", "password": "pw"})
	if rr.Code != 400 || !strings.Contains(rr.Body.String(), "needs an SSH private key") {
		t.Fatalf("missing key: %d %s", rr.Code, rr.Body)
	}
}

func TestDestinations_UpdateAwayFromSFTPDropsKeys(t *testing.T) {
	existing := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "nas", Namespace: "gameplane-games", UID: "nas-uid", ResourceVersion: "1", Labels: map[string]string{destinationLabel: "true"}},
		Data: map[string][]byte{
			"repo": []byte("sftp:backup@nas.lan:/srv"), "password": []byte("pw"),
			destinationSSHKeyKey: []byte("key"), destinationKnownHostsKey: []byte("hosts"),
		},
	}
	typed := kubefake.NewClientset(existing)
	r := mountDestRouter(t, &kube.Client{Dynamic: fakeKubeClient().Dynamic, Typed: typed})
	if v := project(existing); !v.HasSSHKey {
		t.Fatal("hasSSHKey false for a Secret with both keys")
	}
	rr := do(t, r, "POST", "/backup-destinations/", map[string]string{"name": "nas", "url": "s3:host/bucket", "password": "pw"})
	if rr.Code != 200 {
		t.Fatalf("update: %d %s", rr.Code, rr.Body)
	}
	s, err := typed.CoreV1().Secrets("gameplane-games").Get(context.Background(), "nas", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Data[destinationSSHKeyKey]; ok {
		t.Fatalf("ssh-privatekey kept: %v", s.Data)
	}
	if _, ok := s.Data[destinationKnownHostsKey]; ok {
		t.Fatalf("known_hosts kept: %v", s.Data)
	}
}

func TestValidateDestinationCredentials(t *testing.T) {
	cases := []struct {
		name string
		url  string
		in   map[string]string
		want map[string]string
		err  string
	}{
		{name: "s3 none (node role)", url: "s3:host/b", want: map[string]string{}},
		{name: "s3 pair and region trimmed", url: "s3:host/b", in: map[string]string{"AWS_ACCESS_KEY_ID": " id ", "AWS_SECRET_ACCESS_KEY": "s", "AWS_DEFAULT_REGION": "eu-west-1"},
			want: map[string]string{"AWS_ACCESS_KEY_ID": "id", "AWS_SECRET_ACCESS_KEY": "s", "AWS_DEFAULT_REGION": "eu-west-1"}},
		{name: "s3 half pair", url: "s3:host/b", in: map[string]string{"AWS_ACCESS_KEY_ID": "id"}, err: "go together"},
		{name: "s3 empty values ignored", url: "s3:host/b", in: map[string]string{"AWS_ACCESS_KEY_ID": " ", "AWS_SECRET_ACCESS_KEY": ""}, want: map[string]string{}},
		{name: "s3 b2 key", url: "s3:host/b", in: map[string]string{"B2_ACCOUNT_ID": "x"}, err: "does not apply to s3"},
		{name: "b2 ok", url: "b2:bucket:/p", in: map[string]string{"B2_ACCOUNT_ID": "i", "B2_ACCOUNT_KEY": "k"}, want: map[string]string{"B2_ACCOUNT_ID": "i", "B2_ACCOUNT_KEY": "k"}},
		{name: "b2 missing", url: "b2:bucket:/p", err: "needs B2_ACCOUNT_ID and B2_ACCOUNT_KEY"},
		{name: "azure ok", url: "azure:c:/p", in: map[string]string{"AZURE_ACCOUNT_NAME": "a", "AZURE_ACCOUNT_KEY": "k"}, want: map[string]string{"AZURE_ACCOUNT_NAME": "a", "AZURE_ACCOUNT_KEY": "k"}},
		{name: "azure missing", url: "azure:c:/p", in: map[string]string{"AZURE_ACCOUNT_NAME": "a"}, err: "go together"},
		{name: "rest refuses", url: "rest:https://h/", in: map[string]string{"AWS_ACCESS_KEY_ID": "x"}, err: "not used by rest"},
		{name: "multi-line", url: "s3:h/b", in: map[string]string{"AWS_ACCESS_KEY_ID": "a\nb", "AWS_SECRET_ACCESS_KEY": "s"}, err: "one line"},
		{name: "too large", url: "s3:h/b", in: map[string]string{"AWS_ACCESS_KEY_ID": strings.Repeat("a", maxDestinationCredentialBytes+1), "AWS_SECRET_ACCESS_KEY": "s"}, err: "too large"},
	}
	for _, tc := range cases {
		in := destinationCreate{URL: tc.url, Credentials: tc.in}
		err := validateDestinationCredentials(&in)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%s: err = %v, want %q", tc.name, err, tc.err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if len(in.Credentials) != len(tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, in.Credentials, tc.want)
		}
		for k, v := range tc.want {
			if in.Credentials[k] != v {
				t.Errorf("%s: %s = %q, want %q", tc.name, k, in.Credentials[k], v)
			}
		}
	}
}

func TestDestinations_CredentialsStoredAndDropped(t *testing.T) {
	typed := kubefake.NewClientset()
	r := mountDestRouter(t, &kube.Client{Dynamic: fakeKubeClient().Dynamic, Typed: typed})
	rr := do(t, r, "POST", "/backup-destinations/", map[string]any{
		"name": "minio", "url": "s3:https://minio.lan:9000/b", "password": "pw",
		"credentials": map[string]string{"AWS_ACCESS_KEY_ID": "id", "AWS_SECRET_ACCESS_KEY": "topsecret"},
	})
	body := rr.Body.String()
	if rr.Code != 200 || strings.Contains(body, "topsecret") || !strings.Contains(body, `"hasCredentials":true`) {
		t.Fatalf("create: %d %s", rr.Code, body)
	}
	s, err := typed.CoreV1().Secrets("gameplane-games").Get(context.Background(), "minio", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if s.StringData["AWS_ACCESS_KEY_ID"] != "id" || s.StringData["AWS_SECRET_ACCESS_KEY"] != "topsecret" {
		t.Fatalf("stringData = %v", s.StringData)
	}
	if rr := do(t, r, "POST", "/backup-destinations/", map[string]any{"name": "b2", "url": "b2:bucket:/p", "password": "pw"}); rr.Code != 400 {
		t.Fatalf("b2 without keys: %d %s", rr.Code, rr.Body)
	}

	existing := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "old", Namespace: "gameplane-games", UID: "old-uid", ResourceVersion: "1", Labels: map[string]string{destinationLabel: "true"}},
		Data:       map[string][]byte{"repo": []byte("s3:h/b"), "password": []byte("pw"), "AWS_ACCESS_KEY_ID": []byte("id"), "AWS_SECRET_ACCESS_KEY": []byte("s"), "keep-me": []byte("x")},
	}
	typed = kubefake.NewClientset(existing)
	r = mountDestRouter(t, &kube.Client{Dynamic: fakeKubeClient().Dynamic, Typed: typed})
	if !project(existing).HasCredentials {
		t.Fatal("hasCredentials false for a Secret with AWS keys")
	}
	if rr := do(t, r, "POST", "/backup-destinations/", map[string]any{"name": "old", "url": "rest:https://h/", "password": "pw"}); rr.Code != 200 {
		t.Fatalf("update: %d %s", rr.Code, rr.Body)
	}
	s, err = typed.CoreV1().Secrets("gameplane-games").Get(context.Background(), "old", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Data["AWS_ACCESS_KEY_ID"]; ok {
		t.Fatalf("credential kept after moving to rest: %v", s.Data)
	}
	if string(s.Data["keep-me"]) != "x" {
		t.Fatalf("unmanaged key removed: %v", s.Data)
	}
}
