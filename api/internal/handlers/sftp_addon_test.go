package handlers

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/addon"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// fakeSFTPAddon stands in for the add-on's presence record.
type fakeSFTPAddon struct {
	rec       addon.SFTPRecord
	installed bool
}

func (f *fakeSFTPAddon) record() (addon.SFTPRecord, bool) { return f.rec, f.installed }

func sftpTokenSecret(name, token string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "gameplane-system"},
		Data:       map[string][]byte{sftpTokenDataKey: []byte(token)},
	}
}

// The endpoint follows the record while the API runs: it appears, changes its address and goes.
func TestSFTPAddon_EndpointFollowsRecord(t *testing.T) {
	pemData, fp := hostKeyTestPEM(t)
	k, _ := hostKeyTestClient(hostKeyTestSecretObj("gameplane-system", pemData))
	sftp := &fakeSFTPAddon{}
	m := SFTPClusterMount{Kube: k, Namespace: "gameplane-system", Record: sftp.record}
	source := LocalSFTPEndpointSource(m, scope.DefaultCluster)
	fingerprint := currentSFTPFingerprint(m)

	if ep, ok := source(t.Context(), scope.DefaultCluster); ok {
		t.Fatalf("endpoint without the add-on = %+v", ep)
	}
	if got, err := fingerprint(t.Context()); err != nil || got != "" {
		t.Fatalf("fingerprint without the add-on = %q, %v", got, err)
	}

	sftp.installed = true
	sftp.rec = addon.SFTPRecord{PublicAddress: "files.example.com", Port: 2222, HostKeySecret: hostKeyTestSecret, Local: true}
	want := SFTPEndpoint{Address: "files.example.com", Port: 2222, HostKeyFingerprint: fp}
	if ep, ok := source(t.Context(), scope.DefaultCluster); !ok || ep != want {
		t.Fatalf("endpoint with the add-on = %+v, %v; want %+v", ep, ok, want)
	}

	sftp.rec.PublicAddress = "sftp.example.org:30222"
	want = SFTPEndpoint{Address: "sftp.example.org", Port: 30222, HostKeyFingerprint: fp}
	if ep, ok := source(t.Context(), scope.DefaultCluster); !ok || ep != want {
		t.Fatalf("endpoint after an address change = %+v, %v; want %+v", ep, ok, want)
	}
	if got := m.current().PublicAddress; got != "sftp.example.org:30222" {
		t.Fatalf("address on the cluster card = %q", got)
	}

	// An endpoint that logs in to another panel is not this panel's own.
	sftp.rec.Local = false
	if ep, ok := source(t.Context(), scope.DefaultCluster); ok {
		t.Fatalf("endpoint of another panel shown as this one's: %+v", ep)
	}

	sftp.rec.Local = true
	sftp.installed = false
	if ep, ok := source(t.Context(), scope.DefaultCluster); ok {
		t.Fatalf("endpoint after uninstall = %+v", ep)
	}
}

// A node port that Kubernetes picked is what users connect to, not the port inside the cluster.
func TestSFTPAddon_EndpointNodePort(t *testing.T) {
	k, cs := hostKeyTestClient()
	sftp := &fakeSFTPAddon{installed: true, rec: addon.SFTPRecord{PublicAddress: "files.example.com", Port: 2222, Local: true, NodePortService: "gameplane-sftp"}}
	source := LocalSFTPEndpointSource(SFTPClusterMount{Kube: k, Namespace: "gameplane-system", Record: sftp.record}, scope.DefaultCluster)
	if ep, ok := source(t.Context(), scope.DefaultCluster); ok {
		t.Fatalf("endpoint without its node port = %+v", ep)
	}
	if _, err := cs.CoreV1().Services("gameplane-system").Create(t.Context(), &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "gameplane-sftp", Namespace: "gameplane-system"},
		Spec:       corev1.ServiceSpec{Ports: []corev1.ServicePort{{Name: "ssh", Port: 2222, NodePort: 31022}}},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if ep, ok := source(t.Context(), scope.DefaultCluster); !ok || ep.Port != 31022 {
		t.Fatalf("endpoint = %+v, %v; want port 31022", ep, ok)
	}
	// The chart takes a bare IPv6 address, which is shown like a bracketed one.
	sftp.rec.PublicAddress = "2001:db8::1"
	if ep, ok := source(t.Context(), scope.DefaultCluster); !ok || ep.Address != "2001:db8::1" || ep.Port != 31022 {
		t.Fatalf("endpoint = %+v, %v; want 2001:db8::1 and port 31022", ep, ok)
	}
	// A port in the address wins: a router can forward another one.
	sftp.rec.PublicAddress = "files.example.com:22"
	if ep, ok := source(t.Context(), scope.DefaultCluster); !ok || ep.Port != 22 {
		t.Fatalf("endpoint = %+v, %v; want port 22", ep, ok)
	}
}

func TestSFTPAddon_TokenFollowsRecord(t *testing.T) {
	k, cs := hostKeyTestClient(sftpTokenSecret("own-token", "first"))
	sftp := &fakeSFTPAddon{}
	var seeded []string
	var logs bytes.Buffer
	f := &SFTPTokenFollower{
		Record: sftp.record, Kube: k, Namespace: "gameplane-system", Logger: slog.New(slog.NewTextHandler(&logs, nil)),
		Seed: func(_ context.Context, raw string) error { seeded = append(seeded, raw); return nil },
	}
	check := func(step string, want ...string) {
		t.Helper()
		f.Sync(t.Context())
		if !slices.Equal(seeded, want) {
			t.Fatalf("%s: registered %q, want %q", step, seeded, want)
		}
	}

	check("no add-on")
	sftp.installed = true
	sftp.rec = addon.SFTPRecord{ServiceTokenSecret: "own-token"}
	check("endpoint of another panel")
	sftp.rec.Local = true
	check("installed", "first")
	check("unchanged", "first")

	if _, err := cs.CoreV1().Secrets("gameplane-system").Update(t.Context(), sftpTokenSecret("own-token", "second"), metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	check("replaced token", "first", "second")

	sftp.installed = false
	check("uninstalled", "first", "second")
	sftp.installed = true
	check("installed again", "first", "second", "second")
	if logs.Len() != 0 {
		t.Fatalf("unexpected log: %s", logs.String())
	}
}

// A failure is retried at every read and logged once, without the token.
func TestSFTPAddon_TokenFailures(t *testing.T) {
	k, cs := hostKeyTestClient()
	sftp := &fakeSFTPAddon{installed: true, rec: addon.SFTPRecord{Local: true, ServiceTokenSecret: "own-token"}}
	var logs bytes.Buffer
	fail := true
	calls := 0
	f := &SFTPTokenFollower{
		Record: sftp.record, Kube: k, Namespace: "gameplane-system", Logger: slog.New(slog.NewTextHandler(&logs, nil)),
		Seed: func(context.Context, string) error {
			calls++
			if fail {
				return errors.New("database is down")
			}
			return nil
		},
	}
	f.Sync(t.Context())
	f.Sync(t.Context())
	if got := strings.Count(logs.String(), "own-token"); calls != 0 || strings.Count(logs.String(), "level=ERROR") != 1 || got == 0 {
		t.Fatalf("missing Secret: %d calls, log %q", calls, logs.String())
	}

	logs.Reset()
	if _, err := cs.CoreV1().Secrets("gameplane-system").Create(t.Context(), sftpTokenSecret("own-token", ""), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	f.Sync(t.Context())
	if calls != 0 || !strings.Contains(logs.String(), "has no") {
		t.Fatalf("empty token: %d calls, log %q", calls, logs.String())
	}

	logs.Reset()
	if _, err := cs.CoreV1().Secrets("gameplane-system").Update(t.Context(), sftpTokenSecret("own-token", "raw-token"), metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	f.Sync(t.Context())
	fail = false
	f.Sync(t.Context())
	f.Sync(t.Context())
	if calls != 2 || !strings.Contains(logs.String(), "database is down") || strings.Contains(logs.String(), "raw-token") {
		t.Fatalf("failed registration: %d calls, log %q", calls, logs.String())
	}
}

// Installing the add-on registers its token without waiting for the next read.
func TestSFTPAddon_TokenRunFollowsChanges(t *testing.T) {
	k, _ := hostKeyTestClient(sftpTokenSecret("own-token", "first"))
	records := make(chan addon.SFTPRecord, 1)
	changed := make(chan struct{}, 1)
	seeded := make(chan string, 1)
	var rec addon.SFTPRecord
	f := &SFTPTokenFollower{
		Record: func() (addon.SFTPRecord, bool) {
			select {
			case rec = <-records:
			default:
			}
			return rec, rec.Local
		},
		Changed: changed, Kube: k, Namespace: "gameplane-system", Logger: slog.New(slog.DiscardHandler),
		Seed: func(_ context.Context, raw string) error { seeded <- raw; return nil },
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); f.Run(ctx) }()

	records <- addon.SFTPRecord{Local: true, ServiceTokenSecret: "own-token"}
	changed <- struct{}{}
	select {
	case got := <-seeded:
		if got != "first" {
			t.Errorf("registered %q, want first", got)
		}
	case <-time.After(10 * time.Second):
		t.Error("token not registered after the add-on appeared")
	}
	cancel()
	<-done
}
