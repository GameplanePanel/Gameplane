package rbac

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// faFailingLister reports an error for every namespace.
type faFailingLister struct{ faFakeCluster }

func (faFailingLister) ListServers(context.Context, string, string) ([]unstructured.Unstructured, error) {
	return nil, errors.New("list failed")
}

// faServe runs one request through MiddlewareWithFiles and returns whether next ran and the recorder.
func faServe(t *testing.T, h http.Handler, req *http.Request, u *auth.User) (bool, *httptest.ResponseRecorder) {
	t.Helper()
	rec := httptest.NewRecorder()
	req = req.WithContext(auth.WithUser(req.Context(), u))
	h.ServeHTTP(rec, req)
	return rec.Code == http.StatusOK, rec
}

func faFileHandler(files *FileChecker, fetch ServerFetcher) http.Handler {
	return MiddlewareWithFiles(fetch, files)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
}

func TestMiddlewareWithFiles_NilCheckerDefaultsToOwnerFallback(t *testing.T) {
	fetch := faFixture()
	h := faFileHandler(nil, fetch)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/servers/srv/files/list", nil)
	if ok, rec := faServe(t, h, req, faBare(7)); !ok {
		t.Fatalf("owner refused with default checker: %d", rec.Code)
	}
	req = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/servers/srv/files/list", nil)
	if ok, _ := faServe(t, h, req, faBare(9)); ok {
		t.Fatal("stranger allowed with default checker")
	}
}

func TestServeFileRoute_ScopeRefusals(t *testing.T) {
	fetch := faFixture()
	h := faFileHandler(NewFileAccess(fetch, fetch), fetch)
	owner := faUser(1, faLocal, scope.DefaultNamespace, "servers:read")
	for name, target := range map[string]string{
		"unknown namespace": "/servers/srv/files/list?namespace=not-a-game-namespace",
		"unknown cluster":   "/servers/srv/files/list?cluster=not-registered",
	} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
			ok, rec := faServe(t, h, req, owner)
			// namespace_not_permitted and cluster_forbidden are 400s in the message catalog,
			// the same answer the rule table gives for these selectors.
			if ok || rec.Code != http.StatusBadRequest {
				t.Fatalf("called=%v code=%d, want a 400", ok, rec.Code)
			}
		})
	}
}

func TestServeFileRoute_MCPTokenWithoutClusterGrantGetsClusterForbidden(t *testing.T) {
	fetch := faFixture()
	h := faFileHandler(NewFileAccess(fetch, fetch), fetch)
	stranger := faBare(9)

	plain := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/servers/srv/files/list", nil)
	okPlain, plainRec := faServe(t, h, plain, stranger)

	mcpReq := httptest.NewRequestWithContext(auth.WithMCPToken(t.Context(), 5), http.MethodGet, "/servers/srv/files/list", nil)
	okMCP, mcpRec := faServe(t, h, mcpReq, stranger)

	if okPlain || okMCP {
		t.Fatalf("stranger allowed: plain=%v mcp=%v", okPlain, okMCP)
	}
	// server.forbidden is a 403; server.cluster_forbidden is a 400 in the message catalog.
	if plainRec.Code != http.StatusForbidden || mcpRec.Code != http.StatusBadRequest {
		t.Fatalf("codes plain=%d mcp=%d, want 403 and 400", plainRec.Code, mcpRec.Code)
	}
	if plainRec.Body.String() == mcpRec.Body.String() {
		t.Fatalf("MCP refusal body equals the plain forbidden body: %s", mcpRec.Body.String())
	}
}

func TestServeFileRoute_SFTPCallerRecordsFileTarget(t *testing.T) {
	fetch := faFixture()
	h := faFileHandler(NewFileAccess(fetch, fetch), fetch)
	reader := faUser(1, faLocal, scope.DefaultNamespace, "servers:read")

	ctx, holder := auth.WithActorHolder(auth.WithSFTPCaller(t.Context(), auth.SFTPCaller{Cluster: faLocal, SessionID: 4}))
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/servers/srv/files/list?path=/world/level.dat", nil)
	if ok, rec := faServe(t, h, req, reader); !ok {
		t.Fatalf("sftp reader refused: %d", rec.Code)
	}
	want := faLocal + "/" + scope.DefaultNamespace + "/srv /world/level.dat"
	if got := holder.Target(); got != want {
		t.Fatalf("audit target = %q, want %q", got, want)
	}

	// A dashboard request leaves the target to the generic audit middleware.
	ctx, holder = auth.WithActorHolder(t.Context())
	req = httptest.NewRequestWithContext(ctx, http.MethodGet, "/servers/srv/files/list?path=/x", nil)
	if ok, _ := faServe(t, h, req, reader); !ok {
		t.Fatal("dashboard reader refused")
	}
	if got := holder.Target(); got != "" {
		t.Fatalf("dashboard request set audit target %q", got)
	}
}

func TestListedStatAuthorizesTheCurrentUIDAndPath(t *testing.T) {
	store := migratedStore(t)
	target := access.Target{Cluster: scope.DefaultCluster, RegistrationUID: "cluster-id",
		Namespace: scope.DefaultNamespace, NamespaceUID: "ns-id", Name: "srv", UID: "server-id"}
	user := faBare(9)
	const grants = `[{"action":"server.view"},{"action":"sftp.connect"},
		{"action":"files.list","selectors":[{"mode":"subtree","path":"."}]},
		{"action":"files.stat","selectors":[{"mode":"exact","path":"notes"}]}]`
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := store.DB.ExecContext(t.Context(), q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO roles(name) VALUES ('assigned-only')")
	exec("INSERT INTO users(id,username,role) VALUES (9,'alex','assigned-only')")
	exec(`INSERT INTO server_access_memberships(user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants)
		VALUES(9,?,?,'srv','cluster-id','ns-id','server-id',?)`, target.Cluster, target.Namespace, grants)
	call := func(query string, sftp bool, want int) {
		t.Helper()
		ctx := auth.WithUser(t.Context(), user)
		if sftp {
			ctx = auth.WithSFTPCaller(ctx, auth.SFTPCaller{SessionID: 4, Cluster: target.Cluster})
		}
		snapshot, err := access.Load(ctx, store, user.ID, target)
		if err != nil {
			t.Fatal(err)
		}
		ctx = access.WithRuntime(ctx, &access.Runtime{Store: store})
		ctx = access.WithBinding(ctx, access.Binding{Server: access.Server{Target: target}, Snapshot: snapshot})
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/servers/srv/files/stat?"+query, nil)
		rec := httptest.NewRecorder()
		next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
		serveFileRoute(rec, req, next, nil, nil, user, FileStat, "srv")
		if rec.Code != want || want == http.StatusNoContent && rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("stat %s (sftp=%t): got %d %s, want %d", query, sftp, rec.Code, rec.Body, want)
		}
	}
	const listed = "expectedUID=server-id&listed=1&path=/notes"
	call(listed, true, http.StatusNoContent)
	call(listed, false, http.StatusOK)
	call("expectedUID=server-id&path=/notes", true, http.StatusOK)
	call("expectedUID=server-id&listed=1&path=/other", true, http.StatusForbidden)
	call("expectedUID=old&listed=1&path=/notes", true, http.StatusForbidden)
	call("path=/notes", true, http.StatusForbidden)
	call(listed+"&expectedUID=server-id", true, http.StatusForbidden)
	call(listed+"&intent=&intent=read", true, http.StatusForbidden)
	call(listed+"&path=/other", true, http.StatusForbidden)
	call(listed+"&intent=read", true, http.StatusForbidden)
	exec(`UPDATE server_access_memberships SET grants='[{"action":"server.view"},{"action":"sftp.connect"},
		{"action":"files.list","selectors":[{"mode":"subtree","path":"."}]}]' WHERE user_id=9`)
	call(listed, true, http.StatusForbidden)
}

func TestSelectedFileEffectsPrecedeDispatch(t *testing.T) {
	store := migratedStore(t)
	user := faBare(9)
	target := access.Target{Cluster: scope.DefaultCluster, RegistrationUID: "cluster-id",
		Namespace: scope.DefaultNamespace, NamespaceUID: "ns-id", Name: "srv", UID: "server-id"}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := store.DB.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO roles(name) VALUES ('assigned-only')")
	exec("INSERT INTO users(id,username,role) VALUES (9,'alex','assigned-only')")
	grants := []sa.Grant{{Action: "server.view"}, {Action: "sftp.connect"}}
	for _, verb := range strings.Fields("archiveCreate archiveDownload download read upload delete list write rename create mkdir") {
		grants = append(grants, sa.Grant{Action: "files." + verb, Selectors: []sa.Selector{{Mode: "subtree", Path: "world"}}})
	}
	raw, err := json.Marshal(grants)
	if err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO server_access_memberships(user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants)
		VALUES(9,?,?,'srv','cluster-id','ns-id','server-id',?)`, target.Cluster, target.Namespace, string(raw))
	block := func(verb, loc, mode string) {
		t.Helper()
		entry, err := json.Marshal([]sa.Selector{{Mode: mode, Path: loc}})
		if err != nil {
			t.Fatal(err)
		}
		exec(`INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,action,selectors)
			VALUES(?,9,?,'cluster-id',?,'ns-id',?,?)`, verb+"-"+loc, target.Cluster, target.Namespace, "files."+verb, string(entry))
	}
	bind := func(request string, sftp bool, want int) context.Context {
		t.Helper()
		method, url, _ := strings.Cut(request, " ")
		ctx := auth.WithUser(t.Context(), user)
		if sftp {
			ctx = auth.WithSFTPCaller(ctx, auth.SFTPCaller{SessionID: 4, Cluster: target.Cluster})
			url += "&expectedUID=server-id"
		}
		snapshot, err := access.Load(ctx, store, user.ID, target)
		if err != nil {
			t.Fatal(err)
		}
		ctx = access.WithRuntime(ctx, &access.Runtime{Store: store})
		ctx = access.WithBinding(ctx, access.Binding{Server: access.Server{Target: target}, Snapshot: snapshot})
		req := httptest.NewRequestWithContext(ctx, method, "/servers/srv/files/"+url, nil)
		if sftp {
			req.Header.Set("Authorization", "Bearer "+auth.SFTPSessionTokenPrefix+"file-tests")
		}
		action, server, ok := FileActionForRoute(method, req.URL.Path)
		if !ok {
			t.Fatalf("unknown file route %s", request)
		}
		var bound context.Context
		rec := httptest.NewRecorder()
		next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			bound = r.Context()
			w.WriteHeader(http.StatusOK)
		})
		serveFileRoute(rec, req, next, nil, nil, user, action, server)
		if rec.Code != want || (bound != nil) != (want == http.StatusOK) {
			t.Fatalf("%s (sftp=%t): got %d, dispatched=%t, want %d", request, sftp, rec.Code, bound != nil, want)
		}
		return bound
	}
	const archive = "archive?path=world/public&path=world/private"
	const create = "POST " + archive + "&dest=world/backup.zip"
	const download = "GET " + archive
	bind(download, false, http.StatusOK)
	bind(create, false, http.StatusOK)
	for _, request := range []string{
		"POST editopen?path=world/private&existing=true&keep=true",
		"GET editread?path=world/private&id=one&offset=0&length=5",
		"PUT editwrite?path=world/private&id=one&offset=5",
		"GET editstat?path=world/private&id=one",
		"POST edittruncate?path=world/private&id=one&size=1",
		"POST editsync?path=world/private&id=one",
		"POST editcommit?path=world/private&id=one",
		"DELETE editabort?path=world/private&id=one",
	} {
		bind(request, true, http.StatusOK)
	}
	for _, request := range []string{
		"POST editopen?path=outside", "POST editcommit?path=outside&id=one",
		"POST setattr?path=world/private&size=0", "POST chown?path=world/public&uid=1",
		"POST link?path=world/public&target=outside", "POST symlink?path=world/public&target=private",
		"GET statfs?path=world/public&intent=read", "GET readlink?path=world/private&intent=write",
	} {
		bind(request, true, http.StatusForbidden)
	}
	block("download", "world/private", "exact")
	bind("GET editread?path=world/private&id=one&offset=0&length=5", true, http.StatusForbidden)
	bind(download, false, http.StatusForbidden)
	bind(create, false, http.StatusOK)
	block("read", "world/private", "exact")
	bind("POST editopen?path=world/private&existing=true", true, http.StatusForbidden)
	bind("POST editopen?path=world/private&excl=true", true, http.StatusOK)
	bind(create, false, http.StatusForbidden)
	bind("POST archive?path=world/public&dest=other", false, http.StatusForbidden)
	bind("POST archive?path=world/public&dest=world/backup.zip", false, http.StatusOK)
	const stream = "PUT stream?path=world/private"
	bind(stream, true, http.StatusOK) // can still create
	bind(stream+"&offset=0", true, http.StatusOK)
	bind(stream+"&offset=1", true, http.StatusForbidden)
	bind(stream+"&offset=0&offset=1", true, http.StatusForbidden)
	bind("PUT stream?path=world/public&offset=1", true, http.StatusOK)
	block("create", "world/private", "exact")
	bind(stream, true, http.StatusForbidden)
	bind(stream, false, http.StatusForbidden)
	bind("PUT stream?path=world/public", true, http.StatusOK)
	block("upload", "world/public", "exact")
	bind("POST editopen?path=world/public", true, http.StatusForbidden)
	bind("PUT editwrite?path=world/public&id=one&offset=0", true, http.StatusForbidden)
	bind("POST editcommit?path=world/public&id=one", true, http.StatusForbidden)
	bind("PUT stream?path=world/public", true, http.StatusForbidden)
	block("create", "world/archive", "subtree")
	bind("POST upload?path=world/archive", false, http.StatusOK) // can still overwrite
	block("read", "world/archive", "subtree")
	bind("POST upload?path=world/archive", false, http.StatusForbidden)
	block("list", "world/private", "subtree")
	bind("DELETE delete?path=world/private", false, http.StatusForbidden)
	bind("DELETE delete?path=world/public", false, http.StatusOK)

	ctx := bind("POST rename", false, http.StatusOK)
	files := NewFileAccess(nil, nil)
	selected := faTarget()
	selected.Paths = []string{"world/public", "world/new"}
	if err := files.Allow(ctx, user, FileRename, selected); err != nil {
		t.Fatal(err)
	}
	for _, paths := range [][]string{{"world/private", "world/new"}, {"world/public", "world/private"}, {"world/public", "other"}, {"world/public", "/"}} {
		invalid := selected
		invalid.Paths = paths
		if err := files.Allow(ctx, user, FileRename, invalid); !errors.Is(err, ErrFileAccessDenied) {
			t.Errorf("rename %v returned %v", paths, err)
		}
	}
	directory := faTarget()
	directory.Paths = []string{"world"}
	names := []string{"private", "public", "../other"}
	visible, err := files.FilterEntries(ctx, user, directory, names)
	if err != nil || !slices.Equal(visible, []string{"public"}) {
		t.Fatalf("visible entries = %v, %v", visible, err)
	}
	for _, changed := range []FileTarget{
		{Cluster: "wrong", Namespace: target.Namespace, Server: target.Name},
		{Cluster: target.Cluster, Namespace: "wrong", Server: target.Name},
		{Cluster: target.Cluster, Namespace: target.Namespace, Server: "other"},
	} {
		changed.Paths = directory.Paths
		if _, err := files.FilterEntries(ctx, user, changed, names); !errors.Is(err, ErrFileAccessDenied) {
			t.Errorf("listing %v returned %v", changed, err)
		}
	}
	for _, stranger := range []*auth.User{nil, faBare(10)} {
		if err := files.Allow(ctx, stranger, FileRename, selected); !errors.Is(err, ErrFileAccessDenied) {
			t.Errorf("reused rename policy for %v: %v", stranger, err)
		}
	}
}

func TestVisibleServers_ListerErrorDeletedAndNamespaceOrder(t *testing.T) {
	reader := func(ns string) *auth.User { return faUser(1, faLocal, ns, "servers:read") }

	failing := &faFailingLister{faFakeCluster: *faFixture()}
	files := NewFileAccess(failing, failing)
	if _, err := files.VisibleServers(t.Context(), reader(scope.DefaultNamespace), faLocal); err == nil {
		t.Fatal("VisibleServers swallowed the lister error")
	}

	orig := scope.AllowedNamespaces
	scope.AllowedNamespaces = []string{scope.DefaultNamespace, "zz-extra"}
	t.Cleanup(func() { scope.AllowedNamespaces = orig })

	gone := faServer(scope.DefaultNamespace, "gone", 1, "")
	now := metav1.NewTime(time.Now())
	gone.SetDeletionTimestamp(&now)
	fetch := faCluster([]string{faLocal},
		faServer("zz-extra", "alpha", 1, ""),
		faServer(scope.DefaultNamespace, "beta", 1, ""),
		gone,
	)
	user := &auth.User{ID: 1, Username: "user1", Perms: map[string]map[string]map[string]struct{}{
		faLocal: {
			scope.DefaultNamespace: {"servers:read": {}},
			"zz-extra":             {"servers:read": {}},
		},
	}}
	refs, err := NewFileAccess(fetch, fetch).VisibleServers(t.Context(), user, faLocal)
	if err != nil {
		t.Fatalf("VisibleServers: %v", err)
	}
	if len(refs) != 2 || refs[0].Name != "beta" || refs[1].Name != "alpha" {
		t.Fatalf("refs = %+v, want beta (default namespace) then alpha, deleted server hidden", refs)
	}
}
