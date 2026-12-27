//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"
)

// Exercise the endpoint's API separately from the SSH deployment. A failure
// at login or directory open in one transport must not mask the UID checks,
// edit sessions or revocation in the other.
func (p *gatewayParity) sftpProtocol(t *testing.T) {
	name, panel, subject := p.newGatewayMember(t, "e2e-remote-sftp")
	line, _ := sftpNewKey(t)
	key := sftpAddKey(t, panel, "protocol", line)
	login, err := json.Marshal(map[string]string{
		"username": name + "+" + p.name, "publicKey": line, "remoteAddr": "192.0.2.5:2222",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Both live assignments belong to the same person. A cross-cluster mixup
	// would authorize the wrong file even though the grants look identical.
	const source, upload = "site.txt", "scoped-upload.txt"
	files := []any{map[string]string{"action": "server.view"}}
	for _, action := range []string{"files.list", "files.read", "files.download"} {
		files = append(files, exactFileGrant(action, source, upload))
	}
	files = append(files, exactFileGrant("files.stat", source))
	connected := append([]any{map[string]string{"action": "sftp.connect"}}, files...)
	uploadOnly := append([]any{exactFileGrant("files.upload", upload)}, connected...)
	full := append([]any{exactFileGrant("files.create", upload)}, uploadOnly...)
	type placement struct{ marker, cluster, uid, other string }
	places := []placement{{"local", "local", p.localUID, p.remoteUID}, {"remote", p.cluster, p.remoteUID, p.localUID}}
	for _, at := range places {
		p.assignFileMember(t, subject, at.cluster, "invite", files)
	}
	for _, at := range places {
		t.Run(at.marker, func(t *testing.T) {
			service := p.sftpServiceToken(t, at.cluster)
			preview := func(want string) {
				t.Helper()
				route := "/servers/" + p.name + "/access/preview?cluster=" + url.QueryEscape(at.cluster) + "&namespace=" + sftpGamesNS
				expectSFTPPathPreview(t, panel, route, at.uid, "read", "open for read", source, nil, want)
			}
			preview("denied")
			const endpoint = "/sftp/v1/login"
			sftpWire(t, panel.BaseURL, service, http.MethodPost, endpoint, login, http.StatusUnauthorized)
			p.assignFileMember(t, subject, at.cluster, "edit", full)
			preview("permitted")
			raw := sftpWire(t, panel.BaseURL, service, http.MethodPost, endpoint, login, http.StatusOK)
			var session struct {
				SessionToken string
				Target       struct{ UID, Namespace, Server string }
			}
			if json.Unmarshal(raw, &session) != nil || session.SessionToken == "" ||
				session.Target.Server != p.name || session.Target.Namespace != sftpGamesNS || session.Target.UID != at.uid {
				t.Fatal("SFTP login did not bind the current server")
			}
			token := session.SessionToken
			var inventory struct {
				Items []struct{ UID, Namespace, Server string }
			}
			raw = sftpWire(t, panel.BaseURL, token, http.MethodGet, "/sftp/v1/servers", nil, http.StatusOK)
			if json.Unmarshal(raw, &inventory) != nil || len(inventory.Items) != 1 || inventory.Items[0] != session.Target {
				t.Fatal("server list did not match the login target")
			}
			root := "/servers/" + p.name + "/files/"
			call := func(method, route string, body []byte, status int) []byte {
				t.Helper()
				return sftpWire(t, panel.BaseURL, token, method, root+route+"&namespace="+sftpGamesNS, body, status)
			}
			pin := "&expectedUID=" + url.QueryEscape(at.uid)
			list := "list?path=/"
			for _, extra := range []string{"", "&expectedUID=" + at.other, pin + pin} {
				call(http.MethodGet, list+extra, nil, http.StatusForbidden)
			}
			var entries []struct{ Name string }
			raw = call(http.MethodGet, list+pin, nil, http.StatusOK)
			if json.Unmarshal(raw, &entries) != nil || len(entries) != 1 || entries[0].Name != source {
				t.Fatalf("wrong SFTP selection: %s", raw)
			}
			stat := "stat?listed=1&path=/" + source + pin
			call(http.MethodGet, stat, nil, http.StatusNoContent)
			call(http.MethodGet, "stat?listed=1&path=/game.log"+pin, nil, http.StatusForbidden)
			call(http.MethodGet, "stat?intent=read&follow=true&path=/"+source+pin, nil, http.StatusOK)
			get := "download?path=/" + source + pin
			if data := call(http.MethodGet, get+"&cluster=local", nil, http.StatusOK); string(data) != "SITE:"+at.marker+"\n" {
				t.Fatalf("wrong SFTP file for %s", at.marker)
			}
			open := func() string {
				t.Helper()
				path := "?path=/" + upload + pin
				raw := call(http.MethodPost, "editopen"+path+"&excl=true", nil, http.StatusOK)
				var edit struct {
					ID   string
					Size *int64
				}
				if json.Unmarshal(raw, &edit) != nil || edit.ID == "" || edit.Size == nil || *edit.Size != 0 {
					t.Fatal("missing edit ID or initial size")
				}
				path += "&id=" + url.QueryEscape(edit.ID)
				call(http.MethodPut, "editwrite"+path+"&offset=0", []byte(at.marker), http.StatusNoContent)
				return path
			}
			edit := open()
			p.assignFileMember(t, subject, at.cluster, "edit", uploadOnly)
			call(http.MethodPost, "editcommit"+edit, nil, http.StatusForbidden)
			call(http.MethodGet, "download?path=/"+upload+pin, nil, http.StatusNotFound)
			p.assignFileMember(t, subject, at.cluster, "edit", full)
			call(http.MethodDelete, "editabort"+edit, nil, http.StatusNoContent)
			call(http.MethodPost, "editcommit"+open(), nil, http.StatusNoContent)
			if got := call(http.MethodGet, "download?path=/"+upload+pin, nil, http.StatusOK); string(got) != at.marker {
				t.Fatal("a committed edit reached the wrong volume")
			}
			p.assignFileMember(t, subject, at.cluster, "edit", files)
			preview("denied")
			call(http.MethodGet, stat, nil, http.StatusForbidden)
			call(http.MethodGet, get, nil, http.StatusForbidden)
			if at.cluster == p.cluster {
				p.expect(t, panel, http.MethodDelete, "/users/me/sftp/keys/"+strconv.FormatInt(key, 10), nil, http.StatusNoContent)
				call(http.MethodGet, get, nil, http.StatusUnauthorized)
			}
		})
	}
}

// Use only the supplied bearer credential. No browser cookie jar, redirects
// or response bodies from the credential exchange enter this client's logs.
func sftpWire(t *testing.T, base, token, method, route string, body []byte, status int) []byte {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, base+route, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		content := "application/json"
		if method == http.MethodPut {
			content = "application/octet-stream"
		}
		req.Header.Set("Content-Type", content)
	}
	client := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || resp.StatusCode != status {
		t.Fatalf("%s %s = %d, want %d (%v)", method, req.URL.Path, resp.StatusCode, status, err)
	}
	if resp.StatusCode == http.StatusOK && req.URL.Path == "/sftp/v1/login" {
		requireNoStore(t, resp)
	}
	return data
}
