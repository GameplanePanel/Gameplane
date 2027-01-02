package pki

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"
)

// The ports of the parts that belong to one game server.
const (
	AgentPort         = "8090"
	CapturePort       = "9091"
	ArchiveWorkerPort = "9443"
)

// perServerDomain ends the name of every per-server part a caller dials.
const perServerDomain = ".svc.cluster.local"

// ServerCaller is a part that calls the agents, capture sidecars and archive
// workers of any game server. Whom it expects follows from the address it
// dials, so one transport serves all servers and a connection is only ever
// reused for the server it was opened to.
type ServerCaller struct {
	Source Source
	// Legacy is the old client certificate, for servers that were not moved
	// to the install CA yet. See Client.
	Legacy Source
}

// serverDialTimeout is shorter than for other links: the Service of a part
// that just started may drop the first attempts, and callers try again.
const serverDialTimeout = 5 * time.Second

// Transport returns an HTTP transport for requests to per-server parts. It
// speaks HTTP/1.1 only, so that it also carries WebSockets.
func (c ServerCaller) Transport() *http.Transport {
	return &http.Transport{
		DialTLSContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			expect, err := ExpectAt(address)
			if err != nil {
				return nil, err
			}
			client := Client{Source: c.Source, Legacy: c.Legacy, Expect: expect, DialTimeout: serverDialTimeout}
			return client.DialTLS(ctx, network, address)
		},
		IdleConnTimeout:       90 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
}

// ExpectAt returns the part that serves a per-server address, such as
// "arena-agent.games.svc.cluster.local:8090".
func ExpectAt(address string) (Expect, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return Expect{}, fmt.Errorf("address of a server part: %w", err)
	}
	service, namespace, ok := strings.Cut(strings.TrimSuffix(host, perServerDomain), ".")
	if !ok || !strings.HasSuffix(host, perServerDomain) || strings.Contains(namespace, ".") {
		return Expect{}, fmt.Errorf("%s is not the address of a server part", address)
	}
	expect := Expect{Namespace: namespace}
	named := true
	switch port {
	case AgentPort:
		expect.Role = RoleAgent
		expect.Server, named = strings.CutSuffix(service, "-agent")
	case CapturePort:
		expect.Role = RoleCapture
		expect.Server, named = strings.CutSuffix(service, "-agent")
	case ArchiveWorkerPort:
		// A worker serves one transfer and carries the name of its Service.
		expect.Role, expect.Server = RoleArchiveWorker, service
	default:
		named = false
	}
	if !named || expect.Server == "" || namespace == "" {
		return Expect{}, fmt.Errorf("%s is not the address of a server part", address)
	}
	return expect, nil
}
