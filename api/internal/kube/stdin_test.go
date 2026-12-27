package kube

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
)

// TestWriteStdinLines_UnreachableErrors covers the attach-failure branch
// deterministically without a cluster: a VALID rest.Config pointing at a dead
// port builds the clientset and the SPDY executor fine, then StreamWithContext
// dials, gets connection-refused, and WriteStdinLines wraps it. This proves
// the error is surfaced (wrapped, not a panic) and — with the drain goroutine
// in play — that a fast transport error still returns promptly.
//
// The clientset MUST be built from a real rest.Config: fake.NewSimpleClientset's
// CoreV1().RESTClient() is nil, so .Post() on it panics before the URL is even
// built. And the CA must be valid PEM / Insecure, else kubernetes.NewForConfig
// itself fails on the TLS material before we reach WriteStdinLines.
func TestWriteStdinLines_UnreachableErrors(t *testing.T) {
	cfg := &rest.Config{
		Host:            "https://127.0.0.1:1", // nothing listens on port 1
		TLSClientConfig: rest.TLSClientConfig{Insecure: true},
	}
	typed, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		t.Fatalf("build clientset: %v", err)
	}
	c := &Client{Typed: typed, Config: cfg}

	output, err := c.WriteStdinLines(t.Context(), "gameplane-games", "alpha-0", "game", []string{"say hi"}, true)
	if err == nil {
		t.Fatal("expected an error attaching to an unreachable apiserver, got nil")
	}
	if output != "" {
		t.Fatal("unreachable attach returned console output")
	}
	if !strings.Contains(err.Error(), "pod gameplane-games/alpha-0") {
		t.Fatalf("err = %q, want it to name the target pod", err.Error())
	}
}

func TestStreamStdinLinesReply(t *testing.T) {
	for _, tc := range []struct {
		name    string
		capture bool
		grace   time.Duration
		want    string
	}{
		{"discard", false, 250 * time.Millisecond, ""},
		{"capture", true, time.Second, "ready\nplayers: 2\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				stream := func(ctx context.Context, opts remotecommand.StreamOptions) error {
					input, err := io.ReadAll(opts.Stdin)
					if err != nil || string(input) != "say hi\nlist\n" || !opts.Tty {
						t.Fatalf("stdin %q, TTY %t, err %v", input, opts.Tty, err)
					}
					if _, err := io.WriteString(opts.Stdout, "ready\n"); err != nil {
						return err
					}
					select {
					case <-time.After(500 * time.Millisecond):
						if _, err := io.WriteString(opts.Stdout, "players: 2\n"); err != nil {
							return err
						}
						<-ctx.Done()
					case <-ctx.Done():
					}
					return ctx.Err()
				}
				start := time.Now()
				got, err := streamStdinLines(t.Context(), "ns", "pod", []string{"say hi", "list"}, tc.capture, stream)
				if err != nil || got != tc.want {
					t.Fatalf("reply %q, err %v, want %q", got, err, tc.want)
				}
				if elapsed := time.Since(start); elapsed != tc.grace {
					t.Fatalf("attach lasted %v, want %v", elapsed, tc.grace)
				}
			})
		})
	}
}

func TestStreamStdinLinesFailureDiscardsReply(t *testing.T) {
	failure := errors.New("attach failed")
	stream := func(_ context.Context, opts remotecommand.StreamOptions) error {
		if _, err := io.Copy(io.Discard, opts.Stdin); err != nil {
			return err
		}
		if _, err := io.WriteString(opts.Stdout, "private console output"); err != nil {
			return err
		}
		return failure
	}
	got, err := streamStdinLines(t.Context(), "ns", "pod", []string{"list"}, true, stream)
	if !errors.Is(err, failure) || got != "" {
		t.Fatalf("failed attach returned %d bytes and error %v", len(got), err)
	}
}

func TestStdinReplyConcurrentBoundedPrefix(t *testing.T) {
	const limit = 64 << 10
	const prefix = "first line\n"
	var reply stdinReply
	if _, err := io.WriteString(&reply, prefix); err != nil {
		t.Fatal(err)
	}
	block := []byte(strings.Repeat("x", 4096))
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			if n, err := reply.Write(block); n != len(block) || err != nil {
				t.Errorf("write reported %d/%d bytes, err %v", n, len(block), err)
			}
			if got := reply.String(); len(got) > limit || !strings.HasPrefix(got, prefix) {
				t.Errorf("invalid snapshot of %d bytes", len(got))
			}
		})
	}
	wg.Wait()
	if got := reply.String(); got != prefix+strings.Repeat("x", limit-len(prefix)) {
		t.Fatalf("incorrect reply prefix of %d bytes, want %d", len(got), limit)
	}
}

// TestNotifyOnEOF verifies the drain signal that lets WriteStdinLines tear
// the attach session down promptly: drained closes exactly once, the first
// time the wrapped reader reports EOF, and the bytes pass through unchanged.
func TestNotifyOnEOF(t *testing.T) {
	drained := make(chan struct{})
	n := &notifyOnEOF{r: strings.NewReader("say hi\n"), drained: drained}

	// Before EOF, drained must stay open.
	buf := make([]byte, 3)
	if _, err := n.Read(buf); err != nil {
		t.Fatalf("first read: %v", err)
	}
	select {
	case <-drained:
		t.Fatal("drained closed before the reader hit EOF")
	default:
	}

	// Drain the rest until EOF; drained must then be closed.
	if _, err := io.ReadAll(n); err != nil {
		t.Fatalf("drain: %v", err)
	}
	select {
	case <-drained:
	default:
		t.Fatal("drained not closed after EOF")
	}

	// A read after EOF must not double-close (that would panic).
	if _, err := n.Read(buf); !errors.Is(err, io.EOF) {
		t.Fatalf("post-EOF read err = %v, want io.EOF", err)
	}
}
