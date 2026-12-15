package handlers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/gatewayprotocol"
)

// captureFileResponse is the sidecar's answer to a capture file download.
func captureFileResponse(body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Length": {fmt.Sprint(len(body))}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestGetCaptureFileRetriesRefusedDial(t *testing.T) {
	calls := 0
	var got *http.Request
	h := &captureHandler{tlsClient: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
		}
		got = req
		return captureFileResponse("pcap"), nil
	})}}

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/servers/mc:capture-file?id=cap-1", nil)
	req.Header.Set("Range", "bytes=0-3")
	req.Header.Set("Cookie", "session=secret")
	req.Header.Set("Authorization", "Bearer secret")

	resp, err := h.getCaptureFile(req, "https://mc-agent.games.svc.cluster.local:9091/v1/targets/server-uid/captures/cap-1/uids/capture-uid/file")
	if err != nil {
		t.Fatalf("getCaptureFile: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if calls != 2 {
		t.Fatalf("calls = %d, want 2 (one refused dial, one retry)", calls)
	}
	if got.Method != http.MethodGet || got.URL.Path != "/v1/targets/server-uid/captures/cap-1/uids/capture-uid/file" {
		t.Fatalf("upstream request lost selected UID pair: %s %s", got.Method, got.URL.Path)
	}
	if got.Header.Get("Range") != "bytes=0-3" {
		t.Fatalf("Range = %q, want it forwarded", got.Header.Get("Range"))
	}
	if got.Header.Get("Cookie") != "" || got.Header.Get("Authorization") != "" {
		t.Fatalf("caller credentials were forwarded: %v", got.Header)
	}
}

func TestWriteCaptureFetchError(t *testing.T) {
	h := &captureHandler{tlsClient: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("request sent for a target that cannot be built")
		return nil, nil
	})}}
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/servers/mc:capture-file?id=cap-1", nil)
	resp, buildErr := h.getCaptureFile(req, "https://bad host/")
	if resp != nil {
		_ = resp.Body.Close()
	}
	if buildErr == nil {
		t.Fatal("getCaptureFile built a request for an invalid target")
	}

	tests := []struct {
		name string
		err  error
		want int
	}{
		{"request could not be built", buildErr, http.StatusInternalServerError},
		{"connection refused", &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}, http.StatusBadGateway},
		{"dial timed out", &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ETIMEDOUT}, http.StatusGatewayTimeout},
		{"other transport error", errors.New("tls: bad certificate"), http.StatusBadGateway},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rr := httptest.NewRecorder()
			got := writeCaptureFetchError(rr, req, tc.err)
			if got != tc.want || rr.Code != tc.want {
				t.Fatalf("returned %d and wrote %d, want %d", got, rr.Code, tc.want)
			}
		})
	}
}

func TestProxyFileDownloadStreamsSidecarFile(t *testing.T) {
	var gotURL string
	h := &captureHandler{tlsClient: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		gotURL = req.URL.String()
		return captureFileResponse("pcap-bytes"), nil
	})}}
	host, ok := newValidatedHost("mc", "games")
	if !ok {
		t.Fatal("newValidatedHost rejected valid names")
	}

	rr := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/servers/mc:capture-file?id=cap-1", nil)
	target := gatewayprotocol.CaptureTarget{Target: gatewayprotocol.Target{Cluster: "local", Name: "mc", Namespace: "games", UID: "server-uid"}, Capture: "cap-1", CaptureUID: "capture-uid"}
	status := h.proxyFileDownload(rr, req, host, target)

	if status != http.StatusOK || rr.Code != http.StatusOK {
		t.Fatalf("returned %d and wrote %d, want 200", status, rr.Code)
	}
	if want := "https://mc-agent.games.svc.cluster.local:9091/v1/targets/server-uid/captures/cap-1/uids/capture-uid/file"; gotURL != want {
		t.Fatalf("upstream URL = %q, want %q", gotURL, want)
	}
	if rr.Body.String() != "pcap-bytes" {
		t.Fatalf("body = %q, want the sidecar's file", rr.Body.String())
	}
}
