package oci

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// newTokenRegistry serves reg's content behind a bearer token, like ghcr.io
// does for anonymous pulls, and counts the tokens it hands out.
func newTokenRegistry(t *testing.T, reg *fakeRegistry) (host string, tokens *atomic.Int64) {
	t.Helper()
	tokens = &atomic.Int64{}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/token" {
			tokens.Add(1)
			_, _ = fmt.Fprint(w, `{"token":"good"}`)
			return
		}
		if req.Header.Get("Authorization") != "Bearer good" {
			w.Header().Set("WWW-Authenticate",
				fmt.Sprintf(`Bearer realm="%s/token",service="test",scope="repository:themes/one:pull"`, srv.URL))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		reg.handle(w, req)
	}))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://"), tokens
}

func TestClient_ReusesRegistryToken(t *testing.T) {
	reg := newFakeRegistry(t)
	want := reg.pushBundle("themes/one", "1.0.0", map[string][]byte{
		LayerNameMetadata: []byte("name: one"),
		LayerNameTemplate: []byte("kind: GameTemplate"),
	})
	host, tokens := newTokenRegistry(t, reg)
	c := New(nil, true)
	ref := host + "/themes/one"

	if _, err := c.ListTags(t.Context(), ref); err != nil {
		t.Fatalf("list tags: %v", err)
	}
	got, err := c.Resolve(t.Context(), ref, "1.0.0")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got != want {
		t.Fatalf("resolved digest = %s, want %s", got, want)
	}
	if _, _, err := c.Pull(t.Context(), ref, "1.0.0"); err != nil {
		t.Fatalf("pull: %v", err)
	}
	if n := tokens.Load(); n != 1 {
		t.Fatalf("token requests = %d, want 1 for one repository", n)
	}
}

func TestClient_ResolveErrors(t *testing.T) {
	reg := newFakeRegistry(t)
	c := New(nil, true)
	if _, err := c.Resolve(t.Context(), "not a reference", "1.0.0"); err == nil {
		t.Fatal("bad reference accepted")
	}
	if _, err := c.Resolve(t.Context(), reg.host()+"/themes/one", "9.9.9"); err == nil {
		t.Fatal("unknown tag resolved")
	}
}
