//go:build e2e

package e2e

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// featureServersCommand sends one console command and returns the reply.
func featureServersCommand(t *testing.T, cli *APIClient, server, command string) (string, error) {
	t.Helper()
	conn, stop := dialAuthedWS(t, cli, "/ws/servers/"+server+"/console")
	defer stop()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	request, err := json.Marshal(map[string]string{"kind": "cmd", "body": command})
	if err != nil {
		return "", fmt.Errorf("encode command: %w", err)
	}
	if err := conn.Write(ctx, websocket.MessageText, request); err != nil {
		return "", fmt.Errorf("send command: %w", err)
	}
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return "", fmt.Errorf("read reply: %w", err)
		}
		var reply struct{ Kind, Body string }
		if err := json.Unmarshal(data, &reply); err != nil {
			return "", fmt.Errorf("decode reply %q: %w", data, err)
		}
		switch reply.Kind {
		case "out":
			return reply.Body, nil
		case "err":
			return "", errors.New(reply.Body)
		}
	}
}

// featureServersCertificate is a self-signed loopback key pair for the fake
// HTTPS console.
func featureServersCertificate(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})) +
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private}))
}

func TestFeatureServers_ConsoleProtocols(t *testing.T) {
	t.Parallel()
	// Source RCON is covered by the stop test and the gateway parity suite.
	cases := []struct {
		claim, protocol string
		port            int
		commands        []string
		want            string
	}{
		{"telnet", "telnet", 8081, []string{"help"}, "reply-telnet:help"},
		{"WebSocket", "websocket", 28016, []string{"serverinfo"}, "reply-websocket:serverinfo"},
		{"BattlEye", "battleye", 2302, []string{"players now"}, "reply-battleye:players now"},
		{"Satisfactory", "satisfactory", 7777, []string{"server.SaveGame"}, "reply-satisfactory:server.SaveGame"},
		{"Palworld", "palworld", 8212, []string{"announce hello there", "info"}, "announced=hello there"},
		{"Nuclear Option without authentication", "nuclearoption", 7779, []string{"get-mission-time"}, "reply-nuclearoption:get-mission-time"},
		{"REST", "rest", 9000, []string{"status"}, "reply-rest:status"},
	}
	for _, tc := range cases {
		t.Run(tc.claim, func(t *testing.T) {
			t.Parallel()
			admin := featureAdmin(t)
			spec := featureServersFakeGame(t, tc.protocol, tc.port, nil)
			var server map[string]any
			passwordless := tc.protocol == "nuclearoption"
			if passwordless {
				rcon := spec["rcon"].(map[string]any)
				rcon["authentication"] = false
				delete(rcon, "passwordEnv")
			}
			if tc.protocol == "satisfactory" {
				server = map[string]any{"env": []any{map[string]any{"name": "TLS_PEM", "value": featureServersCertificate(t)}}}
			}
			name := featureServersStart(t, "console", spec, server)
			envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
				var reply string
				for _, command := range tc.commands {
					var err error
					if reply, err = featureServersCommand(t, admin, name, command); err != nil {
						return false, command + ": " + err.Error()
					}
				}
				return strings.Contains(reply, tc.want), "reply " + reply
			})
			if !passwordless {
				return
			}
			_, err := envInstance.K8s.CoreV1().Secrets(featureServersNS).Get(t.Context(), name+"-rcon", metav1.GetOptions{})
			if !apierrors.IsNotFound(err) {
				t.Errorf("passwordless console has a password Secret: %v", err)
			}
			if env := featureServersExec(t, featureServersNS, name, "env"); strings.Contains(env, "RCON_PASSWORD") {
				t.Error("passwordless game was given RCON_PASSWORD")
			}
		})
	}
}

func TestFeatureServers_PTYActions(t *testing.T) {
	t.Parallel()
	admin := featureAdmin(t)
	name := featureServersName("action")
	// Quick actions run only on a template a Module installed.
	featureModuleTemplate(t, name, map[string]any{
		"command":     []any{"sh", "-c", featureServersLogger},
		"consoleMode": "pty",
		"capabilities": map[string]any{"actions": []any{map[string]any{
			"id": "say", "displayName": "Say",
			"commands": []any{"say {{.Params.message}} n={{.Params.count}} mode={{.Params.mode}}"},
			"params": []any{
				map[string]any{"name": "message", "type": "string", "required": true},
				map[string]any{"name": "count", "type": "int", "required": true},
				map[string]any{"name": "mode", "type": "enum", "enum": []any{"calm", "loud"}, "required": true},
			},
		}}},
	})
	featureServersServer(t, featureServersNS, name, name, nil)
	featureServersWaitUp(t, featureServersNS, name)
	selected := *admin
	selected.serverUID = string(featureServersCR(t, featureServersNS, name).GetUID())
	run := "/servers/" + name + "/actions/run?cluster=local&namespace=" + featureServersNS
	say := func(message, count, mode string) (int, []byte) {
		return featureServersDo(t, &selected, http.MethodPost, run, map[string]any{
			"id": "say", "params": map[string]string{"message": message, "count": count, "mode": mode},
		})
	}
	received := func(line string) {
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			log := featureServersExec(t, featureServersNS, name, "sh", "-c", "cat /data/commands.log 2>/dev/null || true")
			return strings.Contains(log, line), "game log: " + log
		})
	}

	if !t.Run("an action reaches a PTY-only game", func(t *testing.T) {
		envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
			status, body := say("first words", "1", "calm")
			return status == http.StatusOK, fmt.Sprintf("%d %s", status, body)
		})
		received("say first words n=1 mode=calm")
	}) {
		return
	}

	t.Run("invalid input is rejected and nothing reaches the console", func(t *testing.T) {
		for label, input := range map[string][3]string{
			"newline":           {"hi\ninjected", "1", "calm"},
			"carriage return":   {"hi\rinjected", "1", "calm"},
			"command separator": {"hi; injected", "1", "calm"},
			"quote":             {`hi" injected`, "1", "calm"},
			"non-integer":       {"injected", "many", "calm"},
			"unknown choice":    {"injected", "1", "shout"},
			"missing required":  {"", "1", "calm"},
		} {
			if status, body := say(input[0], input[1], input[2]); status != http.StatusBadRequest {
				t.Errorf("%s: %d %s, want 400", label, status, body)
			}
		}
		if status, body := say("last words", "2", "loud"); status != http.StatusOK {
			t.Fatalf("valid action after the refusals: %d %s", status, body)
		}
		received("say last words n=2 mode=loud")
		if log := featureServersExec(t, featureServersNS, name, "cat", "/data/commands.log"); strings.Contains(log, "injected") {
			t.Fatalf("rejected input reached the console: %q", log)
		}
	})
}
