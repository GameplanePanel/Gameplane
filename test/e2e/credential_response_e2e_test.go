//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// Even a request expected to fail might return a live credential. Never
// include the response, authorization headers or a parsed secret in CI logs.
func credentialRequest(t *testing.T, client *APIClient, method, path string, input any, want int) []byte {
	t.Helper()
	resp, raw, err := client.DoContext(t.Context(), method, path, input)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != want {
		t.Fatalf("%s %s: status %d, want %d", method, path, resp.StatusCode, want)
	}
	if method == http.MethodPost && (want == http.StatusOK || want == http.StatusCreated) {
		requireNoStore(t, resp)
	}
	return raw
}

func requireNoStore(t *testing.T, resp *http.Response) {
	t.Helper()
	for _, value := range resp.Header.Values("Cache-Control") {
		for _, directive := range strings.Split(value, ",") {
			if strings.EqualFold(strings.TrimSpace(directive), "no-store") {
				return
			}
		}
	}
	t.Fatal("one-time credential response missing Cache-Control: no-store")
}

func issueTestToken(t *testing.T, client *APIClient, path string, input any, prefix string) (int64, string) {
	t.Helper()
	raw := credentialRequest(t, client, http.MethodPost, path, input, http.StatusCreated)
	var result struct {
		ID    int64
		Token string
	}
	if json.Unmarshal(raw, &result) != nil || result.ID <= 0 ||
		!strings.HasPrefix(result.Token, prefix) || len(result.Token) == len(prefix) {
		t.Fatalf("POST %s: missing token ID or invalid token format", path)
	}
	return result.ID, result.Token
}

func requireTokensHidden(t *testing.T, raw []byte, issued ...string) {
	t.Helper()
	for _, token := range issued {
		if bytes.Contains(raw, []byte(token)) {
			t.Fatal("a one-time token appeared in a later response")
		}
	}
}
