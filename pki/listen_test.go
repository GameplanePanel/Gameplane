package pki

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

// connected returns both ends of a connection accepted by an orderly listener.
func connected(t *testing.T) (server, client net.Conn) {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	client, err = (&net.Dialer{}).DialContext(t.Context(), "tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	if err := client.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	server, err = orderlyListener{listener}.Accept()
	if err != nil {
		t.Fatal(err)
	}
	return server, client
}

func TestCloseDoesNotResetACallerThatStillSends(t *testing.T) {
	server, client := connected(t)
	if _, err := client.Write(make([]byte, 64<<10)); err != nil {
		t.Fatal(err)
	}
	if err := server.Close(); err != nil {
		t.Fatal(err)
	}
	// A reset instead of a normal end shows up here as an error.
	if _, err := io.Copy(io.Discard, client); err != nil {
		t.Fatalf("read after the server closed: %v", err)
	}
	if _, err := client.Write([]byte("goodbye")); err != nil {
		t.Fatalf("write after the server closed: %v", err)
	}
	if _, err := client.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("the late write was answered with %v, want the end of the stream", err)
	}
}

func TestCloseEndsReadsAndWrites(t *testing.T) {
	server, _ := connected(t)
	pending := make(chan error, 1)
	go func() {
		_, err := server.Read(make([]byte, 1))
		pending <- err
	}()
	if err := server.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-pending:
		if !errors.Is(err, net.ErrClosed) {
			t.Errorf("pending read ended with %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a pending read outlived Close")
	}
	if _, err := server.Read(make([]byte, 1)); !errors.Is(err, net.ErrClosed) {
		t.Errorf("read after Close: %v", err)
	}
	if _, err := server.Write([]byte("x")); !errors.Is(err, net.ErrClosed) {
		t.Errorf("write after Close: %v", err)
	}
	if err := server.Close(); !errors.Is(err, net.ErrClosed) {
		t.Errorf("second Close: %v", err)
	}
}

func TestListenAndServeTLS(t *testing.T) {
	ca := newCA(t)
	config, err := Server{
		Source: fixed(issue(t, ca, apiRequest())), Allowed: []Role{RoleWeb},
	}.TLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	address := make(chan string, 1)
	server := &http.Server{
		Addr: "127.0.0.1:0", TLSConfig: config, ReadHeaderTimeout: 10 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "served") }),
		BaseContext: func(l net.Listener) context.Context {
			address <- l.Addr().String()
			return context.Background()
		},
	}
	done := make(chan error, 1)
	go func() { done <- ListenAndServeTLS(t.Context(), server) }()
	_, port, err := net.SplitHostPort(<-address)
	if err != nil {
		t.Fatal(err)
	}
	client := Client{Source: fixed(issue(t, ca, caller(RoleWeb))), Expect: Expect{Role: RoleAPI}}
	body, err := get(t, client, net.JoinHostPort("localhost", port))
	if err != nil || body != "served" {
		t.Errorf("got %q, %v", body, err)
	}
	if err := server.Close(); err != nil {
		t.Error(err)
	}
	if err := <-done; !errors.Is(err, http.ErrServerClosed) {
		t.Errorf("ended with %v", err)
	}
}

func TestListenAndServeTLSReportsATakenAddress(t *testing.T) {
	taken, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = taken.Close() }()
	if err := ListenAndServeTLS(t.Context(), &http.Server{Addr: taken.Addr().String(), ReadHeaderTimeout: time.Second}); err == nil {
		t.Fatal("listened on an address in use")
	}
}
