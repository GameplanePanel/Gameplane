package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/gatewayprotocol"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func TestGatewayReadinessRequiresTargetAndPolicy(t *testing.T) {
	h, cert := newFixture(t)
	policy, err := (sa.FilePolicy{UID: "original-uid", Allow: map[string][]sa.Selector{}}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	const result = `{"uid":"original-uid"}`
	var calls atomic.Int32
	agent := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/targets/original-uid/scoped/files/ready" || r.Method != http.MethodGet ||
			r.Header.Get(sa.FilePolicyHeader) != policy || r.Header.Get("Cookie") != "" {
			t.Errorf("unexpected readiness request %s %v", r.URL, r.Header)
		}
		_, _ = io.WriteString(w, result)
	}))
	defer agent.Close()
	h.transport = workerTransport(t, agent)
	for _, tc := range []struct {
		uid, method     string
		headers, status int
	}{
		{"original-uid", "GET", 0, 400},
		{"original-uid", "GET", 2, 400},
		{"stale-uid", "GET", 1, 404},
		{"original-uid", "POST", 1, 404},
		{"original-uid", "GET", 1, 200},
	} {
		path, err := gatewayprotocol.Path(gatewayprotocol.Target{Cluster: "remote", Namespace: "games", Name: "same-name", UID: tc.uid}, gatewayprotocol.ScopedFilesReady)
		if err != nil {
			t.Fatal(err)
		}
		req := request(t, cert, tc.method, path)
		req.Header.Set("Cookie", "private")
		for range tc.headers {
			req.Header.Add(sa.FilePolicyHeader, policy)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.status || (rec.Body.String() == result) != (tc.status == 200) {
			t.Fatalf("%s %s: status=%d body=%q", tc.method, path, rec.Code, rec.Body)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("upstream calls=%d", calls.Load())
	}
}
