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
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/tools/portforward"
	"k8s.io/client-go/transport/spdy"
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
	"gameplane-telemetry-receiver": {
		8080: {{port: 8443, certificate: "gameplane-pki-api"}},
		8081: {{port: 8444}},
		9090: {{port: 9090, certificate: monitoringSecretName}},
	},
	"gameplane-audit-syslog-bridge": {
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
	if name == monitoringSecretName {
		material, err := e.monitoringCertificate(ctx, ns)
		return material.Cert, material.Key, err
	}
	secret, err := e.K8s.CoreV1().Secrets(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, nil, fmt.Errorf("read %s: %w", name, err)
	}
	return secret.Data["tls.crt"], secret.Data["tls.key"], nil
}

// podPort finds the Pod and its port that a forward to target would use: a
// running Pod, a ready one when there is any.
func (e *Env) podPort(ctx context.Context, ns, target string, port int) (string, int, error) {
	kind, name, _ := strings.Cut(target, "/")
	if kind != "svc" {
		return name, port, nil
	}
	service, err := e.K8s.CoreV1().Services(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return "", 0, fmt.Errorf("read Service %s: %w", name, err)
	}
	pods, err := e.K8s.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: labels.SelectorFromSet(service.Spec.Selector).String()})
	if err != nil {
		return "", 0, fmt.Errorf("list the Pods of Service %s: %w", name, err)
	}
	var chosen *corev1.Pod
	for i := range pods.Items {
		pod := &pods.Items[i]
		if pod.DeletionTimestamp != nil || pod.Status.Phase != corev1.PodRunning {
			continue
		}
		ready := slices.ContainsFunc(pod.Status.Conditions, func(c corev1.PodCondition) bool {
			return c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue
		})
		if ready {
			chosen = pod
			break
		}
		if chosen == nil {
			chosen = pod
		}
	}
	if chosen == nil {
		return "", 0, fmt.Errorf("no running Pod behind Service %s", name)
	}
	for _, p := range service.Spec.Ports {
		if int(p.Port) != port {
			continue
		}
		if p.TargetPort.Type == intstr.Int {
			return chosen.Name, p.TargetPort.IntValue(), nil
		}
		for _, container := range chosen.Spec.Containers {
			for _, named := range container.Ports {
				if named.Name == p.TargetPort.StrVal {
					return chosen.Name, int(named.ContainerPort), nil
				}
			}
		}
	}
	return "", 0, fmt.Errorf("port %d of Service %s leads to no port of Pod %s", port, name, chosen.Name)
}

// dialPart opens a connection to a part. release frees what carries it.
type dialPart func(ctx context.Context) (conn net.Conn, release func(), err error)

// forwardPerConnection gives every connection a port-forward of its own. One
// port-forward ends, with all its connections, as soon as a server resets one
// of them. A Go server does that over TLS when it answers without reading the
// whole request, as after a stalled upload; without TLS it first ends the
// connection in a way the port-forward takes as finished.
func (e *Env) forwardPerConnection(ns, pod string, port int) dialPart {
	return func(ctx context.Context) (net.Conn, func(), error) {
		transport, upgrader, err := spdy.RoundTripperFor(e.Cfg)
		if err != nil {
			return nil, nil, fmt.Errorf("prepare a port-forward: %w", err)
		}
		address := e.K8s.CoreV1().RESTClient().Post().Resource("pods").Namespace(ns).Name(pod).SubResource("portforward").URL()
		stop, ready, ended := make(chan struct{}), make(chan struct{}), make(chan error, 1)
		forwarder, err := portforward.NewOnAddresses(spdy.NewDialer(upgrader, &http.Client{Transport: transport}, http.MethodPost, address),
			[]string{"127.0.0.1"}, []string{fmt.Sprintf("0:%d", port)}, stop, ready, io.Discard, io.Discard)
		if err != nil {
			return nil, nil, fmt.Errorf("prepare a port-forward: %w", err)
		}
		release := sync.OnceFunc(func() { close(stop) })
		go func() { ended <- forwarder.ForwardPorts() }()
		select {
		case <-ready:
		case err := <-ended:
			return nil, nil, fmt.Errorf("forward port %d of Pod %s: %w", port, pod, err)
		case <-ctx.Done():
			release()
			return nil, nil, ctx.Err()
		}
		ports, err := forwarder.GetPorts()
		if err != nil {
			release()
			return nil, nil, fmt.Errorf("read the forwarded port: %w", err)
		}
		conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", fmt.Sprintf("127.0.0.1:%d", ports[0].Local))
		if err != nil {
			release()
			return nil, nil, fmt.Errorf("dial the forwarded port: %w", err)
		}
		return conn, release, nil
	}
}

// tlsRelay lets a test use a plain local address: everything between this
// process and the part is TLS. It stops accepting when done closes, so a test
// sees a lost port-forward as a refused connection, as without the relay.
func tlsRelay(ctx context.Context, dial dialPart, config *tls.Config, done <-chan struct{}) (int, error) {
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
			go relayTLS(ctx, client, dial, config)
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
	dial := func(ctx context.Context) (net.Conn, func(), error) {
		conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(node, strconv.Itoa(int(nodePort))))
		return conn, func() {}, err
	}
	port, err := tlsRelay(context.WithoutCancel(t.Context()), dial, config, done)
	if err != nil {
		t.Fatal(err)
	}
	return &url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}
}

func relayTLS(ctx context.Context, client net.Conn, dial dialPart, config *tls.Config) {
	defer func() { _ = client.Close() }()
	raw, release, err := dial(ctx)
	if err != nil {
		return
	}
	defer release()
	part := tls.Client(raw, config)
	defer func() { _ = part.Close() }()
	handshake, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := part.HandshakeContext(handshake); err != nil {
		return
	}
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
