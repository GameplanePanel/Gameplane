package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/gatewayprotocol"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func TestGatewayRejectsAmbiguousUpgradesBeforeDial(t *testing.T) {
	h, cert := newFixture(t)
	h.transport = func(TLSFiles) (*http.Transport, error) {
		t.Error("invalid headers reached the agent")
		return nil, io.ErrUnexpectedEOF
	}
	target := gatewayprotocol.Target{Cluster: "remote", Namespace: "games", Name: "same-name", UID: "original-uid"}
	path := func(op string) string {
		p, err := gatewayprotocol.Path(target, op)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	capture, err := gatewayprotocol.CapturePath(gatewayCaptureFixture(t, h, target.UID, "Completed", time.Second))
	if err != nil {
		t.Fatal(err)
	}
	export := backupExportPathFor(t, backupExportFixture(t, h, "Ready", "exp-svc", target.Name))
	restore := restoreUploadPathFor(t, restoreUploadFixture(t, h, "Receiving", "rs-svc", target.Name, true))
	rejected := func(url string, headers http.Header) {
		t.Helper()
		req := request(t, cert, http.MethodGet, url)
		req.Header = headers.Clone()
		if url == restore {
			req.Method = http.MethodPut
			req.ContentLength = int64(len(restoreUploadBody))
			req.Body = io.NopCloser(strings.NewReader(restoreUploadBody))
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusBadRequest {
			t.Fatalf("%s returned %d for malformed headers", url, rec.Code)
		}
	}
	for _, url := range []string{"/v1/capabilities", capture, restore, export, path("/logs/history"), path("/files/download")} {
		rejected(url, http.Header{"Upgrade": {""}})
		rejected(url, http.Header{"Upgrade": {"", "websocket"}, "Connection": {"Upgrade"}})
		rejected(url, http.Header{"Connection": {"keep-alive", "uPgRaDe"}})
	}
	for _, op := range []string{"/logs/tail", "/logs/live", "/console"} {
		rejected(path(op), http.Header{"Upgrade": {"websocket"}})
		rejected(path(op), http.Header{"Upgrade": {"websocket", ""}, "Connection": {"Upgrade"}})
		rejected(path(op), http.Header{"Upgrade": {"websocket"}, "Connection": {"Upgrade, Upgrade"}})
	}
	for _, values := range [][]string{nil, {""}, {"one", "two"}} {
		headers := make(http.Header)
		for _, value := range values {
			headers.Add(sa.FilePolicyHeader, value)
		}
		rejected(path("/scoped/files/read"), headers)
	}
}

func TestGatewayRefusesUnexpectedWorkerUpgrade(t *testing.T) {
	h, cert := newFixture(t)
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Connection", "Upgrade")
		w.Header().Set("Upgrade", "websocket")
		w.WriteHeader(http.StatusSwitchingProtocols)
	}))
	defer upstream.Close()
	h.transport = workerTransport(t, upstream)
	target := backupExportFixture(t, h, "Ready", "exp-svc", "same-name")
	req := request(t, cert, http.MethodGet, backupExportPathFor(t, target))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("unexpected worker upgrade returned %d", rec.Code)
	}
}
