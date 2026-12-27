//go:build e2e

package e2e

import (
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// Use the daemon's virtual root so the account boundary is exercised even
// when a separate file operation in remoteSSH fails. The two sessions must
// observe changes to the same remote membership without reconnecting.
func (p *gatewayParity) remoteKeyRevocation(t *testing.T) {
	port, hostKey := p.startRemoteSFTP(t, "sftp-key-")
	role := "key-" + p.name
	createMulticlusterPanelRole(t, p.admin, role, []string{"userSftp:read", "userSftp:revokeKey"})
	help := sftpKeyHelpDesk(t, p.admin, role)
	name, panel, subject := p.newGatewayMember(t, "e2e-key")
	line, auth := sftpNewKey(t)
	key := sftpAddKey(t, panel, "revocation", line)
	password := sftpGeneratePassword(t, panel, 32)
	grants := []any{map[string]string{"action": "server.view"}, map[string]string{"action": "sftp.connect"}}
	for _, action := range []string{"files.list", "files.stat", "files.read", "files.download"} {
		grants = append(grants, exactFileGrant(action, "site.txt"))
	}
	p.assignFileMember(t, subject, p.cluster, "invite", grants)
	dial := func(method ssh.AuthMethod) (*ssh.Client, *sftp.Client) {
		t.Helper()
		conn, files, err := sftpDial(port, name, method, hostKey)
		if err != nil {
			t.Fatalf("remote SSH login: %v", err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn, files
	}
	keyConn, byKey := dial(auth)
	_, byPassword := dial(ssh.Password(password))
	check := func(files *sftp.Client, want ...string) {
		t.Helper()
		names, err := sftpEntryNames(files, "/")
		if err != nil || !slices.Equal(names, want) {
			t.Fatalf("remote server list %v (%v), want %v", names, err, want)
		}
	}
	base := fmt.Sprintf("/users/%d/sftp/", subject)
	keyPath := fmt.Sprintf("%skeys/%d", base, key)
	credentialRequest(t, help, http.MethodDelete, keyPath, nil, http.StatusForbidden)
	check(byKey, p.name)
	check(byPassword, p.name)

	p.assignFileMember(t, subject, p.cluster, "remove", nil)
	check(byKey)
	check(byPassword)
	credentialRequest(t, help, http.MethodDelete, base+"password", nil, http.StatusForbidden)
	credentialRequest(t, help, http.MethodDelete, keyPath, nil, http.StatusNoContent)
	requireSFTPDisconnect(t, keyConn, byKey)

	// The password and the revoked key now face the same eligible inventory.
	p.assignFileMember(t, subject, p.cluster, "invite", grants)
	check(byPassword, p.name)
	requireSFTPRefusal(t, p.admin, port, name, auth, hostKey)
}
