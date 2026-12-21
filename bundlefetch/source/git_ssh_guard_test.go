package source

import (
	"errors"
	"net"
	"testing"

	"golang.org/x/net/proxy"

	"github.com/GameplanePanel/gameplane/netguard"
)

func TestGitProxyOptions(t *testing.T) {
	for _, url := range []string{"https://example.com/org/repo.git", "file:///tmp/repo"} {
		if got := gitProxyOptions(url); got.URL != "" {
			t.Fatalf("%s: proxy %q, want none", url, got.URL)
		}
	}
	for _, url := range []string{"ssh://git@example.com/org/repo.git", "git@example.com:org/repo.git"} {
		if got := gitProxyOptions(url); got.URL != guardedSSHProxy.URL {
			t.Fatalf("%s: proxy %q, want %q", url, got.URL, guardedSSHProxy.URL)
		}
	}
}

// TestGuardedSSHDialerChecksTheDialedAddress drives the dialer go-git's ssh
// transport gets for guardedSSHProxy: the address it connects to is checked
// at dial time, whatever an earlier DNS lookup said.
func TestGuardedSSHDialerChecksTheDialedAddress(t *testing.T) {
	gitProxyOptions("ssh://git@example.com/org/repo.git")
	u, err := guardedSSHProxy.FullURL()
	if err != nil {
		t.Fatal(err)
	}
	dialer, err := proxy.FromURL(u, proxy.Direct)
	if err != nil {
		t.Fatal(err)
	}
	// go-git requires a ContextDialer for a proxy.
	ctxDialer, ok := dialer.(proxy.ContextDialer)
	if !ok {
		t.Fatalf("dialer %T is no proxy.ContextDialer", dialer)
	}
	for _, addr := range []string{"169.254.169.254:22", "224.0.0.1:22"} {
		if conn, err := ctxDialer.DialContext(t.Context(), "tcp", addr); !errors.Is(err, netguard.ErrBlockedAddr) {
			if conn != nil {
				_ = conn.Close()
			}
			t.Fatalf("%s: err %v, want ErrBlockedAddr", addr, err)
		}
	}
	// An allowed address connects.
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	go func() {
		if c, err := ln.Accept(); err == nil {
			_ = c.Close()
		}
	}()
	conn, err := ctxDialer.DialContext(t.Context(), "tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("loopback: %v", err)
	}
	_ = conn.Close()
}
