package ws

import (
	"context"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"

	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/gatewayprotocol"
)

func durationGatewayResolver(t *testing.T, handler http.Handler) *agentGatewayResolver {
	t.Helper()
	srv := newGatewayTLSTestServer(t, handler)
	t.Cleanup(srv.Close)
	resolver, home, _ := gatewayFixture(t, srv.URL)
	secret, err := home.Typed.CoreV1().Secrets("gameplane-system").Get(t.Context(), "gateway-client", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	secret.Data["ca.crt"] = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if _, err := home.Typed.CoreV1().Secrets("gameplane-system").Update(t.Context(), secret, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	return resolver
}

func durationGatewayTransport(t *testing.T, handler http.Handler) *gatewayAgentTransport {
	t.Helper()
	resolver := durationGatewayResolver(t, handler)
	_, transport, err := resolver.resolve(t.Context(), "remote", agentTarget{name: "alpha", namespace: "gameplane-games"})
	if err != nil {
		t.Fatal(err)
	}
	return transport
}

func TestGatewayTransportDelayedHeaders(t *testing.T) {
	for _, path := range []string{"/mods/install", "/mods/upload"} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			transport := durationGatewayTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if _, err := io.Copy(io.Discard, r.Body); err != nil {
					return
				}
				select {
				case <-time.After(31 * time.Second):
					w.WriteHeader(http.StatusNoContent)
				case <-r.Context().Done():
				}
			}))
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			resp, err := transport.Do(ctx, agentRequest{target: agentTarget{name: "alpha", namespace: "gameplane-games"}, method: http.MethodPost, path: path, body: strings.NewReader("archive")})
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusNoContent {
				t.Fatalf("delayed operation returned %d", resp.StatusCode)
			}
		})
	}
}

func TestGatewayTransportKeepsOperationPoliciesIndependent(t *testing.T) {
	transport := durationGatewayTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(150 * time.Millisecond):
			w.WriteHeader(http.StatusNoContent)
		case <-r.Context().Done():
		}
	}))
	transport.http.Transport.(*http.Transport).ResponseHeaderTimeout = 30 * time.Millisecond
	for _, tc := range []struct {
		path, method    string
		cancel, timeout bool
	}{
		{"/mods/install", http.MethodPost, false, false},
		{"/status", http.MethodGet, false, true},
		{"/mods/upload", http.MethodPost, true, true},
		{"/scoped/content/v1/mods/install", http.MethodPost, false, false},
		{"/scoped/content/v1/mods/upload", http.MethodPost, true, true},
		{"/scoped/files/archive", http.MethodPost, false, false},
		{"/scoped/files/download", http.MethodGet, false, false},
		{"/scoped/files/editwrite", http.MethodPut, false, false},
		{"/scoped/files/upload", http.MethodPost, true, true},
		{"/scoped/files/stream", http.MethodPut, true, true},
		{"/scoped/files/write", http.MethodPost, false, true},
		{"/scoped/files/review", http.MethodGet, false, true},
		{"/logs/history", http.MethodGet, false, true},
	} {
		t.Run(tc.path, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			if tc.cancel {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 50*time.Millisecond)
				defer cancel()
			}
			resp, err := transport.Do(ctx, agentRequest{target: agentTarget{name: "alpha", namespace: "gameplane-games"}, method: tc.method, path: tc.path})
			if resp != nil {
				defer resp.Body.Close()
			}
			if tc.cancel {
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("parent deadline lost: %v", err)
				}
			} else if tc.timeout {
				var timeout net.Error
				if !errors.As(err, &timeout) || !timeout.Timeout() {
					t.Fatalf("ordinary operation must time out: %v", err)
				}
			} else if err != nil || resp.StatusCode != http.StatusNoContent {
				t.Fatalf("long operation failed: response=%v err=%v", resp, err)
			}
		})
	}
}

func TestGatewayStreamHandshakeHonorsOperationPolicy(t *testing.T) {
	transport := durationGatewayTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		if err := conn.Write(r.Context(), websocket.MessageText, []byte(r.URL.RawQuery)); err != nil {
			t.Error(err)
		}
	}))
	base := transport.http.Transport.(*http.Transport)
	base.ResponseHeaderTimeout = 10 * time.Millisecond
	target := agentTarget{name: "alpha", namespace: "gameplane-games", uid: "remote-uid"}
	for _, path := range []string{"/logs/live", "/logs/tail", "/console"} {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		conn, resp, err := transport.Dial(ctx, target, path, "from=start&tail=10&cluster=another")
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		if err != nil {
			cancel()
			t.Fatalf("%s: %v", path, err)
		}
		_, data, err := conn.Read(ctx)
		_ = conn.CloseNow()
		cancel()
		want := ""
		if path == "/logs/tail" {
			want = "from=start&tail=10"
		}
		if err != nil || string(data) != want || base.ResponseHeaderTimeout != 10*time.Millisecond {
			t.Fatalf("%s: query=%q, error=%v, ordinary timeout=%v", path, data, err, base.ResponseHeaderTimeout)
		}
	}
	if _, err := transport.endpoint(target, http.MethodGet, "/logs/live", "", false); err == nil {
		t.Fatal("live stream accepted through HTTP transport")
	}
	if _, err := transport.endpoint(target, http.MethodGet, "/scoped/files/download", "", true); err == nil {
		t.Fatal("file download accepted through WebSocket transport")
	}
}

// A backup export whose worker holds its first byte past the 30 s header
// timeout must still reach the browser.
func TestBackupExportDownloadWaitsForGatewayHeaders(t *testing.T) {
	resolver := durationGatewayResolver(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(31 * time.Second):
			_, _ = io.WriteString(w, "archive-bytes")
		case <-r.Context().Done():
		}
	}))
	_, transport, err := resolver.resolve(t.Context(), "remote", agentTarget{name: "alpha", namespace: "gameplane-games"})
	if err != nil {
		t.Fatal(err)
	}
	client := &CaptureGatewayClient{resolver: resolver}
	target := gatewayprotocol.BackupExportTarget{Target: transport.target, Export: "export-one", ExportUID: "export-uid"}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	resp, err := client.BackupExportDownload(ctx, target, http.Header{})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || err != nil || string(body) != "archive-bytes" {
		t.Fatalf("status=%d body=%q err=%v", resp.StatusCode, body, err)
	}
}
