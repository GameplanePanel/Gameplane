package handlers

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/gatewayprotocol"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
)

type archiveTestGateway struct{ worker *httptest.Server }

func (g archiveTestGateway) BackupExportDownload(ctx context.Context, target gatewayprotocol.BackupExportTarget, _ http.Header) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.worker.URL+"/"+target.ExportUID, nil)
	if err != nil {
		return nil, err
	}
	return g.worker.Client().Do(req)
}

func TestExportRevocationClosesWorkerAndRefusesReopen(t *testing.T) {
	for _, scenario := range []struct{ cluster, change string }{
		{"local", "download-block"}, {"remote", "download-block"},
		{"local", "view-block"}, {"remote", "view-block"},
		{"local", "replacement"}, {"remote", "replacement"},
	} {
		cluster := scenario.cluster
		t.Run(cluster+"/"+scenario.change, func(t *testing.T) {
			ctx := t.Context()
			const ns = scope.DefaultNamespace
			uid := cluster + "-registration"
			store, err := db.Open(ctx, "sqlite", filepath.Join(t.TempDir(), "archive.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = store.Close() }()
			if err := store.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			exec := func(sql string, args ...any) {
				t.Helper()
				if _, err := store.DB.ExecContext(ctx, sql, args...); err != nil {
					t.Fatal(err)
				}
			}
			exec("INSERT INTO roles(name) VALUES('archive-reader')")
			exec("INSERT INTO users(id,username,role) VALUES(67,'archive-reader','archive-reader')")
			exec(`INSERT INTO server_access_memberships(user_id,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,grants)
				VALUES(67,?,?,?,'ns-uid','alpha','server-uid',?)`, cluster, uid, ns, `[{"action":"server.view"},{"action":"backups.view"},{"action":"backups.download"}]`)
			gs := backupMoreGameServer(false)
			backup := newBackupFixture("b1", "Succeeded", "")
			backup.SetAnnotations(map[string]string{access.RecoveryServerUID: string(gs.GetUID())})
			k := fakeRestoreClient(gs, backup)
			k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("create", "restores", restoreCreateReactor("Receiving", "archive-receiver", "", nil))
			k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("create", "backupexports", exportReactor("Ready", ""))
			for name, value := range map[string]string{metav1.NamespaceSystem: uid, ns: "ns-uid"} {
				if _, err := k.Typed.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID(value)}}, metav1.CreateOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			reg := kube.NewRegistry("local")
			if cluster == "local" {
				reg.Set("local", k)
			} else {
				reg.Set("local", fleetTestClient(fleetObject("Cluster", "", cluster, uid)))
				reg.SetWithUID(cluster, types.UID(uid), k)
			}
			workerClosed := make(chan struct{})
			worker := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPut {
					_, _ = io.Copy(io.Discard, r.Body)
					w.WriteHeader(http.StatusOK)
					return
				}
				w.Header().Set("Content-Type", "application/gzip")
				_, _ = io.WriteString(w, "part")
				w.(http.Flusher).Flush()
				<-r.Context().Done()
				close(workerClosed)
			}))
			defer worker.Close()
			h := newBackupArchiveHandler(reg, audit.New(store), BackupArchiveConfig{MaxConcurrentExports: 2})
			h.tlsClient = worker.Client()
			h.exportURL = func(_ backupExportHost, _ string) *url.URL { u, _ := url.Parse(worker.URL); return u }
			h.gateway = archiveTestGateway{worker}
			h.uploadURL = h.exportURL
			h.uploads = &fakeRestoreUploadGateway{}
			h.pollInterval = 5 * time.Millisecond
			sessions := auth.NewSessionStore(store)
			token, csrf, err := sessions.Create(ctx, 67)
			if err != nil {
				t.Fatal(err)
			}
			r := chi.NewRouter()
			r.Use(sessions.Authenticate)
			r.Use(rbac.MiddlewareWithServerAccess(&access.Runtime{Registry: reg, Store: store}, rbac.NewFileAccess(reg, reg)))
			r.Use(sessions.RevalidateStreams(func(req *http.Request) bool { return strings.HasSuffix(req.URL.Path, ":download") }, 100*time.Millisecond, rbac.StreamGrantValidator(reg)))
			r.Get("/backups/{name}:download", h.download)
			r.Post("/restores:upload", h.upload)
			r.Post("/restores/{name}:confirm", h.confirm)
			MountResources(r, reg, store)
			MountServerSettings(r, reg, nil)
			if scenario.change == "download-block" {
				archiveDuties(t, r, store, k, cluster, uid)
			}
			panel := httptest.NewServer(r)
			defer panel.Close()
			start := func() *http.Response {
				t.Helper()
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, panel.URL+"/backups/b1:download?cluster="+cluster, nil)
				if err != nil {
					t.Fatal(err)
				}
				req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: token})
				resp, err := panel.Client().Do(req)
				if err != nil {
					t.Fatal(err)
				}
				return resp
			}
			previewDownload := func(wantStatus int, want string) {
				t.Helper()
				req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/servers/alpha/access/preview?cluster="+cluster, strings.NewReader(`{"requests":[{"action":"backups.download","operation":{"transport":"HTTP","name":"GET /backups/{name}:download"},"resource":{"name":"b1","uid":"backup-uid-1"}}]}`))
				req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: token})
				req.Header.Set("X-Gameplane-CSRF", csrf)
				resp := httptest.NewRecorder()
				r.ServeHTTP(resp, req)
				if resp.Code != wantStatus || (want != "" && !strings.Contains(resp.Body.String(), `"status":"`+want+`"`)) {
					t.Fatalf("download preview: %d %s, want %d %s", resp.Code, resp.Body, wantStatus, want)
				}
			}
			previewDownload(http.StatusOK, access.Permitted)
			stream := start()
			defer func() { _ = stream.Body.Close() }()
			prefix := make([]byte, 4)
			if stream.StatusCode != http.StatusOK {
				msg, _ := io.ReadAll(stream.Body)
				t.Fatalf("open export: %d %s", stream.StatusCode, msg)
			}
			if _, err := io.ReadFull(stream.Body, prefix); err != nil || string(prefix) != "part" {
				t.Fatalf("export first bytes: %q %v", prefix, err)
			}
			want := http.StatusNotFound
			switch scenario.change {
			case "download-block":
				want = http.StatusForbidden
				exec(`INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,action,selectors)
					VALUES('export-block',67,?,?,?,'ns-uid','backups.download','[]')`, cluster, uid, ns)
				previewDownload(http.StatusOK, access.Denied)
			case "view-block":
				exec(`INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
					VALUES('view-block',67,?,?,?,'ns-uid','alpha','server-uid','server.view','[]')`, cluster, uid, ns)
				previewDownload(http.StatusNotFound, "")
			case "replacement":
				servers := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns)
				if err := servers.Delete(ctx, gs.GetName(), metav1.DeleteOptions{}); err != nil {
					t.Fatal(err)
				}
				replacement := gs.DeepCopy()
				replacement.SetUID("replacement")
				if _, err := servers.Create(ctx, replacement, metav1.CreateOptions{}); err != nil {
					t.Fatal(err)
				}
				previewDownload(http.StatusNotFound, "")
			}
			select {
			case <-workerClosed:
			case <-time.After(5 * time.Second):
				t.Fatal("upstream archive stream outlived revocation deadline")
			}
			if remaining, err := io.ReadAll(stream.Body); err == nil || len(remaining) != 0 {
				t.Fatalf("export was reported as complete after revocation: %q %v", remaining, err)
			}
			reopen := start()
			defer func() { _ = reopen.Body.Close() }()
			if reopen.StatusCode != want {
				t.Fatalf("reopened export: %d, want %d", reopen.StatusCode, want)
			}
		})
	}
}
