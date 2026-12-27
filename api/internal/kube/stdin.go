package kube

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/remotecommand"
)

// stdinAttachTimeout is the BACKSTOP for one WriteStdinLines call — it only
// bites when the attach negotiation hangs. The normal case ends much sooner:
// see the drain path below. Unlike the operator's stop-attach (whose command
// exits the game and closes the stream), a quick-action command like "say" or
// "save" does NOT terminate the game, so the attach session never EOF-closes
// on its own. Waiting this whole timeout on every action would delay the
// response ~10s and read as a hang.
const stdinAttachTimeout = 10 * time.Second

// stdinFlushGrace is how long we let the SPDY stream flush after remotecommand
// has consumed all our stdin bytes, before we tear the session down. The bytes
// are handed to the stream synchronously; this covers the wire hop to the
// kubelet. Kept short so a stdin action's response is near-instant (the spec's
// "reports sent"), not paced by stdinAttachTimeout.
const stdinFlushGrace = 250 * time.Millisecond

// A game may take several ticks to print a reply after the command drains.
const stdinReplyGrace = time.Second

// remotecommand can keep copying stdout after StreamWithContext returns on
// cancellation. Snapshot the prefix under the same lock and drain any excess.
type stdinReply struct {
	mu   sync.Mutex
	data [64 << 10]byte
	n    int
}

func (r *stdinReply) Write(p []byte) (int, error) {
	r.mu.Lock()
	r.n += copy(r.data[r.n:], p)
	r.mu.Unlock()
	return len(p), nil
}

func (r *stdinReply) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return string(r.data[:r.n])
}

// WriteStdinLines sends newline-terminated commands via pods/attach. The TTY
// also streams unrelated live console output. Callers must authorize full
// console access before requesting capture. Otherwise all output is discarded.
func (c *Client) WriteStdinLines(ctx context.Context, ns, pod, container string, lines []string, capture bool) (string, error) {
	url := c.Typed.CoreV1().RESTClient().Post().
		Resource("pods").
		Name(pod).
		Namespace(ns).
		SubResource("attach").
		VersionedParams(&corev1.PodAttachOptions{
			Container: container,
			Stdin:     true,
			Stdout:    true,
			Stderr:    false, // merged with stdout under TTY
			TTY:       true,
		}, scheme.ParameterCodec).
		URL()

	exec, err := c.NewSPDYExecutor("POST", url)
	if err != nil {
		return "", fmt.Errorf("build stdin attach executor for pod %s/%s: %w", ns, pod, err)
	}
	return streamStdinLines(ctx, ns, pod, lines, capture, exec.StreamWithContext)
}

func streamStdinLines(ctx context.Context, ns, pod string, lines []string, capture bool, stream func(context.Context, remotecommand.StreamOptions) error) (string, error) {
	var buf bytes.Buffer
	for _, line := range lines {
		buf.WriteString(line)
		buf.WriteString("\n")
	}

	// stdinAttachTimeout is only the backstop for a hung negotiation. The
	// normal case ends via the drain path: notifyOnEOF closes drained once
	// remotecommand has read every byte, and the goroutine then grants a short
	// flush grace and cancels — attach never EOF-closes for a command that
	// doesn't terminate the game, so we can't wait for the remote to end it.
	streamCtx, cancel := context.WithTimeout(ctx, stdinAttachTimeout)
	defer cancel()

	drained := make(chan struct{})
	stdin := &notifyOnEOF{r: &buf, drained: drained}
	stdout := io.Discard
	grace := stdinFlushGrace
	var reply *stdinReply
	if capture {
		// client-go closes remote stdin when the copy hits EOF. A TTY
		// can detach at that point, before the game prints its reply.
		// Signal the drain immediately but keep stdin open until the
		// reply window closes or the request ends.
		stdin.release = streamCtx.Done()
		reply = &stdinReply{}
		stdout = reply
		grace = stdinReplyGrace
	}

	go func() {
		select {
		case <-drained:
			t := time.NewTimer(grace)
			defer t.Stop()
			select {
			case <-t.C:
			case <-streamCtx.Done():
			}
			cancel()
		case <-streamCtx.Done():
		}
	}()

	err := stream(streamCtx, remotecommand.StreamOptions{
		Stdin:  stdin,
		Stdout: stdout,
		Tty:    true,
	})
	if err := stdinResult(drained, err, ns, pod); err != nil || reply == nil {
		return "", err
	}
	// The reply timer cancels only streamCtx. If the caller also
	// cancelled the request, discard any partial output.
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("capture reply from pod %s/%s: %w", ns, pod, err)
	}
	return reply.String(), nil
}

// stdinResult maps the stream outcome to WriteStdinLines' result. A context
// cancel/deadline is the deliberate success path only once the stdin buffer
// has been fully drained; otherwise the attach ended (timeout, cancelled
// request) before anything was written and must not be reported as sent.
func stdinResult(drained <-chan struct{}, err error, ns, pod string) error {
	select {
	case <-drained:
		if err != nil && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
			return fmt.Errorf("write stdin to pod %s/%s: %w", ns, pod, err)
		}
		return nil
	default:
		if err == nil {
			err = errors.New("attach ended before stdin was written")
		}
		return fmt.Errorf("write stdin to pod %s/%s: %w", ns, pod, err)
	}
}

// notifyOnEOF signals that the command bytes have been consumed once.
// A reply capture can hold the final EOF until release. A stream error
// also releases the reader through streamStdinLines' deferred cancel.
type notifyOnEOF struct {
	r       io.Reader
	drained chan struct{}
	release <-chan struct{}
	done    bool
}

func (n *notifyOnEOF) Read(p []byte) (int, error) {
	nr, err := n.r.Read(p)
	if errors.Is(err, io.EOF) && !n.done {
		n.done = true
		close(n.drained)
		if n.release != nil {
			<-n.release
		}
	}
	return nr, err
}
