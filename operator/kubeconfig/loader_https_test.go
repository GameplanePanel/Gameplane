package kubeconfig

import (
	"errors"
	"strings"
	"testing"
)

// The embedded token travels to the cluster server, so every entry, the
// unselected one included, must name an https server without credentials,
// query or fragment. The error never echoes the server.
func TestRESTConfigRejectsNonHTTPSServers(t *testing.T) {
	for _, server := range []string{
		"http://cluster.example:6443",
		"http://10.0.0.5:6443",
		"cluster.example:6443",
		"10.0.0.5:6443",
		"ftp://cluster.example",
		"https://private:secret@cluster.example:6443",
		"https://cluster.example:6443?token=private",
		"https://cluster.example:6443#private",
	} {
		for _, entry := range []string{"selected", "other"} {
			t.Run(entry+"/"+server, func(t *testing.T) {
				cfg := testConfig()
				cfg.Clusters[entry].Server = server
				result, err := RESTConfig(configBytes(t, cfg))
				if !errors.Is(err, errServerNotHTTPS) || result != nil {
					t.Fatalf("RESTConfig = %v, %v; want errServerNotHTTPS", result, err)
				}
				for _, secret := range []string{"cluster.example", "10.0.0.5", "private", "secret"} {
					if strings.Contains(err.Error(), secret) {
						t.Fatalf("error %q echoes the server", err)
					}
				}
			})
		}
	}
}

// Credential checks still run first, so a file-based credential is reported
// by field name even when the server is also plain http.
func TestRESTConfigReportsCredentialBeforeScheme(t *testing.T) {
	cfg := testConfig()
	cfg.Clusters["selected"].Server = "http://cluster.example:6443"
	cfg.AuthInfos["selected"].TokenFile = "/private/token"
	_, err := RESTConfig(configBytes(t, cfg))
	if err == nil || !strings.Contains(err.Error(), "tokenFile") {
		t.Fatalf("err = %v, want the tokenFile policy error", err)
	}
}

// https servers keep working, including private addresses and the combined
// install's insecure-skip-tls-verify.
func TestRESTConfigAcceptsHTTPSServers(t *testing.T) {
	for _, server := range []string{"https://cluster.example:6443", "https://10.0.0.5:6443", "https://[fd00::1]:6443"} {
		t.Run(server, func(t *testing.T) {
			cfg := testConfig()
			cfg.Clusters["selected"].Server = server
			cfg.Clusters["selected"].InsecureSkipTLSVerify = true
			result, err := RESTConfig(configBytes(t, cfg))
			if err != nil || result.Host != server {
				t.Fatalf("RESTConfig(%s) = %v, %v", server, result, err)
			}
		})
	}
}
