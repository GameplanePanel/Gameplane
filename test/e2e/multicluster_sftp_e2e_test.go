//go:build e2e

package e2e

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"golang.org/x/crypto/ssh"
)

// remoteSFTPEndpointChecks covers spec 040's remote-cluster endpoint on the
// central panel, as the sftp-remote-endpoint subtest of
// TestMultiCluster_TokenRemoteGrant (it reuses that test's admin login and
// registered remote cluster clusterID): a registered remote cluster gets its
// own SFTP endpoint address, host key fingerprint and service tokens. It checks
// the admin contract only: PUT sets the endpoint, tokens are shown once and
// capped at two active, the listing never echoes a token, a revoked token
// disappears, and the panel's own cluster refuses a remote endpoint.
//
// TestMultiCluster_GatewayParity/remote-ssh-sftp exercises the separate SSH
// transport through a daemon in B and an authenticated TLS route back to A.
func remoteSFTPEndpointChecks(t *testing.T, admin, endpointEditor *APIClient, clusterID string) {
	t.Helper()
	// A real SHA256 fingerprint in OpenSSH form; the panel only checks the shape.
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate host key: %v", err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatalf("ssh public key: %v", err)
	}
	fingerprint := ssh.FingerprintSHA256(sshPub)
	const address = "sftp.e2e-remote.example.test:2222"

	route := "/clusters/" + clusterID + "/sftp"
	tokens := route + "-token"
	credentialRequest(t, endpointEditor, http.MethodPut, route, map[string]string{
		"address":            address,
		"hostKeyFingerprint": fingerprint,
	}, http.StatusOK)

	credentialRequest(t, endpointEditor, http.MethodPost, tokens, nil, http.StatusForbidden)
	firstID, firstToken := issueTestToken(t, admin, tokens, nil, "gpsftps_")
	secondID, secondToken := issueTestToken(t, admin, tokens, nil, "gpsftps_")
	if firstID == secondID || firstToken == secondToken {
		t.Fatal("token rotation reused a credential")
	}
	firstPath := fmt.Sprintf("%s/%d", tokens, firstID)
	credentialRequest(t, endpointEditor, http.MethodDelete, firstPath, nil, http.StatusForbidden)

	// Error ids travel in the problem+json body, so ask for it.
	if status, id, _ := ssoRulesProblem(t, admin, http.MethodPost, "/clusters/"+clusterID+"/sftp-token", nil); status != http.StatusConflict || id != "server.sftp.token_limit_reached" {
		t.Fatalf("third sftp token: want 409 server.sftp.token_limit_reached, got status=%d id=%s", status, id)
	}

	// A working address editor still has no access to either active token.
	read := func(client *APIClient) []byte {
		t.Helper()
		body := credentialRequest(t, client, http.MethodGet, route, nil, http.StatusOK)
		requireTokensHidden(t, body, firstToken, secondToken)
		return body
	}
	var editor struct {
		Address            string
		HostKeyFingerprint string
		Tokens             json.RawMessage
		Capabilities       struct {
			ViewEndpoint, EditEndpoint, ViewTokens, IssueToken, RevokeToken bool
		}
	}
	if json.Unmarshal(read(endpointEditor), &editor) != nil || editor.Address != address || editor.HostKeyFingerprint != fingerprint ||
		editor.Tokens != nil || !editor.Capabilities.ViewEndpoint || !editor.Capabilities.EditEndpoint ||
		editor.Capabilities.ViewTokens || editor.Capabilities.IssueToken || editor.Capabilities.RevokeToken {
		t.Fatal("endpoint-only editor did not receive exactly the allowed endpoint fields and duties")
	}
	checkActive := func(ids ...int64) {
		t.Helper()
		var view struct {
			Local                                bool
			Cluster, Address, HostKeyFingerprint string
			Tokens                               []struct {
				ID            int64
				Token, Digest json.RawMessage
			}
		}
		if json.Unmarshal(read(admin), &view) != nil || view.Local || view.Cluster != clusterID ||
			view.Address != address || view.HostKeyFingerprint != fingerprint || len(view.Tokens) != len(ids) {
			t.Fatalf("expected the selected remote endpoint and %d active service tokens", len(ids))
		}
		active := make(map[int64]bool, len(ids))
		for _, id := range ids {
			active[id] = true
		}
		for _, item := range view.Tokens {
			if !active[item.ID] || item.Token != nil || item.Digest != nil {
				t.Fatalf("unexpected SFTP service token metadata for ID %d", item.ID)
			}
			delete(active, item.ID)
		}
	}
	checkActive(firstID, secondID)
	credentialRequest(t, admin, http.MethodDelete, firstPath, nil, http.StatusNoContent)
	checkActive(secondID)

	// The panel's own cluster takes its endpoint from Helm, never from PUT.
	status, id, _ := ssoRulesProblem(t, admin, http.MethodPut, "/clusters/local/sftp", map[string]string{
		"address":            address,
		"hostKeyFingerprint": fingerprint,
	})
	if status < 400 || status >= 500 || id != "server.sftp.endpoint_local" {
		t.Fatalf("PUT local sftp endpoint: want a 4xx server.sftp.endpoint_local refusal, got status=%d id=%s", status, id)
	}
}
