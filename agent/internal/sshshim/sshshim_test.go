package sshshim

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"encoding/pem"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func TestParseArgs(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		want    Config
		wantErr string
	}{
		{name: "host user port", args: []string{"nas.lan", "-p", "2222", "-l", "backup", "-s", "sftp"}, want: Config{Host: "nas.lan", Port: "2222", User: "backup"}},
		{name: "default port", args: []string{"nas.lan", "-l", "backup", "-s", "sftp"}, want: Config{Host: "nas.lan", Port: "22", User: "backup"}},
		{name: "bracketed ipv6", args: []string{"[fd00::1]", "-l", "backup", "-s", "sftp"}, want: Config{Host: "fd00::1", Port: "22", User: "backup"}},
		{name: "no args", args: nil, wantErr: "usage"},
		{name: "option first", args: []string{"-o", "x"}, wantErr: "usage"},
		{name: "missing value", args: []string{"nas.lan", "-l"}, wantErr: "needs a value"},
		{name: "bad port", args: []string{"nas.lan", "-p", "0", "-l", "u", "-s", "sftp"}, wantErr: "invalid port"},
		{name: "unknown option", args: []string{"nas.lan", "-o", "StrictHostKeyChecking=no", "-s", "sftp"}, wantErr: "unsupported option"},
		{name: "other subsystem", args: []string{"nas.lan", "-l", "u", "-s", "shell"}, wantErr: "only the sftp subsystem"},
		{name: "no user", args: []string{"nas.lan", "-s", "sftp"}, wantErr: "no user"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseArgs(tc.args)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

// startServer runs an SSH server on loopback that accepts one user key and
// answers the sftp subsystem by echoing stdin back.
func startServer(t *testing.T, hostKey ssh.Signer, userKey ssh.PublicKey) string {
	t.Helper()
	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if bytes.Equal(key.Marshal(), userKey.Marshal()) {
				return nil, nil
			}
			return nil, io.ErrUnexpectedEOF
		},
	}
	cfg.AddHostKey(hostKey)
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serveConn(c, cfg)
		}
	}()
	return ln.Addr().String()
}

func serveConn(c net.Conn, cfg *ssh.ServerConfig) {
	_, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		_ = c.Close()
		return
	}
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		ch, chReqs, err := nc.Accept()
		if err != nil {
			continue
		}
		go func() {
			for req := range chReqs {
				ok := req.Type == "subsystem" && len(req.Payload) > 4 && string(req.Payload[4:]) == "sftp"
				_ = req.Reply(ok, nil)
				if ok {
					_, _ = io.Copy(ch, ch)
					_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
					_ = ch.Close()
				}
			}
		}()
	}
}

func newSigner(t *testing.T) (ssh.Signer, []byte) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return signer, pem.EncodeToMemory(block)
}

func writeFiles(t *testing.T, keyPEM []byte, knownHosts string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	key := filepath.Join(dir, "ssh-privatekey")
	kh := filepath.Join(dir, "known_hosts")
	if err := os.WriteFile(key, keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kh, []byte(knownHosts), 0o600); err != nil {
		t.Fatal(err)
	}
	return key, kh
}

func serverConfig(t *testing.T, addr string) Config {
	t.Helper()
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	return Config{Host: host, Port: port, User: "backup"}
}

func TestRunPinnedHostKey(t *testing.T) {
	hostKey, _ := newSigner(t)
	user, userPEM := newSigner(t)
	addr := startServer(t, hostKey, user.PublicKey())
	key, kh := writeFiles(t, userPEM, "# comment\n"+knownhosts.Line([]string{addr}, hostKey.PublicKey())+"\n")
	var out bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := Run(ctx, serverConfig(t, addr), key, kh, strings.NewReader("sftp bytes"), &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	if out.String() != "sftp bytes" {
		t.Fatalf("stdout = %q", out.String())
	}
}

func TestRunRejectsOtherHostKey(t *testing.T) {
	hostKey, _ := newSigner(t)
	pinned, _ := newSigner(t)
	user, userPEM := newSigner(t)
	addr := startServer(t, hostKey, user.PublicKey())
	key, kh := writeFiles(t, userPEM, knownhosts.Line([]string{addr}, pinned.PublicKey())+"\n")
	err := Run(context.Background(), serverConfig(t, addr), key, kh, strings.NewReader(""), io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "handshake") {
		t.Fatalf("err = %v, want a handshake failure", err)
	}
}

func TestRunNeedsKnownHostsEntry(t *testing.T) {
	other, _ := newSigner(t)
	_, userPEM := newSigner(t)
	key, kh := writeFiles(t, userPEM, knownhosts.Line([]string{"elsewhere.example"}, other.PublicKey())+"\n")
	err := Run(context.Background(), Config{Host: "127.0.0.1", Port: "1", User: "u"}, key, kh, strings.NewReader(""), io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "no entry for 127.0.0.1:1") {
		t.Fatalf("err = %v", err)
	}
}

func TestRunRSAHostKeyAlgorithms(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	hostKey, err := ssh.NewSignerFromKey(rsaKey)
	if err != nil {
		t.Fatal(err)
	}
	user, userPEM := newSigner(t)
	addr := startServer(t, hostKey, user.PublicKey())
	key, kh := writeFiles(t, userPEM, knownhosts.Line([]string{addr}, hostKey.PublicKey())+"\n")
	cfg, err := clientConfig(serverConfig(t, addr), key, kh)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(cfg.HostKeyAlgorithms, ",") != "rsa-sha2-512,rsa-sha2-256,ssh-rsa" {
		t.Fatalf("algorithms = %v", cfg.HostKeyAlgorithms)
	}
	if err := Run(context.Background(), serverConfig(t, addr), key, kh, strings.NewReader("x"), io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
}

func TestRunFileErrors(t *testing.T) {
	hostKey, _ := newSigner(t)
	_, userPEM := newSigner(t)
	line := knownhosts.Line([]string{"127.0.0.1:1"}, hostKey.PublicKey()) + "\n"
	cfg := Config{Host: "127.0.0.1", Port: "1", User: "u"}
	dir := t.TempDir()

	if err := Run(context.Background(), cfg, filepath.Join(dir, "none"), filepath.Join(dir, "none"), nil, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "read private key") {
		t.Fatalf("missing key: %v", err)
	}
	badKey, kh := writeFiles(t, []byte("not a key"), line)
	if err := Run(context.Background(), cfg, badKey, kh, nil, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "parse private key") {
		t.Fatalf("bad key: %v", err)
	}
	key, _ := writeFiles(t, userPEM, line)
	if err := Run(context.Background(), cfg, key, filepath.Join(dir, "none"), nil, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "read known_hosts") {
		t.Fatalf("missing known_hosts: %v", err)
	}
	// Nothing listens on port 1 on loopback, so the connection is refused.
	if err := Run(context.Background(), cfg, key, kh, nil, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "connect") {
		t.Fatalf("refused: %v", err)
	}
}

func TestRunCancelled(t *testing.T) {
	hostKey, _ := newSigner(t)
	user, userPEM := newSigner(t)
	addr := startServer(t, hostKey, user.PublicKey())
	key, kh := writeFiles(t, userPEM, knownhosts.Line([]string{addr}, hostKey.PublicKey())+"\n")
	ctx, cancel := context.WithCancel(context.Background())
	stdin, w := io.Pipe()
	defer func() { _ = w.Close() }()
	go func() {
		time.Sleep(200 * time.Millisecond)
		cancel()
	}()
	err := Run(ctx, serverConfig(t, addr), key, kh, stdin, io.Discard, io.Discard)
	// Cancelled during the dial or handshake, or while the session runs.
	if err == nil || (!strings.Contains(err.Error(), "context canceled") && !strings.Contains(err.Error(), "operation was canceled")) {
		t.Fatalf("err = %v", err)
	}
}

func TestMainExitStatus(t *testing.T) {
	var stderr bytes.Buffer
	if code := Main(context.Background(), []string{"-x"}, nil, io.Discard, &stderr); code != exitFailure {
		t.Fatalf("code = %d", code)
	}
	if !strings.Contains(stderr.String(), "gameplane ssh: usage") {
		t.Fatalf("stderr = %q", stderr.String())
	}
	// Valid arguments, but the default key files do not exist in the test.
	stderr.Reset()
	if code := Main(context.Background(), []string{"nas.lan", "-l", "u", "-s", "sftp"}, nil, io.Discard, &stderr); code != exitFailure {
		t.Fatalf("code = %d", code)
	}
	if !strings.Contains(stderr.String(), "read private key") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestInstall(t *testing.T) {
	dir := t.TempDir()
	if err := Install(dir); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, "ssh"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 || info.Size() == 0 {
		t.Fatalf("mode %v size %d", info.Mode().Perm(), info.Size())
	}
	if err := Install(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("install into a missing directory succeeded")
	}
}

func TestCopyExecutableErrors(t *testing.T) {
	dir := t.TempDir()
	if err := copyExecutable(filepath.Join(dir, "none"), filepath.Join(dir, "out")); err == nil {
		t.Fatal("copy of a missing file succeeded")
	}
	// A directory opens but cannot be read as a file.
	if err := copyExecutable(dir, filepath.Join(dir, "out")); err == nil || !strings.Contains(err.Error(), "copy to") {
		t.Fatalf("err = %v", err)
	}
}

func TestProbeKey(t *testing.T) {
	var k probeKey
	if k.Type() == "" || len(k.Marshal()) == 0 || k.Verify(nil, nil) == nil {
		t.Fatal("probe key must never verify")
	}
}
