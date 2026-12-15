package ws

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestKeepWebSocketAliveClosesWhenPeerStopsResponding(t *testing.T) {
	done := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		keepWebSocketAlive(conn.CloseRead(r.Context()), conn, 25*time.Millisecond)
	}))
	defer server.Close()
	conn, response, err := websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if response != nil && response.Body != nil {
		_ = response.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.CloseNow() }()
	// The client deliberately never reads or processes the Ping frame.
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("heartbeat did not close the non-responsive connection")
	}
}
