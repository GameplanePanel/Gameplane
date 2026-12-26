package ws

// Stream, rename and stat file routes through the real rbac middleware and the real direct
// agent transport. The agent is a local mTLS server; the cluster is a fake dynamic client, so
// this test needs no envtest cluster and runs with the normal unit suite.

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8sfake "k8s.io/client-go/kubernetes/fake"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// filesAgentServer is a local mTLS stand-in for the agent. It records every operation it
// completely received, as "METHOD /path".
type filesAgentServer struct {
	addr string
	mu   sync.Mutex
	seen []string
}

func (s *filesAgentServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	policy, err := sa.DecodeFilePolicy(r.Header.Get(sa.FilePolicyHeader))
	if err != nil || policy.UID != filesTestUID || !strings.HasPrefix(r.URL.Path, "/v1/targets/"+filesTestUID+"/scoped/files/") {
		http.Error(w, "missing scoped file policy", http.StatusForbidden)
		return
	}
	if _, err := io.ReadAll(r.Body); err != nil {
		// A truncated body is never recorded as a completed operation.
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	s.seen = append(s.seen, r.Method+" "+r.URL.Path)
	s.mu.Unlock()
	w.WriteHeader(http.StatusOK)
}

func (s *filesAgentServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.seen)
}

func (s *filesAgentServer) last() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.seen) == 0 {
		return ""
	}
	return s.seen[len(s.seen)-1]
}

// newFilesAgentServer starts the mTLS agent. One self-signed ECDSA certificate (IP SAN
// 127.0.0.1, usable for server and client auth) is the trust anchor for both directions. It
// writes the CA, client certificate and client key the API's mTLS loader expects.
func newFilesAgentServer(t *testing.T) (*filesAgentServer, string, string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "files-agent-test"},
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(time.Hour),
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		BasicConstraintsValid: true,
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	dir := t.TempDir()
	caFile := filepath.Join(dir, "ca.crt")
	certFile := filepath.Join(dir, "client.crt")
	keyFile := filepath.Join(dir, "client.key")
	for path, data := range map[string][]byte{caFile: certPEM, certFile: certPEM, keyFile: keyPEM} {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(certPEM)

	agent := &filesAgentServer{}
	srv := httptest.NewUnstartedServer(agent)
	srv.TLS = &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    pool,
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	agent.addr = srv.Listener.Addr().String()
	return agent, caFile, certFile, keyFile
}

type fileBrowserCredential struct {
	session, csrf string
}

type fileTestRouter struct {
	http.Handler
	tokens map[int64]fileBrowserCredential
}

// Issue browser credentials for the two panel roles, an owner, a retired
// collaborator and an unrelated user. The latter three have no fleet grants.
func newFilesRouter(t *testing.T, agentAddr, caFile, certFile, keyFile string, maxUpload int64) *fileTestRouter {
	t.Helper()
	gs := filesTestServer(map[string]any{
		"gameplane.local/owner-id":      "42",
		"gameplane.local/collaborators": "43",
	}, false)
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{kube.GVRs["servers"]: "GameServerList"}, gs)
	reg := filesTestRegistry(t, &kube.Client{Dynamic: dyn, Typed: k8sfake.NewSimpleClientset()})
	ctx := t.Context()
	store, err := db.Open(ctx, "sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	rt := &access.Runtime{Registry: reg, Store: store}
	sessions := auth.NewSessionStore(store)
	sessions.SetWorkloadPolicy(reg, rbac.WorkloadPermissionAllowed)
	tokens := map[int64]fileBrowserCredential{}
	for id, role := range map[int64]string{10: "viewer", 11: "operator", 42: "@assigned-servers-only", 43: "@assigned-servers-only", 99: "@assigned-servers-only"} {
		if _, err := store.DB.ExecContext(ctx, "INSERT INTO users(id,username,role) VALUES(?,?,?)", id, fmt.Sprintf("file-user-%d", id), role); err != nil {
			t.Fatal(err)
		}
		if err := store.SetClusterRoleBinding(ctx, nil, id, scope.DefaultCluster, role); err != nil {
			t.Fatal(err)
		}
		token, csrf, err := sessions.Create(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		tokens[id] = fileBrowserCredential{token, csrf}
	}
	files := rbac.NewFileAccess(reg, nil)
	files.Runtime = rt
	r := chi.NewRouter()
	r.Use(sessions.Authenticate)
	r.Use(rbac.MiddlewareWithServerAccess(rt, files))
	r.Use(sessions.RevalidateStreams(func(*http.Request) bool { return true }, 2500*time.Millisecond, rbac.StreamGrantValidator(reg)))
	Mount(r, reg, caFile, certFile, keyFile, AgentGatewayOptions{
		Files:          files,
		MaxUploadBytes: maxUpload,
		AgentHost:      func(_, _ string) string { return agentAddr },
	})
	return &fileTestRouter{Handler: r, tokens: tokens}
}

func doFilesRequest(t *testing.T, h *fileTestRouter, user int64, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body))
	req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: h.tokens[user].session})
	req.Header.Set("X-Gameplane-CSRF", h.tokens[user].csrf)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestFileRoutesAuthorizeByRoleThroughAgentTransport(t *testing.T) {
	agent, caFile, certFile, keyFile := newFilesAgentServer(t)
	h := newFilesRouter(t, agent.addr, caFile, certFile, keyFile, 1<<20)

	const viewer, operator, owner, collaborator, stranger = 10, 11, 42, 43, 99

	const (
		statURL   = "/servers/alpha/files/stat?path=/"
		streamURL = "/servers/alpha/files/stream?path=/a.bin&offset=0"
		renameURL = "/servers/alpha/files/rename"
		renameBod = `{"from":"/a","to":"/b"}`
		agentStat = "/v1/targets/" + filesTestUID + "/scoped/files/stat"
		agentStrm = "/v1/targets/" + filesTestUID + "/scoped/files/stream"
		agentRnm  = "/v1/targets/" + filesTestUID + "/scoped/files/rename"
	)
	cases := []struct {
		name, method, target, body string
		user                       int64
		want                       int
		agentOp                    string
	}{
		{"viewer stat", http.MethodGet, statURL, "", viewer, http.StatusOK, "GET " + agentStat},
		{"viewer stream denied", http.MethodPut, streamURL, "data", viewer, http.StatusForbidden, ""},
		{"viewer rename denied", http.MethodPost, renameURL, renameBod, viewer, http.StatusForbidden, ""},
		{"operator stream", http.MethodPut, streamURL, "data", operator, http.StatusOK, "PUT " + agentStrm},
		{"operator rename", http.MethodPost, renameURL, renameBod, operator, http.StatusOK, "POST " + agentRnm},
		{"owner stat", http.MethodGet, statURL, "", owner, http.StatusOK, "GET " + agentStat},
		{"owner stream", http.MethodPut, streamURL, "data", owner, http.StatusOK, "PUT " + agentStrm},
		{"retired collaborator rename hidden", http.MethodPost, renameURL, renameBod, collaborator, http.StatusNotFound, ""},
		{"stranger stat hidden", http.MethodGet, statURL, "", stranger, http.StatusNotFound, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := agent.count()
			rec := doFilesRequest(t, h, tc.user, tc.method, tc.target, tc.body)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d (body %q)", rec.Code, tc.want, rec.Body.String())
			}
			if tc.agentOp == "" {
				if agent.count() != before {
					t.Fatalf("denied request reached the agent: %s", agent.last())
				}
				return
			}
			if agent.count() != before+1 || agent.last() != tc.agentOp {
				t.Fatalf("agent saw %q (count %d -> %d), want %q", agent.last(), before, agent.count(), tc.agentOp)
			}
		})
	}
}

func TestFileStreamOverUploadLimitNeverReachesAgent(t *testing.T) {
	agent, caFile, certFile, keyFile := newFilesAgentServer(t)
	const limit = 16
	h := newFilesRouter(t, agent.addr, caFile, certFile, keyFile, limit)
	const operator = 11

	before := agent.count()
	rec := doFilesRequest(t, h, operator, http.MethodPut,
		"/servers/alpha/files/stream?path=/big.bin&offset=0", strings.Repeat("x", limit*4))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("over-limit upload status = %d, want 413: %s", rec.Code, rec.Body.String())
	}
	if agent.count() != before {
		t.Fatalf("over-limit upload completed at the agent: %s", agent.last())
	}
	// A within-limit upload still completes, so the cap is the only difference.
	rec = doFilesRequest(t, h, operator, http.MethodPut,
		"/servers/alpha/files/stream?path=/small.bin&offset=0", strings.Repeat("x", limit))
	if rec.Code != http.StatusOK {
		t.Fatalf("within-limit upload status = %d: %s", rec.Code, rec.Body.String())
	}
}
