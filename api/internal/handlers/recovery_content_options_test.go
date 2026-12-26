package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func TestRecoveryOptionsAndContentChangesUseCurrentServer(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t)
	reg := bindingTestRegistry()
	k, _ := reg.Get("remote")
	ns := scope.DefaultNamespace
	user := seedUser(t, store, "content-helper", "@assigned-servers-only", "")
	server := fleetObject("GameServer", ns, "survival", "server-uid")
	server.Object["spec"] = map[string]any{"templateRef": map[string]any{"name": "id-game"}, "mods": map[string]any{"ids": []any{map[string]any{"id": "existing"}}}}
	tmpl := fleetObject("GameTemplate", "", "id-game", "template-uid")
	tmpl.Object["spec"] = map[string]any{"capabilities": map[string]any{"mods": map[string]any{"idList": map[string]any{"env": "MODS"}}}}
	if _, err := k.Dynamic.Resource(kube.GVRs["templates"]).Create(ctx, tmpl, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Create(ctx, server, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"available", "sibling"} {
		secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, UID: types.UID("uid-" + name), Labels: map[string]string{destinationLabel: "true"}}, Data: map[string][]byte{"repo": []byte("s3:bucket/" + name), "password": []byte("private-repository")}}
		if _, err := k.Typed.CoreV1().Secrets(ns).Create(ctx, secret, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	rt := &access.Runtime{Registry: reg, Store: store}
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), &auth.User{ID: user, Username: "content-helper"})))
		})
	})
	r.Use(rbac.MiddlewareWithServerAccess(rt, rbac.NewFileAccess(reg, reg)))
	MountServerSettings(r, reg, nil)
	MountResources(r, reg, store)
	assignTo := func(name, uid string, actions ...string) {
		t.Helper()
		grants := []sa.Grant{{Action: "server.view"}}
		for _, action := range actions {
			grants = append(grants, sa.Grant{Action: action})
		}
		raw, err := json.Marshal(grants)
		if err != nil {
			t.Fatal(err)
		}
		_, err = store.DB.ExecContext(ctx, `INSERT INTO server_access_memberships(user_id,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,grants)
			VALUES(?,'remote','remote-generation',?,?,?,?,?) ON CONFLICT(user_id,registration_uid,namespace_uid,server_uid) DO UPDATE SET grants=excluded.grants`, user, ns, "uid-"+ns, name, uid, string(raw))
		if err != nil {
			t.Fatal(err)
		}
	}
	assign := func(actions ...string) {
		t.Helper()
		assignTo("survival", "server-uid", actions...)
	}
	query := "?cluster=remote&namespace=" + ns
	path := "/servers/survival/access/"
	assign("backups.view", "backups.create")
	options := do(t, r, "GET", path+"recovery-options"+query+"&expectedUid=server-uid", nil)
	if options.Code != 200 || strings.TrimSpace(options.Body.String()) != `["available"]` {
		t.Fatal(options.Code, options.Body.String())
	}
	if stale := do(t, r, "GET", path+"recovery-options"+query+"&expectedUid=replaced", nil); stale.Code != 404 {
		t.Fatal(stale.Code)
	}
	if ambiguous := do(t, r, "GET", path+"recovery-options"+query+"&expectedUid=server-uid&expectedUid=replaced", nil); ambiguous.Code != 404 {
		t.Fatal(ambiguous.Code)
	}
	// The current write must still match the server and archive reviewed by the browser.
	write := func(kind, name string, spec map[string]any, serverUID, backupUID string, want int) {
		t.Helper()
		resources := map[string]string{"Backup": "backups", "BackupSchedule": "schedules", "Restore": "restores"}
		obj := map[string]any{"apiVersion": "gameplane.local/v1alpha1", "kind": kind, "metadata": map[string]string{"name": name}, "spec": spec}
		body, err := json.Marshal(obj)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/"+resources[kind]+query, strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Gameplane-Server-UID", serverUID)
		if backupUID != "" {
			req.Header.Set("X-Gameplane-Backup-UID", backupUID)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %s: %d %s", kind, name, rec.Code, rec.Body)
		}
	}
	repo := map[string]any{"serverRef": map[string]any{"name": "survival"}, "repoRef": map[string]any{"name": "available", "key": "repo"}}
	write("Backup", "current-backup", repo, "previous-server", "", 403)
	write("Backup", "current-backup", repo, "server-uid", "", 201)
	assign("backups.view", "backups.create", "schedules.view", "schedules.create")
	repo["schedule"] = "0 1 * * *"
	write("BackupSchedule", "current-schedule", repo, "previous-server", "", 403)
	write("BackupSchedule", "current-schedule", repo, "server-uid", "", 201)
	archive := fleetObject("Backup", ns, "archive", "archive-uid")
	archive.Object["spec"] = map[string]any{"serverRef": map[string]any{"name": "survival"}, "repoRef": repo["repoRef"]}
	archive.Object["status"] = map[string]any{"phase": "Succeeded", "snapshotID": "stored-snapshot"}
	archive.SetAnnotations(map[string]string{access.RecoveryServerUID: "server-uid"})
	if _, err := k.Dynamic.Resource(kube.GVRs["backups"]).Namespace(ns).Create(ctx, archive, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	assign("backups.view", "restores.view", "restores.applyExisting")
	restore := map[string]any{"backupRef": map[string]any{"name": "archive"}, "serverRef": map[string]any{"name": "survival"}}
	write("Restore", "current-restore", restore, "server-uid", "archive-uid", 403)
	assign("backups.view", "backups.download", "restores.view", "restores.applyExisting")
	write("Restore", "current-restore", restore, "server-uid", "previous-archive", 403)
	write("Restore", "current-restore", restore, "previous-server", "archive-uid", 403)
	write("Restore", "current-restore", restore, "server-uid", "archive-uid", 201)
	// Download access on the destination cannot substitute for access to
	// the stored bytes on the source. The reverse must work without granting
	// downloads on the destination or restore authority on the source.
	destination := fleetObject("GameServer", ns, "staging", "staging-uid")
	if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Create(ctx, destination, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	restore["serverRef"] = map[string]any{"name": "staging"}
	assign("backups.view")
	assignTo("staging", "staging-uid", "backups.view", "backups.download", "restores.view", "restores.applyExisting")
	write("Restore", "copy-restore", restore, "staging-uid", "archive-uid", 403)
	assign("backups.view", "backups.download")
	assignTo("staging", "staging-uid", "restores.view", "restores.applyExisting")
	write("Restore", "copy-restore", restore, "staging-uid", "archive-uid", 201)
	assign("backups.view")
	if denied := do(t, r, "GET", path+"recovery-options"+query+"&expectedUid=server-uid", nil); denied.Code != 200 || strings.TrimSpace(denied.Body.String()) != "[]" {
		t.Fatal(denied.Code, denied.Body.String())
	}

	preview := func(after []ModID, want string) {
		t.Helper()
		body := map[string]any{"expectedUid": "server-uid", "requests": []previewRequest{{Action: "content.install", Operation: sa.Operation{Transport: "HTTP", Name: "PUT /servers/{name}/mods/ids"}, Value: after}}}
		resp := do(t, r, "POST", path+"preview"+query, body)
		var decisions []access.Decision
		if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &decisions) != nil || len(decisions) != 1 || decisions[0].Status != want {
			t.Fatal(resp.Code, resp.Body.String())
		}
	}
	add := []ModID{{ID: "existing"}, {ID: "new"}}
	assign("content.view", "content.browse", "content.install")
	preview(add, access.Denied)
	assign("content.view", "content.browse", "content.install", "power.restart")
	preview(add, access.Permitted)
	preview([]ModID{{ID: "new"}}, access.Unavailable)
	preview([]ModID{{ID: "bad/id"}}, access.Unavailable)
}
