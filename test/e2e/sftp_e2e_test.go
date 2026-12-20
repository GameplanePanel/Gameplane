//go:build e2e

package e2e

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	sftpSystemNS      = "gameplane-system"
	sftpGamesNS       = "gameplane-games"
	sftpService       = "svc/gameplane-sftp"
	sftpServicePort   = 2222
	sftpHostKeySecret = "gameplane-sftp-host-key"
	// sftpUploadSize is the round-trip payload. The spec's 2 GiB (SC-003) is too
	// slow for a CI runner behind kubectl port-forward, so the CI payload is
	// 64 MiB. It still exercises the streamed write path, a ranged download and
	// an interrupted upload. Raise it only for a manual run that needs the full size.
	sftpUploadSize = 64 << 20
)

// sftpHostKey reads the chart-generated host key Secret and returns its public
// half, so every SSH dial pins the server to the key the operator installed.
func sftpHostKey(t *testing.T) ssh.PublicKey {
	t.Helper()
	sec, err := envInstance.K8s.CoreV1().Secrets(sftpSystemNS).Get(t.Context(), sftpHostKeySecret, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("read %s: %v", sftpHostKeySecret, err)
	}
	signer, err := ssh.ParsePrivateKey(sec.Data["host_key"])
	if err != nil {
		t.Fatalf("parse host_key: %v", err)
	}
	return signer.PublicKey()
}

// sftpDial opens an SSH connection with auth and starts the SFTP subsystem.
// It returns the error instead of failing so negative logins can be asserted.
func sftpDial(port int, user string, auth ssh.AuthMethod, hostKey ssh.PublicKey) (*ssh.Client, *sftp.Client, error) {
	cfg := &ssh.ClientConfig{
		User:            user,
		Auth:            []ssh.AuthMethod{auth},
		HostKeyCallback: ssh.FixedHostKey(hostKey),
		Timeout:         20 * time.Second,
	}
	conn, err := ssh.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port), cfg)
	if err != nil {
		return nil, nil, err
	}
	sc, err := sftp.NewClient(conn)
	if err != nil {
		_ = conn.Close()
		return nil, nil, err
	}
	return conn, sc, nil
}

// sftpEntryNames returns the names of a directory listing, or the error.
func sftpEntryNames(sc *sftp.Client, dir string) ([]string, error) {
	entries, err := sc.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names, nil
}

func sftpContains(names []string, want string) bool {
	for _, n := range names {
		if n == want {
			return true
		}
	}
	return false
}

// sftpSHA256 hashes a whole reader.
func sftpSHA256(t *testing.T, r io.Reader) [32]byte {
	t.Helper()
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		t.Fatalf("hash: %v", err)
	}
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return sum
}

// sftpNewKey generates an ed25519 client key and returns its authorized_keys
// line (for the API) and an SSH auth method (for the client).
func sftpNewKey(t *testing.T) (string, ssh.AuthMethod) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatalf("ssh public key: %v", err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatalf("ssh signer: %v", err)
	}
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub)))
	return line, ssh.PublicKeys(signer)
}

// sftpAddKey registers an authorized_keys line on the caller's account and
// returns the key id.
func sftpAddKey(t *testing.T, cli *APIClient, name, line string) int64 {
	t.Helper()
	resp, body, err := cli.Post("/users/me/sftp/keys", map[string]string{"name": name, "publicKey": line})
	if err != nil {
		t.Fatalf("add sftp key: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("add sftp key: status=%d body=%s", resp.StatusCode, body)
	}
	var out struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.ID == 0 {
		t.Fatalf("add sftp key: no id in %s (%v)", body, err)
	}
	return out.ID
}

// sftpGeneratePassword replaces the caller's SFTP password and returns it.
func sftpGeneratePassword(t *testing.T, cli *APIClient, length int) string {
	t.Helper()
	resp, body, err := cli.Post("/users/me/sftp/password", map[string]int{"length": length})
	if err != nil {
		t.Fatalf("generate sftp password: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("generate sftp password: status=%d body=%s", resp.StatusCode, body)
	}
	var out struct {
		Password string `json:"password"`
	}
	if err := json.Unmarshal(body, &out); err != nil || len(out.Password) != length {
		t.Fatalf("generate sftp password: want %d chars, got %d (%v)", length, len(out.Password), err)
	}
	return out.Password
}

// TestSFTP_Lifecycle walks spec 040 on the bucket's own cluster: the endpoint
// is off by default, `helm upgrade --reuse-values` enables it, then one
// user with a key and one with a password browse, download, upload, rename
// and delete through SFTP. The per-server login form, the read-only
// permission matrix, the audit `source` field, a stopped server, and
// revocation are checked in the same run.
//
// The panel and endpoint share the login limiter. The fourteen attempts
// are admin (1), Alice (5), Bob (3), the scoped member (4) and help desk (1).
// Alice's count includes reconnecting and trying the revoked key. Reuse her
// password session to check credential independence. Make room for the final
// two batches before dialing so a throttle cannot hide a bad permission.
func TestSFTP_Lifecycle(t *testing.T) {
	t.Parallel()

	suffix := time.Now().UnixNano()
	gsName := fmt.Sprintf("e2e-sftp-gs-%d", suffix)
	tmplName := fmt.Sprintf("e2e-sftp-tmpl-%d", suffix)
	aliceRole := fmt.Sprintf("e2e-sftp-rw-%d", suffix)
	bobRole := fmt.Sprintf("e2e-sftp-ro-%d", suffix)
	helpRole := fmt.Sprintf("e2e-sftp-key-help-%d", suffix)
	uploadName := "e2e-sftp-upload.bin"
	renamedName := "e2e-sftp-renamed.bin"
	dirName := "e2e-sftp-dir"

	if !t.Run("disabled", func(t *testing.T) {
		_, err := envInstance.K8s.AppsV1().Deployments(sftpSystemNS).Get(t.Context(), "gameplane-sftp", metav1.GetOptions{})
		if !apierrors.IsNotFound(err) {
			t.Fatalf("gameplane-sftp deployment: want NotFound by default, got err=%v", err)
		}
	}) {
		return
	}

	if !t.Run("enable", func(t *testing.T) {
		helmUpgradeReuse(t.Context(), t, "sftp.enabled=true")
		envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
			d, err := envInstance.K8s.AppsV1().Deployments(sftpSystemNS).Get(t.Context(), "gameplane-sftp", metav1.GetOptions{})
			if err != nil {
				return false, err.Error()
			}
			return d.Status.ReadyReplicas >= 1, fmt.Sprintf("gameplane-sftp readyReplicas=%d", d.Status.ReadyReplicas)
		})
	}) {
		return
	}

	port, stopForward := envInstance.PortForward(t, sftpSystemNS, sftpService, sftpServicePort)
	t.Cleanup(stopForward)
	hostKey := sftpHostKey(t)

	applyBusyboxTemplate(t, tmplName)
	applyBusyboxGameServer(t, sftpGamesNS, gsName, tmplName)
	requireAgentReady(t, sftpGamesNS, gsName)

	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	admin := envInstance.cleanupAPIClient(t, adminUsername, adminPassword)

	for _, r := range []struct {
		name  string
		perms []string
	}{
		{aliceRole, []string{"servers:read", "servers:write"}},
		{bobRole, []string{"servers:read"}},
		// Cover Alice's primary role so the two revocation requests isolate
		// the key and password duties. The caller has no users:manage grant.
		{helpRole, []string{"servers:read", "servers:write", "userSftp:read", "userSftp:revokeKey"}},
	} {
		resp, body, err := admin.Post("/roles", map[string]any{
			"name":        r.name,
			"description": "e2e sftp access",
			"permissions": r.perms,
		})
		if err != nil {
			t.Fatalf("create role %s: %v", r.name, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create role %s: status=%d body=%s", r.name, resp.StatusCode, body)
		}
		roleName := r.name
		t.Cleanup(func() {
			if d, _, _ := admin.Delete("/roles/" + roleName); d != nil {
				_ = d.Body.Close()
			}
		})
	}

	aliceName, alicePW, aliceID := envInstance.CreateUser(t, admin, aliceRole, "e2e-sftp-alice")
	t.Cleanup(func() {
		if d, _, _ := admin.Delete("/users/" + aliceID); d != nil {
			_ = d.Body.Close()
		}
	})
	bobName, bobPW, bobID := envInstance.CreateUser(t, admin, bobRole, "e2e-sftp-bob")
	t.Cleanup(func() {
		if d, _, _ := admin.Delete("/users/" + bobID); d != nil {
			_ = d.Body.Close()
		}
	})

	alice := envInstance.APIClient(t, aliceName, alicePW)
	t.Cleanup(alice.Close)
	keyLine, keyAuth := sftpNewKey(t)
	keyID := sftpAddKey(t, alice, "e2e-sftp-laptop", keyLine)

	var aliceSSH *ssh.Client
	var aliceSFTP *sftp.Client
	// alice's connection lives across the subtests below (and is replaced by
	// the interrupted-upload subtest's reconnect), so the parent test closes it, not the
	// login subtest: a subtest's cleanup runs when that subtest ends.
	t.Cleanup(func() {
		if aliceSSH != nil {
			_ = aliceSSH.Close()
		}
	})
	if !t.Run("login-and-browse", func(t *testing.T) {
		var err error
		aliceSSH, aliceSFTP, err = sftpDial(port, aliceName, keyAuth, hostKey)
		if err != nil {
			t.Fatalf("alice key login: %v", err)
		}

		names, err := sftpEntryNames(aliceSFTP, "/")
		if err != nil {
			t.Fatalf("list root: %v", err)
		}
		if !sftpContains(names, gsName) {
			t.Fatalf("root listing %v: missing server %s", names, gsName)
		}
		for _, n := range names {
			if strings.HasPrefix(n, ".") {
				t.Fatalf("root listing exposes dotfile %q", n)
			}
		}
	}) {
		return
	}

	if !t.Run("upload-download-and-edit", func(t *testing.T) {
		payload := make([]byte, sftpUploadSize)
		if _, err := rand.Read(payload); err != nil {
			t.Fatalf("random payload: %v", err)
		}
		want := sha256.Sum256(payload)

		target := "/" + gsName + "/" + uploadName
		f, err := aliceSFTP.Create(target)
		if err != nil {
			t.Fatalf("create %s: %v", target, err)
		}
		if _, err := io.Copy(f, bytes.NewReader(payload)); err != nil {
			t.Fatalf("upload %s: %v", target, err)
		}
		if err := f.Close(); err != nil {
			t.Fatalf("close %s: %v", target, err)
		}

		// Full download and checksum against the bytes uploaded.
		rf, err := aliceSFTP.Open(target)
		if err != nil {
			t.Fatalf("open %s: %v", target, err)
		}
		got := sftpSHA256(t, rf)
		_ = rf.Close()
		if got != want {
			t.Fatalf("download checksum mismatch for %s", target)
		}

		// Ranged download from the middle (the resume path a client uses).
		half := int64(sftpUploadSize / 2)
		rf, err = aliceSFTP.Open(target)
		if err != nil {
			t.Fatalf("reopen %s: %v", target, err)
		}
		tail := sftpSHA256(t, io.NewSectionReader(rf, half, int64(sftpUploadSize)-half))
		_ = rf.Close()
		if tail != sha256.Sum256(payload[half:]) {
			t.Fatalf("ranged download from offset %d checksum mismatch", half)
		}

		if err := aliceSFTP.Rename(target, "/"+gsName+"/"+renamedName); err != nil {
			t.Fatalf("rename: %v", err)
		}
		if err := aliceSFTP.Mkdir("/" + gsName + "/" + dirName); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := aliceSFTP.RemoveDirectory("/" + gsName + "/" + dirName); err != nil {
			t.Fatalf("rmdir: %v", err)
		}
		if err := aliceSFTP.Remove("/" + gsName + "/" + renamedName); err != nil {
			t.Fatalf("remove: %v", err)
		}
	}) {
		return
	}

	if !t.Run("uid-bound-path-membership", func(t *testing.T) {
		scopedSFTPPaths(t, admin, aliceSFTP, port, hostKey, gsName)
	}) {
		return
	}
	afterScoped := time.Now()

	// Interrupted upload (spec US2 scenario 2, SC-003 as amended 2026-11-23):
	// uploads are atomic. Alice's key session writes the first half, then its
	// connection is dropped with the file still open. The API commits only a
	// body that ends cleanly, so no partial file may appear. She reconnects
	// with the same key and sends the whole file again, which must match the
	// source byte for byte.
	if !t.Run("interrupted-upload-atomic", func(t *testing.T) {
		payload := make([]byte, sftpUploadSize)
		if _, err := rand.Read(payload); err != nil {
			t.Fatalf("random payload: %v", err)
		}
		want := sha256.Sum256(payload)
		half := sftpUploadSize / 2
		target := "/" + gsName + "/e2e-sftp-interrupted.bin"

		f, err := aliceSFTP.Create(target)
		if err != nil {
			t.Fatalf("create %s: %v", target, err)
		}
		if _, err := f.Write(payload[:half]); err != nil {
			t.Fatalf("first half of %s: %v", target, err)
		}
		// Simulated network drop: the file handle is abandoned, not closed.
		_ = aliceSSH.Close()

		aliceSSH, aliceSFTP, err = sftpDial(port, aliceName, keyAuth, hostKey)
		if err != nil {
			t.Fatalf("alice reconnect after drop: %v", err)
		}
		// The aborted stream must never leave a partial file behind. Poll for a
		// few seconds so a late commit would be caught, not missed.
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			st, err := aliceSFTP.Stat(target)
			if err == nil {
				t.Fatalf("interrupted upload left a %d-byte file at %s, want none", st.Size(), target)
			}
			if !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("stat %s after drop: %v", target, err)
			}
			time.Sleep(time.Second)
		}

		rf, err := aliceSFTP.Create(target)
		if err != nil {
			t.Fatalf("recreate %s: %v", target, err)
		}
		if _, err := rf.Write(payload); err != nil {
			t.Fatalf("upload %s again: %v", target, err)
		}
		if err := rf.Close(); err != nil {
			t.Fatalf("close %s: %v", target, err)
		}

		dl, err := aliceSFTP.Open(target)
		if err != nil {
			t.Fatalf("open %s: %v", target, err)
		}
		got := sftpSHA256(t, dl)
		_ = dl.Close()
		if got != want {
			t.Fatalf("re-sent upload %s checksum mismatch", target)
		}
		if err := aliceSFTP.Remove(target); err != nil {
			t.Fatalf("remove %s: %v", target, err)
		}
	}) {
		return
	}

	if !t.Run("audit-source-sftp", func(t *testing.T) {
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			resp, body, err := admin.Get("/admin/audit?limit=200")
			if err != nil {
				return false, err.Error()
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return false, fmt.Sprintf("GET /admin/audit: status=%d", resp.StatusCode)
			}
			return strings.Contains(string(body), `"source":"sftp"`), "no audit row with source sftp yet"
		})
	}) {
		return
	}

	var passwordSSH *ssh.Client
	var passwordSFTP *sftp.Client
	t.Cleanup(func() {
		if passwordSSH != nil {
			_ = passwordSSH.Close()
		}
	})
	if !t.Run("per-server-login", func(t *testing.T) {
		// alice+<server> roots the session at that server's files (OD-3).
		aliceSrvPW := sftpGeneratePassword(t, alice, 32)
		conn, sc, err := sftpDial(port, aliceName+"+"+gsName, ssh.Password(aliceSrvPW), hostKey)
		if err != nil {
			t.Fatalf("alice+%s password login: %v", gsName, err)
		}
		passwordSSH, passwordSFTP = conn, sc
		names, err := sftpEntryNames(sc, "/")
		if err != nil {
			t.Fatalf("list per-server root: %v", err)
		}
		if sftpContains(names, gsName) {
			t.Fatalf("per-server root %v should not show the server folder itself", names)
		}
	}) {
		return
	}

	reserveSFTPLogins(t, afterScoped, 12)
	bob := envInstance.APIClient(t, bobName, bobPW)
	t.Cleanup(bob.Close)
	bobPassword := sftpGeneratePassword(t, bob, 24)

	if !t.Run("read-only-permission-matrix", func(t *testing.T) {
		conn, sc, err := sftpDial(port, bobName, ssh.Password(bobPassword), hostKey)
		if err != nil {
			t.Fatalf("bob password login: %v", err)
		}
		t.Cleanup(func() { _ = conn.Close() })

		names, err := sftpEntryNames(sc, "/")
		if err != nil {
			t.Fatalf("bob list root: %v", err)
		}
		if !sftpContains(names, gsName) {
			t.Fatalf("bob root listing %v: missing readable server %s", names, gsName)
		}
		if err := sc.Mkdir("/" + gsName + "/bob-denied"); err == nil {
			t.Fatalf("bob mkdir on %s: want permission denied", gsName)
		}
		if f, err := sc.Create("/" + gsName + "/bob-denied.txt"); err == nil {
			_ = f.Close()
			t.Fatalf("bob create on %s: want permission denied", gsName)
		}

		// A server bob cannot read is refused exactly like a wrong password.
		requireSFTPRefusal(t, admin, port, bobName+"+e2e-sftp-missing", ssh.Password(bobPassword), hostKey)
	}) {
		return
	}

	if !t.Run("stopped-server-files", func(t *testing.T) {
		resp, body, err := alice.Post("/servers/"+gsName+":stop", nil)
		if err != nil {
			t.Fatalf("stop server: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			t.Fatalf("stop server: status=%d body=%s", resp.StatusCode, body)
		}
		// The file-only pod serves the folder while the game stays stopped.
		envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
			if _, err := sftpEntryNames(aliceSFTP, "/"+gsName); err != nil {
				return false, err.Error()
			}
			return true, ""
		})
		pods, err := envInstance.K8s.CoreV1().Pods(sftpGamesNS).List(t.Context(), metav1.ListOptions{
			LabelSelector: "app.kubernetes.io/name=gameplane-files,app.kubernetes.io/instance=" + gsName,
		})
		if err != nil {
			t.Fatalf("list files-only pods: %v", err)
		}
		if len(pods.Items) == 0 {
			t.Fatalf("no gameplane-files pod for stopped server %s", gsName)
		}
		for _, p := range pods.Items {
			for _, c := range p.Spec.Containers {
				for _, cp := range c.Ports {
					if cp.HostPort != 0 {
						t.Fatalf("files-only pod %s exposes host port %d", p.Name, cp.HostPort)
					}
				}
			}
		}
	}) {
		return
	}

	reserveSFTPLogins(t, afterScoped, 14)
	t.Run("revocation", func(t *testing.T) {
		helpName, helpPassword, helpID := envInstance.CreateUser(t, admin, helpRole, "e2e-sftp-help")
		t.Cleanup(func() {
			if response, _, _ := admin.Delete("/users/" + helpID); response != nil {
				_ = response.Body.Close()
			}
		})
		help := envInstance.APIClient(t, helpName, helpPassword)
		t.Cleanup(help.Close)
		denied, raw, err := help.Delete("/users/" + aliceID + "/sftp/password")
		if err != nil {
			t.Fatal(err)
		}
		_ = denied.Body.Close()
		if denied.StatusCode != http.StatusForbidden {
			t.Fatalf("key revoker changed password: %d %s", denied.StatusCode, raw)
		}
		resp, body, err := help.Delete(fmt.Sprintf("/users/%s/sftp/keys/%d", aliceID, keyID))
		if err != nil {
			t.Fatalf("revoke key: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("revoke key: status=%d body=%s", resp.StatusCode, body)
		}
		// SC-006 and FR-007 require disconnection, even if a subsequent
		// file request already failed. An unrelated SSH session survives.
		closed := make(chan struct{})
		go func() {
			_ = aliceSSH.Wait()
			close(closed)
		}()
		envInstance.Eventually(t, 60*time.Second, func() (bool, string) {
			if _, err := sftpEntryNames(aliceSFTP, "/"); err == nil {
				return false, "Alice's key session can still list servers"
			}
			select {
			case <-closed:
				return true, ""
			default:
				return false, "SSH connection still open after key revocation"
			}
		})
		requireSFTPRefusal(t, admin, port, aliceName, keyAuth, hostKey)
		names, err := sftpEntryNames(passwordSFTP, "/review")
		if err != nil || !sftpContains(names, "allowed.txt") {
			t.Fatalf("independent password session after key revocation: %v %v", names, err)
		}
	})
}

func exactFileGrant(action string, paths ...string) map[string]any {
	selectors := make([]map[string]string, 0, len(paths))
	for _, name := range paths {
		selectors = append(selectors, map[string]string{"path": name, "mode": "exact"})
	}
	return map[string]any{"action": action, "selectors": selectors}
}

func scopedSFTPPaths(t *testing.T, admin *APIClient, writer *sftp.Client, port int, hostKey ssh.PublicKey, server string) {
	t.Helper()
	name, pw, id := envInstance.CreateUser(t, admin, "@assigned-servers-only", "e2e-sftp-scoped")
	t.Cleanup(func() {
		if resp, _, _ := admin.Delete("/users/" + id); resp != nil {
			_ = resp.Body.Close()
		}
	})
	panel := envInstance.APIClient(t, name, pw)
	t.Cleanup(panel.Close)
	key, login := sftpNewKey(t)
	sftpAddKey(t, panel, "scoped", key)
	folder := "/" + server + "/review"
	if err := writer.Mkdir(folder); err != nil {
		t.Fatal(err)
	}
	if err := writer.Mkdir("/" + server + "/review-out"); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"allowed.txt", "private.txt", "incoming.txt"} {
		f, err := writer.Create(folder + "/" + file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte("SFTP selection fixture")); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	endpoint := "/servers/" + server + "/access/members"
	admin = membershipClient(t, admin, endpoint, "")
	apply := func(op string, grants []map[string]any) map[string]string {
		t.Helper()
		userID, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		body := map[string]any{"operation": op, "userId": userID, "grants": grants}
		resp, raw, err := admin.Post(endpoint+"/preview", body)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		var preview struct {
			Preview   string
			UID       string
			Decisions []struct {
				After struct {
					Status  string
					Request struct {
						Action   string
						Selector struct{ Path string }
					}
				}
			}
		}
		if resp.StatusCode != 200 || json.Unmarshal(raw, &preview) != nil || preview.Preview == "" || preview.UID != admin.serverUID {
			t.Fatalf("member preview %d %s", resp.StatusCode, raw)
		}
		body["preview"] = preview.Preview
		method, route := http.MethodPost, endpoint
		if op == "edit" {
			method, route = http.MethodPut, endpoint+"/"+id
		}
		resp, raw, err = admin.Do(method, route, body)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("save member %d %s", resp.StatusCode, raw)
		}
		statuses := map[string]string{}
		for _, d := range preview.Decisions {
			statuses[d.After.Request.Action+"/"+d.After.Request.Selector.Path] = d.After.Status
		}
		return statuses
	}
	const allowed = "review/allowed.txt"
	grants := []map[string]any{{"action": "server.view"}}
	for _, action := range []string{"files.list", "files.stat", "files.read", "files.download"} {
		grants = append(grants, exactFileGrant(action, allowed))
	}
	preview := apply("invite", grants)
	if preview["files.stat/review/allowed.txt"] != "permitted" || preview["sftp.connect/"] != "denied" {
		t.Fatalf("Files-only preview: %v", preview)
	}
	pathPreview := func(verb, operation, path string, value any, want string) {
		t.Helper()
		expectSFTPPathPreview(t, panel, "/servers/"+server+"/access/preview", admin.serverUID, verb, operation, path, value, want)
	}
	pathPreview("stat", "stat", allowed, nil, "denied")
	// The same Files permissions reach the dashboard before sftp.connect.
	resp, raw, err := panel.Get("/servers/" + server + "/files/list?path=/review")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || !bytes.Contains(raw, []byte("allowed.txt")) || bytes.Contains(raw, []byte("private.txt")) {
		t.Fatalf("dashboard listing %d %s", resp.StatusCode, raw)
	}
	requireSFTPRefusal(t, admin, port, name+"+"+server, login, hostKey)
	connect := map[string]any{"action": "sftp.connect"}
	preview = apply("edit", []map[string]any{{"action": "server.view"}, connect})
	if preview["sftp.connect/"] != "unavailable" {
		t.Fatalf("target login requires at least one listable path: %v", preview)
	}
	requireSFTPRefusal(t, admin, port, name+"+"+server, login, hostKey)
	preview = apply("edit", append(grants, connect))
	if preview["sftp.connect/"] != "permitted" {
		t.Fatal("listable SFTP grant missing from preview")
	}
	conn, sc, err := sftpDial(port, name+"+"+server, login, hostKey)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	for dir, want := range map[string]string{"/": "review", "/review": "allowed.txt"} {
		names, err := sftpEntryNames(sc, dir)
		if err != nil || len(names) != 1 || names[0] != want {
			t.Fatalf("list %s: %v %v", dir, names, err)
		}
	}
	if f, err := sc.Open("/review/private.txt"); err == nil {
		_ = f.Close()
		t.Fatal("opened an unselected sibling")
	}
	pathPreview("stat", "stat", allowed, nil, "permitted")
	pathPreview("stat", "stat", "review/private.txt", nil, "unavailable")
	if _, err := sc.Stat("/review/allowed.txt"); err != nil {
		t.Fatalf("selected stat: %v", err)
	}
	if _, err := sc.Stat("/review/private.txt"); err == nil {
		t.Fatal("stat returned an unselected sibling")
	}
	const from, to = "review/incoming.txt", "review-out/moved.txt"
	apply("edit", []map[string]any{
		{"action": "server.view"}, connect, exactFileGrant("files.rename", from, to),
		exactFileGrant("files.delete", from), exactFileGrant("files.read", allowed, from), exactFileGrant("files.create", to),
		exactFileGrant("files.list", allowed, to), exactFileGrant("files.stat", allowed), exactFileGrant("files.download", allowed),
	})
	const other = "review-out/unselected.txt"
	move := func(dest string, overwrite bool, want string) {
		t.Helper()
		pathPreview("rename", "rename", from, map[string]any{"kind": "file", "to": dest, "overwrite": overwrite}, want)
	}
	move(other, false, "denied")
	if err := sc.Rename("/"+from, "/"+other); err == nil {
		t.Fatal("cross-folder rename accepted an unselected destination")
	}
	move(to, true, "denied")
	move(to, false, "permitted")
	if err := sc.Rename("/"+from, "/"+to); err != nil {
		t.Fatalf("selected cross-folder rename: %v", err)
	}
	if _, err := writer.Stat("/" + server + "/" + to); err != nil {
		t.Fatalf("selected move did not publish its destination: %v", err)
	}
	pathPreview("read", "open for read", allowed, nil, "permitted")
	f, err := sc.Open("/review/allowed.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(f)
	if err != nil || string(data) != "SFTP selection fixture" {
		t.Fatalf("selected read %q: %v", data, err)
	}
	apply("edit", grants)
	envInstance.Eventually(t, 5*time.Second, func() (bool, string) {
		var b [1]byte
		_, err := f.ReadAt(b[:], 0)
		return err != nil, "open handle still reads after removal of sftp.connect"
	})
	pathPreview("read", "open for read", allowed, nil, "denied")
}

// Compare the user's own operation preview with each of the SSH requests
// below. The member preview alone cannot describe a two-path move.
func expectSFTPPathPreview(t *testing.T, panel *APIClient, endpoint, uid, verb, operation, path string, value any, want string) {
	t.Helper()
	selected := *panel
	selected.serverUID = uid
	body := map[string]any{"expectedUid": uid, "requests": []any{map[string]any{
		"action":    "files." + verb,
		"selector":  map[string]string{"path": path, "mode": "exact"},
		"operation": map[string]string{"transport": "SFTP", "name": operation},
		"value":     value,
	}}}
	data := checkedWorkloadRequest(t, &selected, http.MethodPost, endpoint, body, http.StatusOK)
	var decisions []struct{ Status string }
	if err := json.Unmarshal(data, &decisions); err != nil || len(decisions) != 1 || decisions[0].Status != want {
		t.Fatalf("preview %s on %s: %s, want %s (%v)", operation, path, data, want, err)
	}
}
