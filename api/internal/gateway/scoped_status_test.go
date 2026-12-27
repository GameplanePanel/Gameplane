package gateway

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/gatewayprotocol"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func TestGatewayScopedStatusPinsUIDAndForwardsEachImplementation(t *testing.T) {
	h, cert := newFixture(t)
	const query = "metric=tps%3Aone&metric=tick%3Atwo"
	var calls atomic.Int32
	agent := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/targets/original-uid/scoped/status/v1" || r.Method != http.MethodGet ||
			r.URL.RawQuery != query || r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected status request %s %s %v", r.Method, r.URL, r.Header)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer agent.Close()
	h.transport = workerTransport(t, agent)
	for _, tc := range []struct {
		method, uid string
		status      int
	}{
		{"GET", "stale", 404},
		{"POST", "original-uid", 404},
		{"GET", "original-uid", 204},
	} {
		path, err := gatewayprotocol.Path(gatewayprotocol.Target{Cluster: "remote", Namespace: "games", Name: "same-name", UID: tc.uid}, sa.ScopedStatus)
		if err != nil {
			t.Fatal(err)
		}
		req := request(t, cert, tc.method, path+"?"+query)
		req.Header.Set("Authorization", "Bearer private")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.status {
			t.Fatalf("status %d for %s %s: %s", rec.Code, tc.method, path, rec.Body)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("upstream calls: %d", calls.Load())
	}
}
