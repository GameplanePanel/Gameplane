package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"github.com/go-chi/chi/v5"
)

// Keep the SFTP bearer from the transfer test. Grant a server role on the
// surviving sibling and exercise the real authentication and dispatch policy.
// Stop at the agent boundary, where handles and actual file types take over.
func checkSFTPFileRoutes(t *testing.T, env sftpLoginEnv, cluster string, userID int64, token string) {
	t.Helper()
	const ns = scope.DefaultNamespace
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := env.store.DB.ExecContext(t.Context(), stmt, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO server_access_member_roles(user_id,registration_uid,namespace_uid,server_uid,role_id)
		VALUES (?,?,?,'uid-sibling',?)`, userID, cluster+"-generation", "uid-"+ns, sa.Administrator)

	router := chi.NewRouter()
	router.Use(env.sessions.Authenticate, env.sessions.SFTPSessionGuard, rbac.MiddlewareWithServerAccess(env.files.Runtime, env.files))
	router.HandleFunc("/servers/{name}/files/{op}", func(w http.ResponseWriter, req *http.Request) {
		policy, ok := rbac.BoundFilePolicy(req.Context())
		op := chi.URLParam(req, "op")
		if !ok || policy.UID != "uid-sibling" || scope.RequestedCluster(req) != cluster {
			t.Fatalf("%s reached dispatch with the wrong server or registration", op)
		}
		if strings.HasPrefix(op, "edit") != (policy.EditOwner != "") {
			t.Fatalf("%s edit credential binding", op)
		}
		wire, err := policy.Encode()
		if err != nil {
			t.Fatalf("%s policy: %v", op, err)
		}
		sent, err := sa.DecodeFilePolicy(wire)
		if err != nil || !sent.AllowsFileRequest(op, req.URL.Query()) {
			t.Fatalf("%s dispatch and agent policy disagree: %v", op, err)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	call := func(method, op, query string, want int) {
		t.Helper()
		target := "/servers/sibling/files/" + op + "?namespace=" + ns + "&path=review/file" + query
		req := httptest.NewRequestWithContext(t.Context(), method, target, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s%s: status %d, want %d", method, op, query, w.Code, want)
		}
	}
	const pin = "&expectedUID=uid-sibling"
	// Mixing direct selectors with a named role is invalid. The live policy
	// must reject the inconsistent membership before dispatching any request.
	call("GET", "list", pin, http.StatusServiceUnavailable)
	exec(`UPDATE server_access_memberships SET grants='[]' WHERE user_id=? AND
		registration_uid=? AND namespace_uid=? AND server_uid='uid-sibling'`, userID, cluster+"-generation", "uid-"+ns)

	for _, tc := range []struct{ method, op, query, block string }{
		{"GET", "list", "", "list"},
		{"GET", "stat", "", "stat"},
		{"GET", "download", "", "download"},
		{"GET", "statfs", "", "stat"},
		{"GET", "readlink", "", "stat"},
		{"GET", "editread", "&id=one", "download"},
		{"GET", "editstat", "&id=one", "upload"},
		{"POST", "mkdir", "", "mkdir"},
		{"POST", "rename", "", "rename"},
		{"POST", "chown", "", "write"},
		{"POST", "setattr", "", "read"},
		{"POST", "symlink", "&target=other", "create"},
		{"POST", "link", "&target=other", "download"},
		{"POST", "editopen", "&existing=true", "write"},
		{"POST", "edittruncate", "&id=one", "upload"},
		{"POST", "editsync", "&id=one", "upload"},
		{"POST", "editcommit", "&id=one", "upload"},
		{"PUT", "stream", "&offset=1", "read"},
		{"PUT", "editwrite", "&id=one&offset=0", "upload"},
		{"DELETE", "delete", "&type=file", "delete"},
		{"DELETE", "editabort", "&id=one", "upload"},
	} {
		call(tc.method, tc.op, tc.query+pin, http.StatusNoContent)
		for _, bad := range []string{"", "&expectedUID=old", pin + pin} {
			call(tc.method, tc.op, tc.query+bad, http.StatusForbidden)
		}
		exec(`INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
			VALUES('route',?,?,?,?,?,'sibling','uid-sibling',?,'[]')`, userID, cluster, cluster+"-generation", ns, "uid-"+ns, "files."+tc.block)
		call(tc.method, tc.op, tc.query+pin, http.StatusForbidden)
		exec("DELETE FROM access_blocks WHERE id='route'")
	}
	for _, other := range []struct{ method, op string }{
		{"GET", "review"}, {"GET", "read"}, {"GET", "archive"}, {"POST", "archive"},
		{"POST", "upload"}, {"POST", "create"}, {"POST", "write"}, {"GET", "ready"},
	} {
		call(other.method, other.op, pin, http.StatusForbidden)
	}
}
