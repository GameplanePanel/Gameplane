//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// The port forwards can give HTTP and SSH the same source address. There
// are at most seven more logins after the scoped user connects. Even if all
// seven preceding logins spent tokens at once, three tokens remain then.
// The API refills one per twelve seconds. Count time spent transferring the
// large file and stopping the server before reserving the next batch.
func reserveSFTPLogins(t *testing.T, afterScoped time.Time, total int) {
	t.Helper()
	const burst = 10
	deadline := afterScoped.Add(time.Duration(total-burst) * 12 * time.Second)
	if delay := time.Until(deadline); delay > 0 {
		select {
		case <-time.After(delay):
		case <-t.Context().Done():
			t.Fatal("login budget wait canceled")
		}
	}
}

// SSH hides the reason for a refusal. Require a fresh synchronous audit
// entry from the panel. Connection failures, stale entries, a broken SFTP
// subsystem and the rate limiter cannot satisfy a negative login assertion.
func requireSFTPRefusal(t *testing.T, admin *APIClient, port int, user string, method ssh.AuthMethod, hostKey ssh.PublicKey) {
	t.Helper()
	type event struct {
		ID                          int64
		Actor, Source, Path, Reason string
		Status                      int
	}
	recent := func() []event {
		t.Helper()
		raw := checkedWorkloadRequest(t, admin, http.MethodGet, "/admin/audit?limit=50", nil, http.StatusOK)
		var rows []event
		if err := json.Unmarshal(raw, &rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	var before int64
	for _, e := range recent() {
		before = max(before, e.ID)
	}
	if conn, _, err := sftpDial(port, user, method, hostKey); err == nil {
		_ = conn.Close()
		t.Fatalf("unexpected SFTP login as %s", user)
	}
	actor, _, _ := strings.Cut(user, "+")
	for _, e := range recent() {
		if e.ID > before && e.Actor == actor && e.Source == "sftp" && e.Path == "/sftp/v1/login" &&
			e.Status == http.StatusUnauthorized && e.Reason == "sftp-login-failed" {
			return
		}
	}
	t.Fatalf("missing a new SFTP login refusal for %s", actor)
}

// The help desk can revoke a covered account's key but has no password duty.
func sftpKeyHelpDesk(t *testing.T, admin *APIClient, helpRole string) *APIClient {
	t.Helper()
	helpName, helpPassword, helpID := envInstance.CreateUser(t, admin, helpRole, "e2e-sftp-help")
	t.Cleanup(func() {
		if response, _, _ := admin.Delete("/users/" + helpID); response != nil {
			_ = response.Body.Close()
		}
	})
	help := envInstance.APIClient(t, helpName, helpPassword)
	t.Cleanup(help.Close)
	return help
}

// Require disconnection even when a file request already failed.
func requireSFTPDisconnect(t *testing.T, conn *ssh.Client, files *sftp.Client) {
	t.Helper()
	closed := make(chan struct{})
	go func() {
		_ = conn.Wait()
		close(closed)
	}()
	envInstance.Eventually(t, 60*time.Second, func() (bool, string) {
		if _, err := sftpEntryNames(files, "/"); err == nil {
			return false, "revoked key session can still list servers"
		}
		select {
		case <-closed:
			return true, ""
		default:
			return false, "SSH connection still open after key revocation"
		}
	})
}
