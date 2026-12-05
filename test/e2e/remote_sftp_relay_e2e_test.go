//go:build e2e

package e2e

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// remoteSFTPRelay exposes only this registration's SFTP protocol on the
// private kind bridge. The upstream is the central panel's loopback forward.
// The daemon receives only the test CA and its own registration credential.
func remoteSFTPRelay(t *testing.T, panel, server, serviceToken string) (string, []byte) {
	t.Helper()
	upstream, err := url.Parse(panel)
	if err != nil || upstream.Scheme != "http" || upstream.Hostname() != "127.0.0.1" {
		t.Fatal("central panel requires a loopback test forward")
	}
	bridge := gatewayBridgeIP(t, clusterBKindName())
	ca := newGatewayTestCA(t)
	leaf := ca.issue(t, "", bridge)
	listener, err := tls.Listen("tcp4", net.JoinHostPort(bridge, "0"), &tls.Config{
		Certificates: []tls.Certificate{leaf.tls}, MinVersion: tls.VersionTLS12,
	})
	if err != nil {
		t.Fatal(err)
	}
	var sessions sync.Map // digests of session credentials issued through this relay
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(upstream)
			pr.Out.Header.Del("Cookie")
		},
		ModifyResponse: func(resp *http.Response) error {
			if resp.Request.URL.Path != "/sftp/v1/login" || resp.StatusCode != http.StatusOK {
				return nil
			}
			body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
			_ = resp.Body.Close()
			var issued struct{ SessionToken string }
			if err != nil || json.Unmarshal(body, &issued) != nil || !strings.HasPrefix(issued.SessionToken, "gpsftp_") {
				return errors.New("invalid SFTP login response")
			}
			sessions.Store(sha256.Sum256([]byte(issued.SessionToken)), true)
			resp.Body = io.NopCloser(bytes.NewReader(body))
			return nil
		},
	}
	serviceDigest := sha256.Sum256([]byte(serviceToken))
	files := "/servers/" + server + "/files/"
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || token == "" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		digest := sha256.Sum256([]byte(token))
		switch r.URL.Path {
		case "/sftp/v1/login", "/sftp/v1/sessions/check", "/sftp/v1/sessions/end":
			ok = r.Method == http.MethodPost && subtle.ConstantTimeCompare(digest[:], serviceDigest[:]) == 1
		case "/sftp/v1/servers", files + "list", files + "stat", files + "download":
			_, issued := sessions.Load(digest)
			ok = r.Method == http.MethodGet && issued
		default:
			ok = false
		}
		if !ok {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		proxy.ServeHTTP(w, r)
	})
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(listener) }()
	t.Cleanup(func() { _ = srv.Close() })
	return "https://" + listener.Addr().String(), ca.pem
}
