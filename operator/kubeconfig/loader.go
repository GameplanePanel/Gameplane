// Package kubeconfig loads self-contained remote-cluster credentials.
// Keep this policy and its regression cases aligned with api/internal/kubeconfig;
// API and operator are independently built Go modules.
package kubeconfig

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/GameplanePanel/gameplane/netguard"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// RESTConfig parses a remote kubeconfig without allowing credentials from the
// host filesystem or authentication plugins. All entries are checked, including
// entries outside the current context, before client-go builds a REST config.
// A kubeconfig that names its own proxy or a cloud metadata endpoint is
// refused, and the returned config dials through netguard.IsAllowed, so a
// server name that resolves to a link-local or metadata address is refused
// when connecting. Private and loopback addresses stay reachable.
func RESTConfig(data []byte) (*rest.Config, error) {
	// Load only decodes the supplied bytes; unlike ClientConfig, it does not
	// read token files or prepare executable authentication.
	cfg, err := clientcmd.Load(data)
	if err != nil {
		return nil, fmt.Errorf("decode kubeconfig: %w", err)
	}
	if err := validateEmbeddedCredentials(cfg); err != nil {
		return nil, err
	}
	if err := validateDestinations(cfg); err != nil {
		return nil, err
	}
	result, err := clientcmd.NewNonInteractiveClientConfig(*cfg, "", &clientcmd.ConfigOverrides{}, nil).ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("build kubeconfig client: %w", err)
	}
	result.Dial = guardedDial
	// Ignore HTTPS_PROXY and friends from the process environment as well:
	// a proxy would make the guarded dial reach the proxy, not the server.
	result.Proxy = func(*http.Request) (*url.URL, error) { return nil, nil }
	// client-go follows redirects and sets the bearer token again on every
	// hop, so a redirect to plain http is refused before it is sent.
	result.WrapTransport = netguard.HTTPSOnly
	return result, nil
}

// validateDestinations refuses, for every cluster entry, a kubeconfig-chosen
// proxy and a server that is a metadata hostname or a literal address the
// operator policy blocks. Names are checked again, by address, when dialing.
func validateDestinations(cfg *clientcmdapi.Config) error {
	for _, cluster := range cfg.Clusters {
		if cluster == nil {
			continue
		}
		if cluster.ProxyURL != "" {
			return unsupportedField("proxy-url")
		}
		// The embedded token or client key travels to this server, so plain
		// http, and a scheme-less server that client-go may dial without TLS,
		// are refused. An empty server is left to client-go.
		if cluster.Server != "" && netguard.RequireHTTPS(cluster.Server) != nil {
			return errServerNotHTTPS
		}
		u, err := url.Parse(cluster.Server)
		if err != nil {
			// client-go reports a malformed server itself; never echo the value.
			continue
		}
		if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return errServerNotHTTPS
		}
		host := u.Hostname()
		if netguard.HostIsMetadata(host) {
			return netguard.ErrBlockedAddr
		}
		if ip := net.ParseIP(host); ip != nil && !netguard.IsAllowed(ip) {
			return netguard.ErrBlockedAddr
		}
	}
	return nil
}

// guardedDial is the dial hook of every remote-cluster client: it refuses
// metadata hostnames, then checks the resolved address at connect time.
func guardedDial(ctx context.Context, network, address string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("split remote cluster address: %w", err)
	}
	if netguard.HostIsMetadata(host) {
		return nil, netguard.ErrBlockedAddr
	}
	dialer := netguard.Dialer(30*time.Second, netguard.IsAllowed)
	dialer.KeepAlive = 30 * time.Second
	conn, err := dialer.DialContext(ctx, network, address)
	if err != nil {
		return nil, fmt.Errorf("dial remote cluster: %w", err)
	}
	return conn, nil
}

func validateEmbeddedCredentials(cfg *clientcmdapi.Config) error {
	for _, cluster := range cfg.Clusters {
		if cluster != nil && cluster.CertificateAuthority != "" {
			return unsupportedCredential("certificate-authority")
		}
	}
	for _, auth := range cfg.AuthInfos {
		if auth == nil {
			continue
		}
		switch {
		case auth.TokenFile != "":
			return unsupportedCredential("tokenFile")
		case auth.ClientCertificate != "":
			return unsupportedCredential("client-certificate")
		case auth.ClientKey != "":
			return unsupportedCredential("client-key")
		case auth.Exec != nil:
			return unsupportedCredential("exec")
		case auth.AuthProvider != nil:
			return unsupportedCredential("auth-provider")
		}
	}
	return nil
}

// errServerNotHTTPS refuses a cluster server that is not an https URL without
// credentials, query or fragment. It names no value.
var errServerNotHTTPS = errors.New("kubeconfig cluster server must be an https URL without credentials, query or fragment")

func unsupportedField(field string) error {
	return fmt.Errorf("kubeconfig field %s is not supported", field)
}

func unsupportedCredential(field string) error {
	// Do not echo paths, commands, config entry names, or credential values.
	return fmt.Errorf("kubeconfig field %s is not supported; use embedded credentials", field)
}
