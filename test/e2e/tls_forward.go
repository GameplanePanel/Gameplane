//go:build e2e

package e2e

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// installCA is the ConfigMap with the install's CA certificate.
const installCA = "gameplane-ca-bundle"

// tlsPort is where a part listens since spec 057, for a test that asks for the
// port it had before.
type tlsPort struct {
	port int
	// certificate names the Secret of a part the port lets in. Empty for a
	// port that asks for none.
	certificate string
}

// tlsPorts maps part and old port to the new ones, in order of preference. The
// API has its HTTPS port only while no web front end runs; with one, the
// front end's certificate opens the mTLS port, as in production.
var tlsPorts = map[string]map[int][]tlsPort{
	"gameplane-api": {
		80:   {{port: 443}, {port: 8443, certificate: "gameplane-pki-web"}},
		8000: {{port: 8444}, {port: 8443, certificate: "gameplane-pki-web"}},
	},
	"gameplane-web": {
		80: {{port: 443}},
	},
	"gameplane-telemetry-receiver": {
		8080: {{port: 8443, certificate: "gameplane-pki-api"}},
		8081: {{port: 8444}},
		9090: {{port: 9090, certificate: monitoringCertName}},
	},
	"gameplane-audit-syslog-bridge": {
		8514: {{port: 8515, certificate: "gameplane-pki-api"}},
	},
	// The bridge that TestFeatureAccess_Syslog runs itself.
	"e2e-features-tls-bridge": {
		8514: {{port: 8515, certificate: "gameplane-pki-api"}},
	},
}

// tlsTarget finds the TLS port that took over from remotePort. ok is false
// when the target has none: not a part of Gameplane, or a release from before
// spec 057, which the upgrade tests still install.
func (e *Env) tlsTarget(ctx context.Context, ns, target string, remotePort int) (port int, config *tls.Config, ok bool, err error) {
	kind, name, _ := strings.Cut(target, "/")
	part, open := name, map[int]bool{}
	switch kind {
	case "svc":
		if tlsPorts[name][remotePort] == nil {
			return 0, nil, false, nil
		}
		service, err := e.K8s.CoreV1().Services(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return 0, nil, false, fmt.Errorf("read Service %s: %w", name, err)
		}
		for _, p := range service.Spec.Ports {
			open[int(p.Port)] = true
		}
	case "pod":
		pod, err := e.K8s.CoreV1().Pods(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return 0, nil, false, fmt.Errorf("read Pod %s: %w", name, err)
		}
		part = pod.Labels["app.kubernetes.io/name"]
		for _, container := range pod.Spec.Containers {
			for _, p := range container.Ports {
				open[int(p.ContainerPort)] = true
			}
		}
	}
	for _, candidate := range tlsPorts[part][remotePort] {
		if !open[candidate.port] {
			continue
		}
		config, err := e.partTLS(ctx, ns, part, candidate.certificate)
		return candidate.port, config, err == nil, err
	}
	return 0, nil, false, nil
}

// partTLS verifies a part with the install CA and presents the named
// certificate.
func (e *Env) partTLS(ctx context.Context, ns, part, certificate string) (*tls.Config, error) {
	bundle, err := e.K8s.CoreV1().ConfigMaps(ns).Get(ctx, installCA, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("read the install CA: %w", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM([]byte(bundle.Data["ca.crt"])) {
		return nil, errors.New("gameplane-ca-bundle holds no certificate")
	}
	config := &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots, ServerName: part, NextProtos: []string{"http/1.1"}}
	if certificate == "" {
		return config, nil
	}
	certPEM, keyPEM, err := e.partCertificate(ctx, ns, certificate)
	if err != nil {
		return nil, err
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", certificate, err)
	}
	config.Certificates = []tls.Certificate{pair}
	return config, nil
}

func (e *Env) partCertificate(ctx context.Context, ns, name string) (certPEM, keyPEM []byte, err error) {
	if name == monitoringCertName {
		material, err := e.monitoringCertificate(ctx, ns)
		return material.Cert, material.Key, err
	}
	secret, err := e.K8s.CoreV1().Secrets(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, nil, fmt.Errorf("read %s: %w", name, err)
	}
	return secret.Data["tls.crt"], secret.Data["tls.key"], nil
}

// tlsRelay lets a test use a plain local address: everything between this
// process and the part is TLS. It stops accepting when done closes, so a test
// sees a lost port-forward as a refused connection, as without the relay.
func tlsRelay(ctx context.Context, address string, config *tls.Config, done <-chan struct{}) (int, error) {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("listen for the TLS relay: %w", err)
	}
	local, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		_ = listener.Close()
		return 0, fmt.Errorf("unexpected listener addr type %T", listener.Addr())
	}
	go func() {
		<-done
		_ = listener.Close()
	}()
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			go relayTLS(ctx, client, address, config)
		}
	}()
	return local.Port, nil
}

// apiNodeURL is a plain local address for the API's HTTPS port behind a
// NodePort Service. Unlike a port-forward it outlives the API's Pods. It stays
// open until the test and its cleanups are done.
func (e *Env) apiNodeURL(t *testing.T, ns, node string, nodePort int32) *url.URL {
	t.Helper()
	config, err := e.partTLS(t.Context(), ns, "gameplane-api", "")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	port, err := tlsRelay(context.WithoutCancel(t.Context()), net.JoinHostPort(node, strconv.Itoa(int(nodePort))), config, done)
	if err != nil {
		t.Fatal(err)
	}
	return &url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}
}

func relayTLS(ctx context.Context, client net.Conn, address string, config *tls.Config) {
	defer func() { _ = client.Close() }()
	dialer := tls.Dialer{NetDialer: &net.Dialer{Timeout: 10 * time.Second}, Config: config}
	part, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return
	}
	defer func() { _ = part.Close() }()
	finished := make(chan struct{}, 2)
	pipe := func(to, from net.Conn) {
		_, _ = io.Copy(to, from)
		if half, ok := to.(interface{ CloseWrite() error }); ok {
			_ = half.CloseWrite()
		}
		finished <- struct{}{}
	}
	go pipe(part, client)
	go pipe(client, part)
	<-finished
	<-finished
}

// APIHealthClient asks the API's health port, the plain one the kubelet's
// probes use (spec 057). target is a Pod of the API, or its Deployment. A
// release from before that port existed answers on its main one.
func (e *Env) APIHealthClient(t *testing.T, ns, target string) *APIClient {
	t.Helper()
	kind, name, _ := strings.Cut(target, "/")
	var containers []corev1.Container
	switch kind {
	case "pod":
		pod, err := e.K8s.CoreV1().Pods(ns).Get(t.Context(), name, metav1.GetOptions{})
		if err != nil {
			t.Fatalf("read Pod %s: %v", name, err)
		}
		containers = pod.Spec.Containers
	case "deploy":
		deployment, err := e.K8s.AppsV1().Deployments(ns).Get(t.Context(), name, metav1.GetOptions{})
		if err != nil {
			t.Fatalf("read Deployment %s: %v", name, err)
		}
		containers = deployment.Spec.Template.Spec.Containers
	default:
		t.Fatalf("health port of %q: want pod/<name> or deploy/<name>", target)
	}
	port := 8000
	for _, container := range containers {
		for _, p := range container.Ports {
			if p.Name == "health" {
				port = int(p.ContainerPort)
			}
		}
	}
	local, stop := e.PortForward(t, ns, target, port)
	t.Cleanup(stop)
	return &APIClient{BaseURL: fmt.Sprintf("http://127.0.0.1:%d", local), HTTP: &http.Client{Timeout: 5 * time.Second}}
}
