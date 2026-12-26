package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/portforward"
	"k8s.io/client-go/transport/spdy"

	"github.com/GameplanePanel/gameplane/pki"
	"github.com/GameplanePanel/gameplane/pki/issuer"
)

// monitoringClient holds the certificate the metrics ports ask for. The bench
// issues its own from the CA of the install, once: its clusters are disposable.
type monitoringClient struct {
	namespace string
	mu        sync.Mutex
	material  *pki.Material
}

func (c *cluster) monitoringCertificate(ctx context.Context) (pki.Material, error) {
	c.monitoring.mu.Lock()
	defer c.monitoring.mu.Unlock()
	if c.monitoring.material != nil {
		return *c.monitoring.material, nil
	}
	secret, err := c.kube.CoreV1().Secrets(c.monitoring.namespace).Get(ctx, issuer.CASecret, metav1.GetOptions{})
	if err != nil {
		return pki.Material{}, fmt.Errorf("read the install CA: %w", err)
	}
	ca, err := pki.ParseCA(secret.Data[pki.CAFile], secret.Data[issuer.CAKeyFile])
	if err != nil {
		return pki.Material{}, fmt.Errorf("parse the install CA: %w", err)
	}
	// Longer than any run.
	material, err := ca.Issue(pki.Request{
		Identity: pki.Identity{Role: pki.RoleMonitoring, Namespace: c.monitoring.namespace}, Calls: true, Lifetime: 90 * 24 * time.Hour,
	}, time.Now())
	if err != nil {
		return pki.Material{}, fmt.Errorf("issue a monitoring certificate: %w", err)
	}
	c.monitoring.material = &material
	return material, nil
}

// metricsPod is a metrics port and the part that must answer on it.
type metricsPod struct {
	namespace, name string
	port            int
	serverName      string
	expect          pki.Expect
}

// agentMetrics is the agent of a game server. All agents share the name in
// their certificate; the identity in it says whose agent it is.
func agentMetrics(namespace, server string) metricsPod {
	return metricsPod{
		namespace: namespace, name: server + "-0", port: 9090, serverName: "agent.metrics.gameplane.internal",
		expect: pki.Expect{Role: pki.RoleAgent, Namespace: namespace, Server: server},
	}
}

// metricsPage reads the metrics of one Pod over a port-forward: the API
// server's Pod proxy cannot present a certificate.
func (c *cluster) metricsPage(ctx context.Context, pod metricsPod) ([]byte, error) {
	material, err := c.monitoringCertificate(ctx)
	if err != nil {
		return nil, err
	}
	caller := pki.Client{Source: pki.SourceFunc(func() (pki.Material, error) { return material, nil }), Expect: pod.expect}
	config, err := caller.TLSConfig(pod.serverName)
	if err != nil {
		return nil, fmt.Errorf("use the monitoring certificate: %w", err)
	}
	address, stop, err := c.forward(ctx, pod)
	if err != nil {
		return nil, err
	}
	defer stop()
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: config, DisableKeepAlives: true}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+address+"/metrics", nil)
	if err != nil {
		return nil, fmt.Errorf("build the metrics request: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("read metrics: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("read metrics: status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read metrics: %w", err)
	}
	return data, nil
}

// forward opens a port-forward to the Pod on a free local port. stop ends it.
func (c *cluster) forward(ctx context.Context, pod metricsPod) (address string, stop func(), err error) {
	transport, upgrader, err := spdy.RoundTripperFor(c.rest)
	if err != nil {
		return "", nil, fmt.Errorf("prepare a port-forward: %w", err)
	}
	target := c.kube.CoreV1().RESTClient().Post().Namespace(pod.namespace).Resource("pods").Name(pod.name).SubResource("portforward").URL()
	dialer := spdy.NewDialer(upgrader, &http.Client{Transport: transport}, http.MethodPost, target)
	done, ready := make(chan struct{}), make(chan struct{})
	forwarder, err := portforward.NewOnAddresses(dialer, []string{"127.0.0.1"}, []string{fmt.Sprintf("0:%d", pod.port)}, done, ready, io.Discard, io.Discard)
	if err != nil {
		return "", nil, fmt.Errorf("prepare a port-forward: %w", err)
	}
	ended := make(chan error, 1)
	go func() { ended <- forwarder.ForwardPorts() }()
	stop = sync.OnceFunc(func() { close(done) })
	select {
	case <-ready:
	case err := <-ended:
		return "", nil, fmt.Errorf("port-forward to %s: %w", pod.name, err)
	case <-ctx.Done():
		stop()
		return "", nil, fmt.Errorf("port-forward to %s: %w", pod.name, ctx.Err())
	}
	ports, err := forwarder.GetPorts()
	if err != nil {
		stop()
		return "", nil, fmt.Errorf("port-forward to %s: %w", pod.name, err)
	}
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(int(ports[0].Local))), stop, nil
}
