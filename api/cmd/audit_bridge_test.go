package main

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/GameplanePanel/gameplane/addon"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
)

const testBridgeURL = "https://gameplane-audit-syslog-bridge.panel.svc:8515/"

func bridgeStatus(url string) addon.Status {
	return addon.Status{
		Name: addon.AuditSyslogBridge, Installed: true, State: addon.StateOK,
		Record: addon.Record{Name: addon.AuditSyslogBridge, Bridge: &addon.BridgeRecord{WebhookURL: url}},
	}
}

func TestBridgeTarget_Current(t *testing.T) {
	const generated = "Bearer generated"
	unreadable := bridgeStatus(testBridgeURL)
	unreadable.State = addon.StateUnreadable
	for name, tc := range map[string]struct {
		status addon.Status
		auth   string
		token  string
		want   audit.WebhookTarget
	}{
		"not installed":    {status: addon.Status{Name: addon.AuditSyslogBridge}, token: generated},
		"unreadable":       {status: unreadable, token: generated},
		"generated token":  {status: bridgeStatus(testBridgeURL), token: generated + "\n", want: audit.WebhookTarget{URL: testBridgeURL, Auth: generated}},
		"configured token": {status: bridgeStatus(testBridgeURL), auth: "Bearer own", token: generated, want: audit.WebhookTarget{URL: testBridgeURL, Auth: "Bearer own"}},
		"no token yet":     {status: bridgeStatus(testBridgeURL), want: audit.WebhookTarget{Waiting: true}},
		// The record may name nothing but the bridge's own Service here.
		"another host":      {status: bridgeStatus("https://collector.example/"), token: generated},
		"another namespace": {status: bridgeStatus("https://gameplane-audit-syslog-bridge.other.svc:8515/"), token: generated},
		// An add-on from before the move to mTLS.
		"plain address":      {status: bridgeStatus("http://gameplane-audit-syslog-bridge.panel.svc:8514/"), token: generated, want: audit.WebhookTarget{Waiting: true}},
		"another plain host": {status: bridgeStatus("http://collector.example/"), token: generated},
	} {
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "token")
			if tc.token != "" {
				if err := os.WriteFile(file, []byte(tc.token), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			b := &bridgeTarget{
				namespace: "panel", auth: tc.auth, tokenFile: file, logger: slog.Default(),
				status: func() addon.Status { return tc.status },
			}
			if got := b.current(); got != tc.want {
				t.Errorf("current() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// A token that cannot be read for a moment does not stop the delivery; one
// that is gone does.
func TestBridgeTarget_TokenFollowsItsFile(t *testing.T) {
	dir := t.TempDir()
	b := &bridgeTarget{tokenFile: filepath.Join(dir, "token"), logger: slog.Default()}
	if err := os.WriteFile(b.tokenFile, []byte("Bearer one"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := b.readToken(); got != "Bearer one" {
		t.Fatalf("token = %q, want Bearer one", got)
	}
	if err := os.Remove(b.tokenFile); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(b.tokenFile, 0o700); err != nil { // reading a folder fails
		t.Fatal(err)
	}
	if got := b.readToken(); got != "Bearer one" {
		t.Errorf("token = %q after a failed read, want the last one", got)
	}
	if err := os.Remove(b.tokenFile); err != nil {
		t.Fatal(err)
	}
	if got := b.readToken(); got != "" {
		t.Errorf("token = %q after the Secret went, want none", got)
	}
}
