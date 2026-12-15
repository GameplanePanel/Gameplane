package handlers

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/ssh"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

var sftpClusterTestFP = "SHA256:" + strings.Repeat("A", 43)

// sftpClusterTestEnv mounts the SFTP cluster routes with a store, two registered remote clusters
// ("remote-a", "remote-b") and the panel's own cluster.
type sftpClusterTestEnv struct {
	sessions *auth.SessionStore
	h        http.Handler
	known    map[string]bool
}

func newSFTPClusterTestEnv(t *testing.T, localAddress string) sftpClusterTestEnv {
	t.Helper()
	store := newTestStore(t)
	env := sftpClusterTestEnv{
		sessions: auth.NewSessionStore(store),
		known:    map[string]bool{"remote-a": true, "remote-b": true},
	}
	known := env.known
	deps := sftpClusterDeps{
		sessions:       env.sessions,
		defaultCluster: scope.DefaultCluster,
		localAddress:   localAddress,
		exists: func(_ context.Context, name string) (bool, error) {
			return name == scope.DefaultCluster || known[name], nil
		},
		localFingerprint: func(context.Context) (string, error) { return sftpClusterTestFP, nil },
	}
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if auth.UserFromContext(req.Context()) == nil {
				req = req.WithContext(auth.WithUser(req.Context(), &auth.User{ID: 1, Perms: map[string]map[string]map[string]struct{}{"local": {"*": {"cluster:manage": {}}}}}))
			}
			next.ServeHTTP(w, req)
		})
	})
	r.Route("/clusters", func(r chi.Router) { mountSFTPClusterRoutes(r, deps) })
	env.h = r
	return env
}

// do sends one request. sftpCaller marks it as made by an SFTP session token, which must be refused.
func (env sftpClusterTestEnv) do(t *testing.T, method, path, body string, sftpCaller bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/problem+json")
	if sftpCaller {
		req = req.WithContext(auth.WithSFTPCaller(req.Context(), auth.SFTPCaller{Cluster: scope.DefaultCluster, SessionID: 9}))
	}
	rr := httptest.NewRecorder()
	env.h.ServeHTTP(rr, req)
	return rr
}

func sftpClusterTestDecode[T any](t *testing.T, rr *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rr.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %q: %v", rr.Body.String(), err)
	}
	return v
}

func TestSFTPClusterUnit_CreateListRevoke(t *testing.T) {
	env := newSFTPClusterTestEnv(t, "")

	rr := env.do(t, http.MethodPost, "/clusters/remote-a/sftp-token", "", false)
	if rr.Code != http.StatusCreated || rr.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("create: status %d cache policy %q", rr.Code, rr.Header().Get("Cache-Control"))
	}
	created := sftpClusterTestDecode[struct {
		ID      int64  `json:"id"`
		Cluster string `json:"cluster"`
		Token   string `json:"token"`
	}](t, rr)
	if !strings.HasPrefix(created.Token, auth.SFTPServicePrefix) || created.Cluster != "remote-a" || created.ID == 0 {
		t.Fatalf("created token: %+v", created)
	}

	// The list shows the token's metadata and never its secret.
	rr = env.do(t, http.MethodGet, "/clusters/remote-a/sftp", "", false)
	if rr.Code != http.StatusOK {
		t.Fatalf("get: status %d body %s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), created.Token) {
		t.Fatal("the drawer payload must not carry the token secret")
	}
	view := sftpClusterTestDecode[sftpClusterView](t, rr)
	if view.Local || len(view.Tokens) != 1 || view.Tokens[0].ID != created.ID || view.Address != nil {
		t.Fatalf("remote view: %+v", view)
	}

	rr = env.do(t, http.MethodDelete, "/clusters/remote-a/sftp-token/"+idPath(created.ID), "", false)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("revoke: status %d body %s", rr.Code, rr.Body.String())
	}
	view = sftpClusterTestDecode[sftpClusterView](t, env.do(t, http.MethodGet, "/clusters/remote-a/sftp", "", false))
	if len(view.Tokens) != 0 {
		t.Fatalf("revoked token still listed: %+v", view.Tokens)
	}

	rr = env.do(t, http.MethodDelete, "/clusters/remote-a/sftp-token/"+idPath(created.ID), "", false)
	if rr.Code != http.StatusNotFound || sftpProblemID(t, rr) != "server.sftp.token_not_found" {
		t.Fatalf("second revoke: status %d body %s", rr.Code, rr.Body.String())
	}
}

// idPath renders a token id for a path.
func idPath(id int64) string {
	return strconv.FormatInt(id, 10)
}

func TestMalformedSFTPAddressIsNotLogged(t *testing.T) {
	var logs strings.Builder
	original := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(original)
	source := LocalSFTPEndpointSource(SFTPClusterMount{Enabled: true, PublicAddress: "user:sensitive@files.example.com", Port: 2222}, "local")
	if _, shown := source(t.Context(), "local"); shown || logs.Len() == 0 || strings.Contains(logs.String(), "sensitive") {
		t.Fatal("invalid public address must produce a generic warning without values")
	}
}

func TestSFTPTokenMutationsRejectAmbiguousBodies(t *testing.T) {
	env := newSFTPClusterTestEnv(t, "")
	const path = "/clusters/remote-a/sftp-token"
	issue := env.do(t, http.MethodPost, path, "{}", false)
	if issue.Code != http.StatusCreated {
		t.Fatalf("empty object: status %d", issue.Code)
	}
	created := sftpClusterTestDecode[sftpTokenCreated](t, issue)
	revoke := path + "/" + idPath(created.ID)
	for _, body := range []string{"null", "[]", "{", "{} {}", "{}!", `{"cluster":"remote-b"}`, `{"token":null}`, "{}" + strings.Repeat(" ", 1<<20)} {
		for _, op := range []struct{ method, path string }{{http.MethodPost, path}, {http.MethodDelete, revoke}} {
			rr := env.do(t, op.method, op.path, body, false)
			if rr.Code != http.StatusBadRequest || sftpProblemID(t, rr) != "server.common.invalid_json" {
				t.Fatalf("unexpected %s token status %d", op.method, rr.Code)
			}
		}
	}
	view := sftpClusterTestDecode[sftpClusterView](t, env.do(t, http.MethodGet, "/clusters/remote-a/sftp", "", false))
	if len(view.Tokens) != 1 || view.Tokens[0].ID != created.ID {
		t.Fatal("invalid request changed the active token set")
	}
	if rr := env.do(t, http.MethodDelete, revoke, " \t{}", false); rr.Code != http.StatusNoContent {
		t.Fatalf("empty revoke: status %d", rr.Code)
	}
}

func TestSFTPClusterUnit_TokenLimit(t *testing.T) {
	env := newSFTPClusterTestEnv(t, "")
	for i := range 2 {
		if rr := env.do(t, http.MethodPost, "/clusters/remote-a/sftp-token", "", false); rr.Code != http.StatusCreated {
			t.Fatalf("token %d: status %d body %s", i, rr.Code, rr.Body.String())
		}
	}
	rr := env.do(t, http.MethodPost, "/clusters/remote-a/sftp-token", "", false)
	if rr.Code != http.StatusConflict || sftpProblemID(t, rr) != "server.sftp.token_limit_reached" {
		t.Fatalf("third token: status %d body %s", rr.Code, rr.Body.String())
	}
	// The limit is per cluster: remote-b still has room.
	if rr := env.do(t, http.MethodPost, "/clusters/remote-b/sftp-token", "", false); rr.Code != http.StatusCreated {
		t.Fatalf("other cluster: status %d body %s", rr.Code, rr.Body.String())
	}
}

func TestSFTPClusterUnit_UnknownCluster(t *testing.T) {
	env := newSFTPClusterTestEnv(t, "")
	cases := []struct{ method, path, body string }{
		{http.MethodGet, "/clusters/nope/sftp", ""},
		{http.MethodPut, "/clusters/nope/sftp", `{"address":"a.example.com:2222","hostKeyFingerprint":"` + sftpClusterTestFP + `"}`},
		{http.MethodPost, "/clusters/nope/sftp-token", ""},
		{http.MethodDelete, "/clusters/nope/sftp-token/1", ""},
	}
	for _, tc := range cases {
		rr := env.do(t, tc.method, tc.path, tc.body, false)
		if rr.Code != http.StatusNotFound || sftpProblemID(t, rr) != httperr.IDNotFound {
			t.Fatalf("%s %s: status %d body %s", tc.method, tc.path, rr.Code, rr.Body.String())
		}
	}
}

func TestSFTPClusterUnit_RevokeIsScopedToCluster(t *testing.T) {
	env := newSFTPClusterTestEnv(t, "")
	created := sftpClusterTestDecode[struct {
		ID int64 `json:"id"`
	}](t, env.do(t, http.MethodPost, "/clusters/remote-a/sftp-token", "", false))

	// A token of remote-a is not found through remote-b, and stays active on remote-a.
	rr := env.do(t, http.MethodDelete, "/clusters/remote-b/sftp-token/"+idPath(created.ID), "", false)
	if rr.Code != http.StatusNotFound || sftpProblemID(t, rr) != "server.sftp.token_not_found" {
		t.Fatalf("cross-cluster revoke: status %d body %s", rr.Code, rr.Body.String())
	}
	view := sftpClusterTestDecode[sftpClusterView](t, env.do(t, http.MethodGet, "/clusters/remote-a/sftp", "", false))
	if len(view.Tokens) != 1 {
		t.Fatalf("token should survive a cross-cluster revoke: %+v", view.Tokens)
	}
}

func TestSFTPClusterUnit_PutEndpointAndGet(t *testing.T) {
	env := newSFTPClusterTestEnv(t, "files.example.com:2222")
	fp := sftpClusterTestFP
	body := `{"address":" sftp.remote-a.example.com:2222 ","hostKeyFingerprint":"` + fp + `"}`
	rr := env.do(t, http.MethodPut, "/clusters/remote-a/sftp", body, false)
	if rr.Code != http.StatusOK {
		t.Fatalf("put: status %d body %s", rr.Code, rr.Body.String())
	}
	ep := sftpClusterTestDecode[auth.SFTPClusterEndpoint](t, rr)
	if ep.Address != "sftp.remote-a.example.com:2222" || ep.HostKeyFingerprint != fp {
		t.Fatalf("stored endpoint: %+v", ep)
	}

	view := sftpClusterTestDecode[sftpClusterView](t, env.do(t, http.MethodGet, "/clusters/remote-a/sftp", "", false))
	if view.Address == nil || *view.Address != "sftp.remote-a.example.com:2222" ||
		view.HostKeyFingerprint == nil || *view.HostKeyFingerprint != fp {
		t.Fatalf("remote view: %+v", view)
	}

	// The panel's own cluster reports the chart address and the host key fingerprint, and is marked local.
	local := sftpClusterTestDecode[sftpClusterView](t, env.do(t, http.MethodGet, "/clusters/"+scope.DefaultCluster+"/sftp", "", false))
	if !view.Capabilities.ViewEndpoint || !view.Capabilities.EditEndpoint || !view.Capabilities.ViewTokens || !view.Capabilities.IssueToken || !view.Capabilities.RevokeToken {
		t.Fatalf("broad registration management lost a remote SFTP duty: %+v", view.Capabilities)
	}
	if local.Capabilities.EditEndpoint || !local.Capabilities.IssueToken {
		t.Fatalf("incorrect local SFTP capabilities: %+v", local.Capabilities)
	}
	if !local.Local || local.Address == nil || *local.Address != "files.example.com:2222" ||
		local.HostKeyFingerprint == nil || *local.HostKeyFingerprint != sftpClusterTestFP {
		t.Fatalf("local view: %+v", local)
	}
}

func TestSFTPClusterUnit_CanonicalFingerprintOnWriteOnly(t *testing.T) {
	env := newSFTPClusterTestEnv(t, "")
	// A decoder that ignores trailing bits would accept this for the all-zero digest.
	legacy := "SHA256:" + strings.Repeat("A", 42) + "B"
	_, err := env.sessions.SetSFTPClusterEndpoint(t.Context(), auth.SFTPClusterEndpoint{
		Cluster: "remote-a", Address: "old.example", HostKeyFingerprint: legacy,
	})
	if err != nil {
		t.Fatal(err)
	}
	const path = "/clusters/remote-a/sftp"
	for _, invalid := range []string{
		legacy, sftpClusterTestFP + "=", sftpClusterTestFP + "A", sftpClusterTestFP[:len(sftpClusterTestFP)-1],
		"SHA256:" + strings.Repeat("_", 42) + "A", "sha256:" + strings.Repeat("A", 43),
		"SHA256:A\r\n" + strings.Repeat("A", 42),
	} {
		raw, err := json.Marshal(sftpEndpointReq{Address: "new.example", HostKeyFingerprint: invalid})
		if err != nil {
			t.Fatal(err)
		}
		rr := env.do(t, http.MethodPut, path, string(raw), false)
		if rr.Code != http.StatusBadRequest || sftpProblemID(t, rr) != "server.sftp.fingerprint_invalid" {
			t.Fatalf("accepted invalid fingerprint %q: %d %s", invalid, rr.Code, rr.Body)
		}
	}
	view := sftpClusterTestDecode[sftpClusterView](t, env.do(t, http.MethodGet, path, "", false))
	if view.HostKeyFingerprint == nil || *view.HostKeyFingerprint != legacy || view.Address == nil || *view.Address != "old.example" {
		t.Fatal("validation lost or rewrote a stored display value")
	}
}

func TestSFTPClusterUnit_LocalWithoutAddressOrKey(t *testing.T) {
	env := newSFTPClusterTestEnv(t, "")
	local := sftpClusterTestDecode[sftpClusterView](t, env.do(t, http.MethodGet, "/clusters/"+scope.DefaultCluster+"/sftp", "", false))
	if local.Address != nil {
		t.Fatalf("unset publicAddress must read as null: %+v", local)
	}
	if local.Tokens == nil {
		t.Fatal("tokens must be an empty list, not null")
	}
}

func TestSFTPClusterUnit_PutEndpointValidation(t *testing.T) {
	env := newSFTPClusterTestEnv(t, "")
	fp := sftpClusterTestFP
	cases := []struct {
		name, body, want string
	}{
		{"empty address", `{"address":"","hostKeyFingerprint":"` + fp + `"}`, "server.sftp.endpoint_invalid"},
		{"path in address", `{"address":"http://files.example.com:2222","hostKeyFingerprint":"` + fp + `"}`, "server.sftp.endpoint_invalid"},
		{"port out of range", `{"address":"files.example.com:99999","hostKeyFingerprint":"` + fp + `"}`, "server.sftp.endpoint_invalid"},
		{"no host", `{"address":":2222","hostKeyFingerprint":"` + fp + `"}`, "server.sftp.endpoint_invalid"},
		{"md5 fingerprint", `{"address":"files.example.com:2222","hostKeyFingerprint":"MD5:aa:bb"}`, "server.sftp.fingerprint_invalid"},
		{"short fingerprint", `{"address":"files.example.com:2222","hostKeyFingerprint":"SHA256:abc"}`, "server.sftp.fingerprint_invalid"},
		{"invalid json", `{not json`, "server.common.invalid_json"},
		{"duplicate address", `{"Address":"hidden.example","address":"files.example","hostKeyFingerprint":"` + fp + `"}`, "server.common.invalid_json"},
		{"extra field", `{"address":"files.example","hostKeyFingerprint":"` + fp + `","cluster":"local"}`, "server.common.invalid_json"},
		{"second value", `{"address":"files.example","hostKeyFingerprint":"` + fp + `"} {}`, "server.common.invalid_json"},
	}
	for _, tc := range cases {
		rr := env.do(t, http.MethodPut, "/clusters/remote-a/sftp", tc.body, false)
		if rr.Code != http.StatusBadRequest || sftpProblemID(t, rr) != tc.want {
			t.Fatalf("%s: status %d body %s", tc.name, rr.Code, rr.Body.String())
		}
	}

	// The panel's own endpoint is set in chart values, never through this route.
	rr := env.do(t, http.MethodPut, "/clusters/"+scope.DefaultCluster+"/sftp", `{"address":"files.example.com:2222","hostKeyFingerprint":"`+fp+`"}`, false)
	if rr.Code != http.StatusBadRequest || sftpProblemID(t, rr) != "server.sftp.endpoint_local" {
		t.Fatalf("local put: status %d body %s", rr.Code, rr.Body.String())
	}
}

func TestSFTPClusterUnit_SFTPSessionAndMissingCallerRefused(t *testing.T) {
	env := newSFTPClusterTestEnv(t, "")
	paths := []struct{ method, path, body string }{
		{http.MethodGet, "/clusters/remote-a/sftp", ""},
		{http.MethodPut, "/clusters/remote-a/sftp", `{"address":"a.example.com:2222","hostKeyFingerprint":"` + sftpClusterTestFP + `"}`},
		{http.MethodPost, "/clusters/remote-a/sftp-token", ""},
		{http.MethodDelete, "/clusters/remote-a/sftp-token/1", ""},
	}
	for _, p := range paths {
		rr := env.do(t, p.method, p.path, p.body, true)
		if rr.Code != http.StatusForbidden || sftpProblemID(t, rr) != "server.forbidden" {
			t.Fatalf("%s %s from an SFTP session: status %d body %s", p.method, p.path, rr.Code, rr.Body.String())
		}
	}

	// Without a user in the context the route answers as unauthenticated.
	bare := chi.NewRouter()
	bare.Route("/clusters", func(r chi.Router) {
		mountSFTPClusterRoutes(r, sftpClusterDeps{sessions: env.sessions, defaultCluster: scope.DefaultCluster,
			exists: func(context.Context, string) (bool, error) { return true, nil }})
	})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/clusters/remote-a/sftp", nil)
	req.Header.Set("Accept", "application/problem+json")
	rr := httptest.NewRecorder()
	bare.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized || sftpProblemID(t, rr) != "server.common.unauthenticated" {
		t.Fatalf("no caller: status %d body %s", rr.Code, rr.Body.String())
	}
}

func TestSFTPClusterUnit_ValidSFTPAddress(t *testing.T) {
	ok := []string{"files.example.com", "files.example.com:2222", "203.0.113.7:30222", "[2001:db8::1]:2222", "[2001:db8::1]"}
	maxHost := strings.Repeat(strings.Repeat("a", 63)+".", 3) + strings.Repeat("b", 61)
	ok = append(ok, maxHost+":1", "LOCALHOST:65535", "Bücher.example.:022", "example.", "[::1]:1")
	ok = append(ok, "123.example", "192.0.2.123:22", "192.0.2.123.", "255.255.255.255")
	bad := []string{"", " ", "a b", "http://x", "x/y", "user@x", "x?y", ":2222", "x:0", "x:65536", "x:port", "2001:db8::1", "[::1]:x"}
	bad = append(bad, "files.example:", "files.example:+22", "files.\nexample", "files\rhost", "files\u00a0host", "host\x00name", "[host]:22", "[host]", "[127.0.0.1]", "[::1]:", "[broken", "host]")
	bad = append(bad, maxHost+":11", "-flag", "host-.test", "bad..domain", ".", "host..", "bad_name:2222", "host;other", "$(command)", "files|other:22", "files%20host", strings.Repeat("a", 64)+".test", "files\u200bhost", "[fe80::1%eth0]", "[fe80::1%eth0]:22")
	bad = append(bad, "999.99.99.99", "1.2.3.256:22", "1.2.3", "127.0.0.01", "2130706433", "１９２.0.2.123")
	for _, a := range ok {
		if !validSFTPAddress(a) {
			t.Errorf("address %q should be valid", a)
		}
	}
	for _, a := range bad {
		if validSFTPAddress(a) {
			t.Errorf("address %q should be invalid", a)
		}
	}
	if validSFTPAddress(strings.Repeat("a", 256)) {
		t.Error("an address over 255 characters should be invalid")
	}
}

func TestSFTPEndpointValidationPreservesExistingAddress(t *testing.T) {
	env := newSFTPClusterTestEnv(t, "bad;address:22")
	ctx := t.Context()
	_, err := env.sessions.SetSFTPClusterEndpoint(ctx, auth.SFTPClusterEndpoint{Cluster: "remote-a", Address: "legacy_name", HostKeyFingerprint: sftpClusterTestFP})
	if err != nil {
		t.Fatal(err)
	}
	const path = "/clusters/remote-a/sftp"
	raw, err := json.Marshal(sftpEndpointReq{Address: "bad;address:22", HostKeyFingerprint: sftpClusterTestFP})
	if err != nil {
		t.Fatal(err)
	}
	if rec := env.do(t, http.MethodPut, path, string(raw), false); rec.Code != 400 || sftpProblemID(t, rec) != "server.sftp.endpoint_invalid" {
		t.Fatalf("invalid endpoint accepted %d %s", rec.Code, rec.Body)
	}
	view := sftpClusterTestDecode[sftpClusterView](t, env.do(t, http.MethodGet, path, "", false))
	if view.Address == nil || *view.Address != "legacy_name" {
		t.Fatal("an existing stored display address changed")
	}
	local := sftpClusterTestDecode[sftpClusterView](t, env.do(t, http.MethodGet, "/clusters/"+scope.DefaultCluster+"/sftp", "", false))
	if local.Address != nil || local.HostKeyFingerprint == nil {
		t.Fatalf("unexpected local view %+v", local)
	}
	for _, m := range []SFTPClusterMount{
		{Enabled: true, PublicAddress: "-flag", Port: 22},
		{Enabled: true, PublicAddress: "files", Port: 0},
		{Enabled: true, PublicAddress: "files", Port: 65536},
	} {
		if _, ok := LocalSFTPEndpointSource(m, scope.DefaultCluster)(ctx, scope.DefaultCluster); ok {
			t.Fatalf("invalid personal endpoint offered %+v", m)
		}
	}
}

func TestClusterSFTPMetadataRechecksAfterSlowFingerprint(t *testing.T) {
	ctx := t.Context()
	store, reg := newTestStore(t), bindingTestRegistry()
	seedRole(t, store, "sftp-inspector", "sftp:endpoint:read", "sftp:tokens:read", "sftp:tokens:issue")
	actor := seedUser(t, store, "service-reader", "sftp-inspector", "")
	pgBind(t, store, actor, "sftp-inspector")
	sessions := auth.NewSessionStore(store)
	sessions.SetWorkloadPolicy(reg, rbac.WorkloadPermissionAllowed)
	token, _, err := sessions.CreateSFTPServiceToken(ctx, "local")
	if err != nil {
		t.Fatal(err)
	}
	var change func(context.Context)
	deps := sftpClusterDeps{
		sessions: sessions, defaultCluster: "local", localAddress: "service.example",
		exists: func(context.Context, string) (bool, error) { return true, nil },
		localFingerprint: func(c context.Context) (string, error) {
			if change != nil {
				change(c)
				change = nil
			}
			return sftpClusterTestFP, nil
		},
	}
	r := chi.NewRouter()
	r.Use(sessions.Authenticate, rbac.MiddlewareWithServerAccess(&access.Runtime{Registry: reg, Store: store}, nil))
	r.Route("/clusters", func(r chi.Router) { mountSFTPClusterRoutes(r, deps) })
	get := func(name string, want int) string {
		t.Helper()
		cookie, _, err := sessions.Create(ctx, actor)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/clusters/"+name+"/sftp", nil)
		req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: cookie})
		req.Header.Set("Accept", "application/problem+json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != want || change != nil {
			t.Fatalf("get %s status %d after fingerprint=%v", name, rec.Code, change == nil)
		}
		return rec.Body.String()
	}
	if raw := get("local", 200); !strings.Contains(raw, token.Prefix) || !strings.Contains(raw, sftpClusterTestFP) || !strings.Contains(raw, `"issueToken":true`) {
		t.Fatalf("missing authorized sections: %s", raw)
	}
	change = func(c context.Context) {
		if _, err := store.DB.ExecContext(c, `DELETE FROM role_permissions WHERE role_name='sftp-inspector' AND permission='sftp:tokens:read'`); err != nil {
			t.Fatal(err)
		}
	}
	if raw := get("local", 200); strings.Contains(raw, token.Prefix) || strings.Contains(raw, `"tokens"`) || !strings.Contains(raw, sftpClusterTestFP) || !strings.Contains(raw, `"issueToken":false`) {
		t.Fatalf("section remained visible without its view: %s", raw)
	}
	change = func(c context.Context) {
		if err := sessions.DeleteForUser(c, actor); err != nil {
			t.Fatal(err)
		}
	}
	if revoked, unknown := get("local", 404), get("absent", 404); revoked != unknown || strings.Contains(revoked, sftpClusterTestFP) || !strings.Contains(revoked, "server.not_found") {
		t.Fatalf("revoked and missing responses differ: %s vs %s", revoked, unknown)
	}
	missing := get("absent", 404)
	change = func(context.Context) { reg.Default().Typed = nil }
	if unavailable := get("local", 404); unavailable != missing || strings.Contains(unavailable, sftpClusterTestFP) {
		t.Fatalf("failed registration recheck disclosed the endpoint: %s", unavailable)
	}
}

func TestSFTPClusterReplacementAfterAdmission(t *testing.T) {
	ctx := t.Context()
	store, reg := newTestStore(t), bindingTestRegistry()
	actor := bindingTestAdmin(t, store)
	sessions := auth.NewSessionStore(store)
	sessions.SetWorkloadPolicy(reg, rbac.WorkloadPermissionAllowed)
	token, _, err := sessions.CreateSFTPServiceToken(ctx, "remote")
	if err != nil {
		t.Fatal(err)
	}
	old := reg.Management()
	replacement := newCluster("remote", nil, nil)
	replacement.SetUID("another-registration")
	nextRegistration := fakeKubeClientWithClusters(replacement)
	app := chi.NewRouter()
	app.Use(sessions.Authenticate, rbac.MiddlewareWithServerAccess(&access.Runtime{Registry: reg, Store: store}, nil))
	admitted := 0
	app.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			admitted++
			reg.SetManagement(nextRegistration)
			next.ServeHTTP(w, r)
		})
	})
	MountClustersWithSFTP(app, reg, old, "system", false, SFTPClusterMount{Sessions: sessions})
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/clusters/remote/sftp", ""},
		{"PUT", "/clusters/remote/sftp", `{"address":"files.example.org","hostKeyFingerprint":"` + sftpClusterTestFP + `"}`},
		{"POST", "/clusters/remote/sftp-token", ""},
		{"DELETE", "/clusters/remote/sftp-token/" + idPath(token.ID), ""},
	} {
		reg.SetManagement(old)
		cookie, csrf, err := sessions.Create(ctx, actor)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(ctx, tc.method, tc.path, strings.NewReader(tc.body))
		req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: cookie})
		req.Header.Set("X-Gameplane-CSRF", csrf)
		req.Header.Set("Accept", "application/problem+json")
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound || sftpProblemID(t, rec) != httperr.IDNotFound {
			t.Fatalf("%s %s: %d %s", tc.method, tc.path, rec.Code, rec.Body)
		}
	}
	if admitted != 4 {
		t.Fatalf("expected all requests to reach handlers, got %d", admitted)
	}
	if _, found, err := sessions.GetSFTPClusterEndpoint(ctx, "remote"); err != nil || found {
		t.Fatalf("replacement endpoint changed: %v", err)
	}
	if tokens, err := sessions.ListSFTPServiceTokens(ctx, "remote"); err != nil || len(tokens) != 0 {
		t.Fatalf("replacement received a service token: %v", err)
	}
	reg.SetManagement(old)
	if tokens, err := sessions.ListSFTPServiceTokens(ctx, "remote"); err != nil || len(tokens) != 1 || tokens[0].ID != token.ID || tokens[0].RevokedAt != nil {
		t.Fatalf("original token changed: %+v %v", tokens, err)
	}
}

func TestSFTPConditionalRegistrationChanges(t *testing.T) {
	ctx := t.Context()
	store, reg := newTestStore(t), bindingTestRegistry()
	actor := bindingTestAdmin(t, store)
	sessions := auth.NewSessionStore(store)
	sessions.SetWorkloadPolicy(reg, rbac.WorkloadPermissionAllowed)
	cookie, csrf, err := sessions.Create(ctx, actor)
	if err != nil {
		t.Fatal(err)
	}
	app := chi.NewRouter()
	app.Use(sessions.Authenticate, rbac.MiddlewareWithServerAccess(&access.Runtime{Registry: reg, Store: store}, nil))
	MountClustersWithSFTP(app, reg, reg.Management(), "system", false, SFTPClusterMount{Sessions: sessions})
	const (
		endpoint  = "/clusters/remote/sftp"
		issue     = endpoint + "-token"
		regHeader = "X-Gameplane-Registration-Version"
		epHeader  = "X-Gameplane-Endpoint-Version"
	)
	call := func(method, path, body string, headers http.Header, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
		for key, values := range headers {
			for _, value := range values {
				req.Header.Add(key, value)
			}
		}
		req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: cookie})
		req.Header.Set("X-Gameplane-CSRF", csrf)
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %s: status %d, want %d", method, path, rec.Code, want)
		}
		return rec
	}
	read := func() sftpClusterView {
		t.Helper()
		res := call("GET", endpoint, "", nil, 200)
		var view sftpClusterView
		if err := json.Unmarshal(res.Body.Bytes(), &view); err != nil || view.RegistrationVersion == "" || view.EndpointVersion == "" ||
			res.Header().Get("Cache-Control") != "no-store" || strings.Contains(res.Body.String(), "remote-generation") {
			t.Fatalf("missing or unprotected registration version: %v", err)
		}
		return view
	}
	put := func(addr string, view sftpClusterView, want int) {
		t.Helper()
		call("PUT", endpoint, `{"address":"`+addr+`","hostKeyFingerprint":"`+sftpClusterTestFP+`"}`, http.Header{
			regHeader: {view.RegistrationVersion}, epHeader: {view.EndpointVersion},
		}, want)
	}
	original := read()
	put("one.example", original, 200)
	put("overwrite.example", original, 409)
	configured := read()
	if configured.EndpointVersion == original.EndpointVersion || configured.RegistrationVersion != original.RegistrationVersion ||
		configured.Address == nil || *configured.Address != "one.example" {
		t.Fatal("a stale endpoint update reached the current registration")
	}
	put("two.example", configured, 200)
	put("stale.example", configured, 409)
	for _, bad := range []http.Header{
		{regHeader: {""}}, {regHeader: {original.RegistrationVersion, original.RegistrationVersion}},
		{epHeader: {configured.EndpointVersion}}, {epHeader: {""}},
	} {
		call("POST", issue, "", bad, 409)
	}
	tokenHeader := http.Header{regHeader: {configured.RegistrationVersion}}
	call("POST", issue, "", tokenHeader, 201)
	current := read()
	if len(current.Tokens) != 1 || current.Address == nil || *current.Address != "two.example" {
		t.Fatal("expected one active token on the reviewed endpoint")
	}
	tokenPath := issue + "/" + idPath(current.Tokens[0].ID)
	replacement := newCluster("remote", nil, nil)
	replacement.SetUID("recreated")
	reg.SetManagement(fakeKubeClientWithClusters(replacement))
	next := read()
	if next.RegistrationVersion == original.RegistrationVersion || next.EndpointVersion == original.EndpointVersion ||
		next.Address != nil || len(next.Tokens) != 0 {
		t.Fatal("replacement inherited a predecessor version or metadata")
	}
	put("wrong.example", current, 409)
	call("POST", issue, "", tokenHeader, 409)
	call("DELETE", tokenPath, "", tokenHeader, 409)
	if after := read(); after.Address != nil || len(after.Tokens) != 0 {
		t.Fatal("registration change did not fence an older form")
	}
	put("new.example", next, 200)
	fresh := http.Header{regHeader: {next.RegistrationVersion}}
	call("POST", issue, "", fresh, 201)
	reissued := read()
	if len(reissued.Tokens) != 1 {
		t.Fatal("could not issue token for the replacement")
	}
	call("DELETE", issue+"/"+idPath(reissued.Tokens[0].ID), "", fresh, 204)
	if got := read(); len(got.Tokens) != 0 {
		t.Fatal("current registration token remained active")
	}
}

func TestSFTPClusterUnit_HostKeyFingerprint(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	pemData := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	pub, err := ssh.NewPublicKey(priv.Public())
	if err != nil {
		t.Fatalf("public key: %v", err)
	}
	want := ssh.FingerprintSHA256(pub)

	got, err := sftpHostKeyFingerprint(pemData)
	if err != nil || got != want {
		t.Fatalf("fingerprint = %q, %v; want %q", got, err, want)
	}
	if !validSFTPHostKeyFingerprint(got) {
		t.Fatalf("fingerprint %q does not match the accepted format", got)
	}
	if _, err := sftpHostKeyFingerprint([]byte("not a key")); err == nil {
		t.Fatal("garbage host key must fail")
	}

	// A missing Secret or a missing cluster client reads as no fingerprint, not an error.
	if fp, err := localSFTPFingerprint(nil, "ns", "gameplane-sftp-host-key")(t.Context()); err != nil || fp != "" {
		t.Fatalf("nil client: %q, %v", fp, err)
	}
	if known, err := clusterExists("default", nil)(t.Context(), "remote-a"); err != nil || known {
		t.Fatalf("nil client, remote cluster: %v, %v", known, err)
	}
	if known, err := clusterExists("default", nil)(t.Context(), "default"); err != nil || !known {
		t.Fatalf("local cluster: %v, %v", known, err)
	}
	if fp, err := localSFTPFingerprint(&kube.Client{}, "ns", "host")(t.Context()); err != nil || fp != "" {
		t.Fatalf("unavailable Secret store: %q, %v", fp, err)
	}
	if known, err := clusterExists("default", &kube.Client{})(t.Context(), "remote-a"); err != nil || known {
		t.Fatalf("unavailable registration store: %v, %v", known, err)
	}
}
