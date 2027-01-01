package rcon

import "testing"

// A base URL that does not parse is an error of the request builder of every
// console, not a request to a wrong address.
func TestBuildRequestRejectsBadBaseURL(t *testing.T) {
	for _, adapter := range []RESTAdapter{&TxAdminAdapter{}, &FarmingSimulatorAdapter{}, &DefaultRESTAdapter{}} {
		t.Run(adapter.Name(), func(t *testing.T) {
			req, err := adapter.BuildRequest(t.Context(), "http://bad host", "status", "secret")
			if err == nil {
				t.Fatalf("BuildRequest = %v, want an error", req.URL)
			}
		})
	}
}
