package kubeconfig

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/GameplanePanel/gameplane/netguard"
	"k8s.io/client-go/rest"
)

// client-go follows redirects and sends the bearer token again on each hop,
// so a remote server that redirects to plain http must be refused before the
// token goes out in clear. The redirect names "localhost", not a loopback IP
// literal, so the test-binary loopback exception in netguard does not apply,
// while the name still reaches the plain listener if the hop were sent.
func TestRESTConfigRefusesRedirectToHTTP(t *testing.T) {
	var plainHits atomic.Int32
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		plainHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer plain.Close()
	_, port, err := net.SplitHostPort(plain.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://localhost:"+port+"/api", http.StatusFound)
	}))
	defer remote.Close()

	cfg := testConfig()
	cfg.Clusters["selected"].Server = remote.URL
	cfg.Clusters["selected"].InsecureSkipTLSVerify = true
	restCfg, err := RESTConfig(configBytes(t, cfg))
	if err != nil {
		t.Fatalf("RESTConfig: %v", err)
	}
	client, err := rest.HTTPClientFor(restCfg)
	if err != nil {
		t.Fatalf("HTTPClientFor: %v", err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, remote.URL+"/api", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, netguard.ErrNotHTTPS) {
		t.Fatalf("redirect to http: err = %v, want netguard.ErrNotHTTPS", err)
	}
	if n := plainHits.Load(); n != 0 {
		t.Fatalf("plain-http server got %d requests, want 0", n)
	}
}
