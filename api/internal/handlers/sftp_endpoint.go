package handlers

import (
	"context"
	"crypto"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/crypto/ssh"
	"golang.org/x/net/idna"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/addon"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

// sftpHostKeyDataKey is the Secret key the chart writes the SFTP host key under.
const sftpHostKeyDataKey = "host_key"

func validSFTPHostKeyFingerprint(fp string) bool {
	body, ok := strings.CutPrefix(fp, "SHA256:")
	if !ok || len(body) != base64.RawStdEncoding.EncodedLen(sha256.Size) {
		return false
	}
	digest, err := base64.RawStdEncoding.Strict().DecodeString(body)
	return err == nil && len(digest) == sha256.Size
}

// sftpHostKeyFingerprint returns the OpenSSH SHA256 fingerprint of the public half of a PEM private host key.
func sftpHostKeyFingerprint(pemData []byte) (string, error) {
	raw, err := ssh.ParseRawPrivateKey(pemData)
	if err != nil {
		return "", fmt.Errorf("parse sftp host key: %w", err)
	}
	signer, ok := raw.(crypto.Signer)
	if !ok {
		return "", errors.New("sftp host key has no public half")
	}
	pub, err := ssh.NewPublicKey(signer.Public())
	if err != nil {
		return "", fmt.Errorf("sftp host key public half: %w", err)
	}
	return ssh.FingerprintSHA256(pub), nil
}

// localSFTPFingerprint reads the panel's host key Secret and fingerprints it. A missing Secret, a Secret the
// API may not read (a Forbidden answer means the release Role is missing its resourceNames rule) or an
// unreadable key is logged and reported as "" so the cluster view still loads.
func localSFTPFingerprint(k *kube.Client, ns, secretName string) func(ctx context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		secrets := k.Secrets(ns)
		if secrets == nil {
			return "", nil
		}
		secret, err := secrets.Get(ctx, secretName, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return "", nil
		}
		if apierrors.IsForbidden(err) {
			slog.Warn("sftp: no read access to host key secret, fingerprint not shown", "secret", secretName, "namespace", ns, "err", err)
			return "", nil
		}
		if err != nil {
			return "", fmt.Errorf("read sftp host key secret: %w", err)
		}
		if secret == nil || secret.GetName() != secretName || secret.GetNamespace() != ns || secret.DeletionTimestamp != nil {
			return "", nil
		}
		data := secret.Data[sftpHostKeyDataKey]
		if len(data) == 0 {
			return "", nil
		}
		fp, err := sftpHostKeyFingerprint(data)
		if err != nil {
			slog.Warn("sftp: host key secret unreadable, fingerprint not shown", "secret", secretName, "err", err)
			return "", nil
		}
		return fp, nil
	}
}

// currentSFTPFingerprint fingerprints the host key Secret that m names at the time of each call. Without an
// installed endpoint there is no Secret to read.
func currentSFTPFingerprint(m SFTPClusterMount) func(ctx context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		now := m.current()
		if now.HostKeySecret == "" {
			return "", nil
		}
		return localSFTPFingerprint(now.Kube, now.Namespace, now.HostKeySecret)(ctx)
	}
}

// clusterExists reports whether name is the panel's own cluster or a Cluster registration.
func clusterExists(defaultID string, k *kube.Client) func(ctx context.Context, name string) (bool, error) {
	return func(ctx context.Context, name string) (bool, error) {
		if name == defaultID {
			return true, nil
		}
		registrations := k.Clusters()
		if registrations == nil {
			return false, nil
		}
		registration, err := registrations.Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("get cluster %s: %w", name, err)
		}
		return registration != nil && registration.GetName() == name && registration.GetNamespace() == "" &&
			registration.GetUID() != "" && registration.GetDeletionTimestamp() == nil, nil
	}
}

// validSFTPAddress accepts host, host:port, [v6]:port. The address is shown to users, so it carries no path,
// userinfo or scheme.
func validSFTPAddress(addr string) bool {
	if addr == "" || len(addr) > 255 || strings.ContainsAny(addr, "/\\@?#") ||
		strings.ContainsFunc(addr, func(r rune) bool { return unicode.IsSpace(r) || unicode.In(r, unicode.Cc, unicode.Cf) }) {
		return false
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		if strings.HasPrefix(addr, "[") && strings.HasSuffix(addr, "]") {
			host = addr[1 : len(addr)-1]
		} else if strings.ContainsAny(addr, ":[]") {
			return false
		} else {
			host = addr
		}
	} else {
		n, convErr := strconv.ParseUint(port, 10, 16)
		if convErr != nil || n == 0 {
			return false
		}
	}
	if strings.HasPrefix(addr, "[") {
		ip, err := netip.ParseAddr(host)
		return err == nil && ip.Is6() && ip.Zone() == ""
	}
	// Validate international hostnames without rewriting the display
	// spelling. Permit an absolute name's single trailing root dot.
	ascii, err := idna.Lookup.ToASCII(host)
	name := strings.TrimSuffix(ascii, ".")
	if err != nil || !dnsName(name) {
		return false
	}
	if strings.Trim(name, "0123456789.") == "" {
		// Numeric literals must not be interpreted as shortened, octal
		// or out-of-range addresses by different SSH clients.
		ip, err := netip.ParseAddr(strings.TrimSuffix(host, "."))
		return err == nil && ip.Is4()
	}
	return true
}

// splitSFTPAddress splits a validated host, host:port or [v6]:port address. Without a port, defaultPort applies.
func splitSFTPAddress(addr string, defaultPort int) (string, int) {
	if host, port, err := net.SplitHostPort(addr); err == nil {
		if n, convErr := strconv.Atoi(port); convErr == nil {
			return host, n
		}
	}
	return strings.TrimSuffix(strings.TrimPrefix(addr, "["), "]"), defaultPort
}

// sftpNodePort reads the node port Kubernetes picked for the SFTP Service, 0 when there is none.
func sftpNodePort(ctx context.Context, k *kube.Client, ns, name string) (int, error) {
	if k == nil || k.Typed == nil {
		return 0, errors.New("no access to Kubernetes")
	}
	service, err := k.Typed.CoreV1().Services(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return 0, fmt.Errorf("read service %s: %w", name, err)
	}
	for _, port := range service.Spec.Ports {
		if port.NodePort != 0 {
			return int(port.NodePort), nil
		}
	}
	return 0, fmt.Errorf("service %s has no node port", name)
}

// LocalSFTPEndpointSource is the endpoint source for GET /users/me/sftp (spec 040). It reports the panel's own
// cluster only while the SFTP endpoint is deployed and its public address is configured; otherwise it reports
// no endpoint, which the personal page shows as null.
func LocalSFTPEndpointSource(m SFTPClusterMount, defaultCluster string) SFTPEndpointSource {
	fingerprint := currentSFTPFingerprint(m)
	return func(ctx context.Context, cluster string) (SFTPEndpoint, bool) {
		m := m.current()
		if !m.Enabled || cluster != defaultCluster || m.PublicAddress == "" {
			return SFTPEndpoint{}, false
		}
		// The chart takes the address as it was typed.
		m.PublicAddress = addon.BracketIPv6(m.PublicAddress)
		if !validSFTPAddress(m.PublicAddress) {
			slog.Warn("sftp: invalid publicAddress, endpoint not shown")
			return SFTPEndpoint{}, false
		}
		if m.NodePortService != "" {
			// Without the node port the address would lead nowhere, unless it names a port itself.
			nodePort, err := sftpNodePort(ctx, m.Kube, m.Namespace, m.NodePortService)
			if err != nil {
				slog.Warn("sftp: node port of the endpoint unknown", "service", m.NodePortService, "err", err)
			}
			m.Port = nodePort
		}
		host, port := splitSFTPAddress(m.PublicAddress, m.Port)
		if port < 1 || port > 65535 {
			return SFTPEndpoint{}, false
		}
		fp, err := fingerprint(ctx)
		if err != nil {
			slog.Warn("sftp: host key fingerprint unavailable, endpoint shown without it", "err", err)
			fp = ""
		}
		return SFTPEndpoint{Address: host, Port: port, HostKeyFingerprint: fp}, true
	}
}
