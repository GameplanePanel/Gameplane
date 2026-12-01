package kubeconfig

import (
	"errors"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/netguard"
)

// A kubeconfig may not choose its own proxy, in any entry.
func TestRESTConfigRejectsProxyURL(t *testing.T) {
	for _, entry := range []string{"selected", "other"} {
		t.Run(entry, func(t *testing.T) {
			cfg := testConfig()
			cfg.Clusters[entry].ProxyURL = "http://proxy.internal:3128"
			result, err := RESTConfig(configBytes(t, cfg))
			if err == nil || result != nil {
				t.Fatalf("RESTConfig = %v, %v; want proxy-url refused", result, err)
			}
			if !strings.Contains(err.Error(), "proxy-url") || strings.Contains(err.Error(), "proxy.internal") {
				t.Fatalf("error %q must name the field and never echo its value", err)
			}
		})
	}
}

// Metadata and link-local servers are refused when the kubeconfig is read,
// including in an entry outside the current context.
func TestRESTConfigRejectsBlockedServers(t *testing.T) {
	for _, server := range []string{
		"https://169.254.169.254",
		"https://169.254.10.20:6443",
		"https://[fe80::1]:6443",
		"https://metadata.google.internal",
	} {
		for _, entry := range []string{"selected", "other"} {
			t.Run(entry+"/"+server, func(t *testing.T) {
				cfg := testConfig()
				cfg.Clusters[entry].Server = server
				result, err := RESTConfig(configBytes(t, cfg))
				if !errors.Is(err, netguard.ErrBlockedAddr) || result != nil {
					t.Fatalf("RESTConfig = %v, %v; want ErrBlockedAddr", result, err)
				}
			})
		}
	}
}

// Private and loopback servers and insecure-skip-tls-verify stay accepted in
// the Helm install, and every accepted config carries the dial guard.
func TestRESTConfigKeepsPrivateServersAndInstallsDialGuard(t *testing.T) {
	for _, server := range []string{"https://10.0.0.5:6443", "https://192.168.1.10:6443", "https://127.0.0.1:6443", "https://cluster.example:6443"} {
		t.Run(server, func(t *testing.T) {
			cfg := testConfig()
			cfg.Clusters["selected"].Server = server
			cfg.Clusters["selected"].InsecureSkipTLSVerify = true
			result, err := RESTConfig(configBytes(t, cfg))
			if err != nil {
				t.Fatalf("RESTConfig: %v", err)
			}
			if result.Dial == nil {
				t.Fatal("remote config has no dial guard")
			}
		})
	}
}

// The dial guard refuses blocked destinations before any connection is made.
func TestGuardedDialRefusesBlockedDestinations(t *testing.T) {
	for _, address := range []string{"169.254.169.254:443", "metadata.google.internal:443"} {
		t.Run(address, func(t *testing.T) {
			conn, err := guardedDial(t.Context(), "tcp", address)
			if conn != nil {
				_ = conn.Close()
			}
			if !errors.Is(err, netguard.ErrBlockedAddr) {
				t.Fatalf("guardedDial(%s) err = %v, want ErrBlockedAddr", address, err)
			}
		})
	}
}
