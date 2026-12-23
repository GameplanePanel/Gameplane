package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	sessionConsole = "console opened, command answered, closed"
	sessionLogs    = "live log opened, first line read, closed"
	sessionEvents  = "event stream opened, first event read, dropped"
	sessionFiles   = "file list read through the agent"

	sessionTimeout = 30 * time.Second
)

// terminalFrame is the wire format of /console-pty (api/internal/ws/attach.go).
type terminalFrame struct {
	Kind string `json:"kind"`
	Body string `json:"body,omitempty"`
}

// dialWS opens a WebSocket with the session's cookies.
func (s *apiSession) dialWS(ctx context.Context, path string) (*websocket.Conn, error) {
	req, err := s.request(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	conn, resp, err := websocket.Dial(ctx, s.base+path, &websocket.DialOptions{HTTPClient: s.hc, HTTPHeader: req.Header})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", path, err)
	}
	return conn, nil
}

// hangUp ends a connection: politely, or like a laptop that went away.
func hangUp(conn *websocket.Conn, abrupt bool) {
	if abrupt {
		_ = conn.CloseNow()
		return
	}
	_ = conn.Close(websocket.StatusNormalClosure, "")
}

// consoleSession types a command in the terminal and waits for its output.
func (s *apiSession) consoleSession(ctx context.Context, server, namespace string, abrupt bool) error {
	ctx, cancel := context.WithTimeout(ctx, sessionTimeout)
	defer cancel()
	conn, err := s.dialWS(ctx, "/ws/servers/"+server+"/console-pty?namespace="+url.QueryEscape(namespace))
	if err != nil {
		return err
	}
	defer hangUp(conn, abrupt)
	// The terminal echoes what is typed. Only the sum shows that the shell ran it.
	a, b := randInt(1e6), randInt(1e6)
	frame, err := json.Marshal(terminalFrame{Kind: "stdin",
		Body: base64.StdEncoding.EncodeToString(fmt.Appendf(nil, "echo sum-$((%d+%d))\n", a, b))})
	if err != nil {
		return fmt.Errorf("encode command: %w", err)
	}
	if err := conn.Write(ctx, websocket.MessageText, frame); err != nil {
		return fmt.Errorf("write to console: %w", err)
	}
	want := fmt.Sprintf("sum-%d", a+b)
	var seen strings.Builder
	for !strings.Contains(seen.String(), want) {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return fmt.Errorf("read console: %w", err)
		}
		var f terminalFrame
		if err := json.Unmarshal(data, &f); err != nil {
			return fmt.Errorf("decode console frame: %w", err)
		}
		if f.Kind != "stdout" {
			return fmt.Errorf("console sent %s: %s", f.Kind, f.Body)
		}
		out, err := base64.StdEncoding.DecodeString(f.Body)
		if err != nil {
			return fmt.Errorf("decode console output: %w", err)
		}
		seen.Write(out)
	}
	return nil
}

// logSession follows the live log until something arrives.
func (s *apiSession) logSession(ctx context.Context, server, namespace string, abrupt bool) error {
	ctx, cancel := context.WithTimeout(ctx, sessionTimeout)
	defer cancel()
	conn, err := s.dialWS(ctx, "/ws/servers/"+server+"/logs?namespace="+url.QueryEscape(namespace))
	if err != nil {
		return err
	}
	defer hangUp(conn, abrupt)
	_, data, err := conn.Read(ctx)
	if err != nil {
		return fmt.Errorf("read live log: %w", err)
	}
	// The API reports an unreachable agent as a frame, after accepting.
	var f terminalFrame
	if json.Unmarshal(data, &f) == nil && f.Kind == "err" {
		return fmt.Errorf("live log: %s", f.Body)
	}
	return nil
}

// eventSession reads the first bytes of the event stream and drops it.
func (s *apiSession) eventSession(ctx context.Context, namespace string) error {
	ctx, cancel := context.WithTimeout(ctx, sessionTimeout)
	defer cancel()
	req, err := s.request(ctx, http.MethodGet, "/events?namespace="+url.QueryEscape(namespace), nil)
	if err != nil {
		return err
	}
	resp, err := s.hc.Do(req)
	if err != nil {
		return fmt.Errorf("open event stream: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("event stream: status %d", resp.StatusCode)
	}
	if _, err := io.ReadFull(resp.Body, make([]byte, 1)); err != nil {
		return fmt.Errorf("read event stream: %w", err)
	}
	return nil
}

func (s *apiSession) fileSession(ctx context.Context, server, namespace string) error {
	status, body, _, err := s.do(ctx, http.MethodGet,
		"/servers/"+server+"/files/list?path=/&namespace="+url.QueryEscape(namespace), nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("file list: status %d: %s", status, body)
	}
	return nil
}

// SessionStats counts the short connections of one kind.
type SessionStats struct {
	Kind      string `json:"kind"`
	Count     int    `json:"count"`
	Failed    int    `json:"failed"`
	LastError string `json:"lastError,omitempty"`
}

type sessionCounter struct {
	mu    sync.Mutex
	stats map[string]*SessionStats
}

func newSessionCounter() *sessionCounter {
	return &sessionCounter{stats: map[string]*SessionStats{}}
}

func (c *sessionCounter) add(kind string, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := c.stats[kind]
	if st == nil {
		st = &SessionStats{Kind: kind}
		c.stats[kind] = st
	}
	st.Count++
	if err != nil {
		st.Failed++
		st.LastError = firstLine(err)
	}
}

func (c *sessionCounter) list() []SessionStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []SessionStats
	for _, kind := range []string{sessionConsole, sessionLogs, sessionEvents, sessionFiles} {
		if st := c.stats[kind]; st != nil {
			out = append(out, *st)
		}
	}
	return out
}

// startSessions opens and closes short connections to the real servers until
// stop is called. Half of them end without a closing handshake.
func (b *bench) startSessions(ctx context.Context, count *sessionCounter) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	record := func(kind string, err error) {
		// A session cut by the end of the phase says nothing.
		if ctx.Err() == nil {
			count.add(kind, err)
		}
	}
	for i := range b.cfg.realServers {
		server := realServerName(i)
		// One console at a time per server: all of them share its terminal.
		wg.Go(func() {
			for n := 0; pause(ctx, jitter(time.Second)); n++ {
				record(sessionConsole, b.admin.consoleSession(ctx, server, b.cfg.namespace, n%2 == 1))
			}
		})
		wg.Go(func() {
			for n := 0; pause(ctx, jitter(time.Second)); n++ {
				record(sessionLogs, b.admin.logSession(ctx, server, b.cfg.namespace, n%2 == 1))
			}
		})
		wg.Go(func() {
			for pause(ctx, jitter(2*time.Second)) {
				record(sessionEvents, b.admin.eventSession(ctx, b.cfg.namespace))
				record(sessionFiles, b.admin.fileSession(ctx, server, b.cfg.namespace))
			}
		})
	}
	return func() {
		cancel()
		wg.Wait()
	}
}

// pause waits for d and reports whether ctx is still alive.
func pause(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return ctx.Err() == nil
	}
}
