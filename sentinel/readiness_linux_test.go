package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/sentinel/internal/readiness"
	"k8s.io/apimachinery/pkg/util/wait"
)

func TestReadinessRequiresAllGameListeners(t *testing.T) {
	lc := net.ListenConfig{}
	busy, err := lc.ListenPacket(t.Context(), "udp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = busy.Close() })
	udp := busy.LocalAddr().(*net.UDPAddr).Port
	tcp := freeTCPPort(t)
	address := fmt.Sprintf("@gameplane-ready-test-%d-%d", os.Getpid(), tcp)
	cfg := Config{
		readinessAddress: address,
		MaxConnections:   1,
		UDPWindow:        time.Second,
		Ports: []PortConfig{
			{ContainerPort: tcp, Protocol: "TCP", WakeProtocol: "generic"},
			{ContainerPort: udp, Protocol: "UDP", WakeProtocol: "generic"},
			{ContainerPort: udp, Protocol: "UDP", WakeProtocol: "none"},
		},
	}
	waker := newCountingWaker(nil)
	if err := run(t.Context(), cfg, waker); err == nil || !strings.Contains(err.Error(), "listen udp") {
		t.Fatalf("expected occupied UDP port to prevent startup, got %v", err)
	}
	if err := readiness.Check(t.Context(), address); err == nil {
		t.Fatal("readiness survived a failed UDP bind")
	}
	if err := busy.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- run(ctx, cfg, waker) }()
	if err := wait.PollUntilContextTimeout(t.Context(), 10*time.Millisecond, 5*time.Second, true, func(ctx context.Context) (bool, error) {
		return readiness.Check(ctx, address) == nil, nil
	}); err != nil {
		t.Fatalf("both enabled listeners should be ready: %v", err)
	}
	for range 20 {
		if err := readiness.Check(t.Context(), address); err != nil {
			t.Fatalf("repeat readiness probe: %v", err)
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("sentinel did not stop")
	}
	if err := readiness.Check(t.Context(), address); err == nil || waker.count() != 0 {
		t.Fatalf("stopped sentinel readiness error=%v, wake requests=%d", err, waker.count())
	}
}
