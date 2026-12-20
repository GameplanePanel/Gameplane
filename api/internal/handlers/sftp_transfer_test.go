package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestSFTPTransferRevalidatesLiveBlocks(t *testing.T) {
	exerciseSFTPTransferBlocks(t, newTestStore)
}

func exerciseSFTPTransferBlocks(t *testing.T, open func(*testing.T) *db.Store) {
	t.Helper()
	for _, cluster := range []string{"local", "remote"} {
		t.Run(cluster, func(t *testing.T) {
			checkSFTPTransferBlocks(t, open(t), cluster)
		})
	}
}

func checkSFTPTransferBlocks(t *testing.T, store *db.Store, cluster string) {
	t.Helper()
	auth.SetFastHashParams(t)
	ctx := t.Context()
	reg := bindingTestRegistry()
	k, _ := reg.Get(cluster)
	const ns = scope.DefaultNamespace
	servers := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns)
	create := func(ctx context.Context, name, uid string) {
		t.Helper()
		obj := fleetObject("GameServer", ns, name, uid)
		obj.SetResourceVersion("1")
		if _, err := servers.Create(ctx, obj, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	exec := func(ctx context.Context, query string, args ...any) {
		t.Helper()
		if _, err := store.DB.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	sessions := auth.NewSessionStore(store)
	sessions.SetWorkloadPolicy(reg, rbac.WorkloadPermissionAllowed)
	service, raw, err := sessions.CreateSFTPServiceToken(ctx, cluster)
	if err != nil {
		t.Fatal(err)
	}
	files := rbac.NewFileAccess(reg, reg)
	files.Runtime = &access.Runtime{Registry: reg, Store: store}
	env := sftpLoginEnv{store: store, sessions: sessions, files: files, aud: audit.New(store), svcID: service.ID, svcRaw: raw}
	user, id := env.seedUser(t, "x")
	pgBind(t, store, id, assignedServersOnly)
	const grants = `[{"action":"server.view"},{"action":"sftp.connect"},
        {"action":"files.list","selectors":[{"path":"review","mode":"subtree"},{"path":"out/moved","mode":"exact"}]},
        {"action":"files.rename","selectors":[{"path":"review/file","mode":"exact"},{"path":"out/moved","mode":"exact"}]},
        {"action":"files.delete","selectors":[{"path":"review/file","mode":"exact"}]},
        {"action":"files.create","selectors":[{"path":"out/moved","mode":"exact"}]},
        {"action":"files.stat","selectors":[{"path":"review/file","mode":"exact"}]},
        {"action":"files.read","selectors":[{"path":"review","mode":"subtree"}]},
        {"action":"files.download","selectors":[{"path":"review","mode":"subtree"}]}]`
	for _, name := range []string{"arena", "sibling"} {
		create(ctx, name, "uid-"+name)
		exec(ctx, `INSERT INTO server_access_memberships(user_id,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,grants)
            VALUES(?,?,?,?,?,?,?,?)`, id, cluster, cluster+"-generation", ns, "uid-"+ns, name, "uid-"+name, grants)
	}
	pw, err := sessions.GenerateAndStoreSFTPPassword(ctx, id, 24)
	if err != nil {
		t.Fatal(err)
	}
	login := env.login(t, sftpLoginRouter(env), map[string]any{"username": user, "password": pw})
	var result sftpLoginResp
	if err := json.Unmarshal(login.Body.Bytes(), &result); err != nil || login.Code != http.StatusOK || result.SessionToken == "" {
		t.Fatalf("SFTP login: status %d, err %v", login.Code, err)
	}
	cookie, csrf, err := sessions.Create(ctx, id)
	if err != nil {
		t.Fatal(err)
	}

	// Keep both credentials active across changes. Only the final byte source
	// is a stand-in. The mounted session and UID policy checks run on each tick.
	download := func(server, path string, sftp bool, want int, change func(context.Context)) {
		t.Helper()
		r := chi.NewRouter()
		r.Use(sessions.Authenticate, sessions.SFTPSessionGuard, rbac.MiddlewareWithServerAccess(files.Runtime, files))
		active := make(chan struct{}, 1)
		denied := make(chan struct{})
		if change != nil {
			valid := rbac.StreamGrantValidator(reg)
			r.Use(sessions.RevalidateStreams(func(*http.Request) bool { return true }, 250*time.Millisecond, func(ctx context.Context, uid int64) bool {
				ok := valid(ctx, uid)
				if ok {
					select {
					case active <- struct{}{}:
					default:
					}
				} else {
					close(denied)
				}
				return ok
			}))
		}
		dispatched := false
		r.Get("/servers/{name}/files/download", func(w http.ResponseWriter, req *http.Request) {
			dispatched = true
			policy, ok := rbac.BoundFilePolicy(req.Context())
			if !ok || policy.UID != "uid-"+server || scope.RequestedCluster(req) != cluster || want != http.StatusOK {
				t.Fatalf("unexpected dispatch for %s on %s, bound UID %q", server, cluster, policy.UID)
			}
			w.WriteHeader(http.StatusOK)
			if change == nil {
				return
			}
			select {
			case <-active:
			case <-req.Context().Done():
				t.Fatal("unchanged transfer was canceled")
			case <-time.After(5 * time.Second):
				t.Fatal("transfer did not revalidate")
			}
			change(context.WithoutCancel(req.Context()))
			select {
			case <-req.Context().Done():
			case <-time.After(5 * time.Second):
				t.Fatal("transfer outlived the five-second revocation window")
			}
			select {
			case <-denied:
			default:
				t.Fatal("transfer ended without a grant denial")
			}
		})
		url := "/servers/" + server + "/files/download?namespace=" + ns + "&path=" + path
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if sftp {
			req.Header.Set("Authorization", "Bearer "+result.SessionToken)
			req.URL.RawQuery += "&expectedUID=uid-" + server
		} else {
			req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: cookie})
			req.URL.RawQuery += "&cluster=" + cluster
		}
		rr := httptest.NewRecorder()
		r.ServeHTTP(rr, req)
		if rr.Code != want || dispatched != (want == http.StatusOK) {
			t.Fatalf("download %s/%s SFTP=%t dispatch=%t status %d, want %d", server, path, sftp, dispatched, rr.Code, want)
		}
	}

	const file = "review/file"
	preview := transferPreview(t, env, reg, cluster, cookie, csrf, result.SessionToken)
	preview(access.Permitted, access.Permitted, access.Permitted, access.Permitted)
	// A Block on the destination's underlying effect reaches both transports.
	exec(ctx, `INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
		VALUES('move-block',?,?,?,?,?,'arena','uid-arena','files.create','[{"path":"out/moved","mode":"exact"}]')`, id, cluster, cluster+"-generation", ns, "uid-"+ns)
	preview(access.Permitted, access.Permitted, access.Permitted, access.Denied)
	exec(ctx, "DELETE FROM access_blocks WHERE id='move-block'")
	download("arena", "private/file", true, http.StatusForbidden, nil)
	download("arena", file, false, http.StatusOK, nil)
	for _, action := range []string{"sftp.connect", "files.download", "server.view", "replacement"} {
		t.Logf("changing %s during active SFTP transfer", action)
		download("arena", file, true, http.StatusOK, func(ctx context.Context) {
			if action == "replacement" {
				if err := servers.Delete(ctx, "arena", metav1.DeleteOptions{}); err != nil {
					t.Fatal(err)
				}
				create(ctx, "arena", "new-uid")
				return
			}
			selectors := "[]"
			if action == "files.download" {
				selectors = `[{"path":"review/file","mode":"exact"}]`
			}
			exec(ctx, `INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
                VALUES('transfer-block',?,?,?,?,?,'arena','uid-arena',?,?)`, id, cluster, cluster+"-generation", ns, "uid-"+ns, action, selectors)
		})
		want := http.StatusNotFound
		if action == "sftp.connect" || action == "files.download" {
			want = http.StatusForbidden
		}
		download("arena", file, true, want, nil)
		if action == "sftp.connect" {
			want = http.StatusOK
		}
		download("arena", file, false, want, nil)
		if action == "files.download" {
			download("arena", "review/other", true, http.StatusOK, nil)
		}
		switch action {
		case "sftp.connect":
			preview(access.Denied, access.Permitted, access.Denied, access.Permitted)
		case "files.download":
			preview(access.Permitted, access.Denied, access.Denied, access.Permitted)
		default:
			preview("", "", "", "")
		}
		download("sibling", file, true, http.StatusOK, nil)
		exec(ctx, "DELETE FROM access_blocks WHERE id='transfer-block'")
	}
	t.Run("file-routes", func(t *testing.T) {
		checkSFTPFileRoutes(t, env, cluster, id, result.SessionToken)
	})
}

// Compare the dashboard's operation preview with both transports. A nonmember
// cannot preview a hidden target, even with its old name and UID.
func transferPreview(t *testing.T, env sftpLoginEnv, reg *kube.Registry, cluster, cookie, csrf, session string) func(string, string, string, string) {
	t.Helper()
	r := chi.NewRouter()
	r.Use(env.sessions.Authenticate, env.sessions.SFTPSessionGuard, rbac.MiddlewareWithServerAccess(env.files.Runtime, env.files))
	MountServerSettings(r, reg, nil)
	post := func(body string, sftp bool) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/servers/arena/access/preview?cluster="+cluster, strings.NewReader(body))
		if sftp {
			req.Header.Set("Authorization", "Bearer "+session)
		} else {
			req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: cookie})
			req.Header.Set("X-Gameplane-CSRF", csrf)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	return func(connect, dashboard, ssh, move string) {
		t.Helper()
		sshMove := move
		if connect != access.Permitted {
			sshMove = connect
		}
		proposal := func(kind, to string, overwrite bool) map[string]any {
			return map[string]any{"kind": kind, "to": to, "overwrite": overwrite}
		}
		selected := proposal("file", "out/moved", false)
		checks := []struct {
			action, transport, operation string
			value                        any
			want                         string
		}{
			{"sftp.connect", "SFTP", "target login", nil, connect},
			{"files.download", "HTTP", "GET /servers/{name}/files/download", "file", dashboard},
			{"files.stat", "HTTP", "GET /servers/{name}/files/stat", nil, access.Permitted},
			{"files.stat", "SFTP", "stat", nil, connect},
			{"files.download", "SFTP", "open for read", nil, ssh},
			{"files.read", "SFTP", "open for read", nil, ssh},
			{"files.stat", "SFTP", "statvfs", nil, access.Unavailable},
			{"files.stat", "HTTP", "GET /servers/{name}/files/statfs", "file", access.Denied},
			{"files.read", "HTTP", "POST /servers/{name}/files/chown", "file", access.Unavailable},
			{"files.read", "SFTP", "setstat", nil, access.Unavailable},
			{"files.rename", "HTTP", "POST /servers/{name}/files/rename", selected, move},
			{"files.rename", "SFTP", "rename", selected, sshMove},
			{"files.rename", "SFTP", "rename", proposal("file", "out/moved", true), access.Denied},
			{"files.rename", "SFTP", "rename", proposal("file", "out/sibling", false), access.Denied},
			{"files.rename", "SFTP", "rename", proposal("directory", "out/moved", false), access.Denied},
			{"files.rename", "SFTP", "rename", "file", access.Unavailable},
			{"files.rename", "SFTP", "rename", map[string]any{"kind": "file", "to": "out/moved"}, access.Unavailable},
			{"files.rename", "SFTP", "rename", map[string]any{"kind": "file", "to": "out/moved", "overwrite": false, "extra": true}, access.Unavailable},
		}
		requests := make([]map[string]any, 0, len(checks))
		for _, test := range checks {
			rq := map[string]any{
				"action":    test.action,
				"operation": map[string]string{"transport": test.transport, "name": test.operation},
			}
			if test.action != "sftp.connect" {
				rq["selector"] = map[string]string{"path": "review/file", "mode": "exact"}
			}
			if test.value != nil {
				rq["value"] = test.value
			}
			requests = append(requests, rq)
		}
		body, err := json.Marshal(map[string]any{"expectedUid": "uid-arena", "requests": requests})
		if err != nil {
			t.Fatal(err)
		}
		if rec := post(string(body), true); rec.Code != http.StatusForbidden {
			t.Fatalf("SFTP session reached dashboard preview: %d", rec.Code)
		}
		rec := post(string(body), false)
		if connect == "" {
			if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "review/file") {
				t.Fatalf("hidden server preview: %d %s", rec.Code, rec.Body)
			}
			return
		}
		var got []access.Decision
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK || len(got) != len(checks) {
			t.Fatalf("file preview: %d %s", rec.Code, rec.Body)
		}
		for i, d := range got {
			test := checks[i]
			if d.Status != test.want || d.Request.Action != test.action || d.Request.Operation.Name != test.operation ||
				d.Request.Operation.Transport != test.transport || len(d.Blocks)+len(d.Grants)+len(d.Needed) != 0 {
				t.Fatalf("preview of %+v = %+v, want %s without privileged policy metadata", test, d, test.want)
			}
		}
	}
}
