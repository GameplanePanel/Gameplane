package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/GameplanePanel/gameplane/netguard"
)

// An http issuer is refused before any discovery request is made, whether it
// comes from the Helm flags or a dashboard provider.
func TestNewOIDCRefusesHTTPIssuer(t *testing.T) {
	for _, issuer := range []string{"http://idp.example.com", "http://keycloak.auth.svc.cluster.local:8080/realms/x", "idp.example.com"} {
		t.Run(issuer, func(t *testing.T) {
			o, err := NewOIDC(context.Background(), issuer, "client", "secret", "https://app.example.com/cb")
			if !errors.Is(err, errIssuerNotHTTPS) || o != nil {
				t.Fatalf("NewOIDC(%s) = %v, %v; want errIssuerNotHTTPS", issuer, o, err)
			}
		})
	}
}

// A discovery document that names a plain-http authorization or token
// endpoint is refused at construction, so the client secret is never sent
// over http. The fake issuer itself is a loopback httptest server, which the
// netguard test-binary exception allows.
func TestNewOIDCRefusesHTTPEndpointsFromDiscovery(t *testing.T) {
	for _, tc := range []struct{ name, auth, token string }{
		{"token endpoint", "https://idp.example.com/authorize", "http://idp.example.com/token"},
		{"authorization endpoint", "http://idp.example.com/authorize", "https://idp.example.com/token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"issuer":                                srv.URL,
					"authorization_endpoint":                tc.auth,
					"token_endpoint":                        tc.token,
					"jwks_uri":                              "https://idp.example.com/jwks",
					"id_token_signing_alg_values_supported": []string{"RS256"},
					"response_types_supported":              []string{"code"},
					"subject_types_supported":               []string{"public"},
				})
			}))
			defer srv.Close()
			o, err := NewOIDC(context.Background(), srv.URL, "client", "secret", "https://app.example.com/cb")
			if !errors.Is(err, errIssuerNotHTTPS) || o != nil {
				t.Fatalf("NewOIDC = %v, %v; want errIssuerNotHTTPS", o, err)
			}
		})
	}
}

// The shared identity-provider client refuses any http request (key fetches,
// userinfo, redirects) before dialing.
func TestOIDCHTTPClientRefusesHTTP(t *testing.T) {
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://idp.example.com/jwks", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := oidcHTTPClient.Do(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, netguard.ErrNotHTTPS) {
		t.Fatalf("http request: err = %v, want netguard.ErrNotHTTPS", err)
	}
}
