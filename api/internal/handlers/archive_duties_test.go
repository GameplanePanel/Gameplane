package handlers

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// The local and remote export fixtures share these four independent accounts.
func archiveDuties(t *testing.T, router http.Handler, store *db.Store, k *kube.Client, cluster, registration string) {
	t.Helper()
	ctx := t.Context()
	session := auth.NewSessionStore(store)
	type credential struct{ token, csrf string }
	accounts := map[string]credential{}
	for account, actions := range map[string][]string{
		"history": {"backups.view", "schedules.view"}, "downloader": {"backups.view", "backups.download"},
		"stager": {"restores.view", "restores.upload"}, "confirmer": {"restores.view", "restores.applyExisting"},
	} {
		person := seedUser(t, store, account, "archive-reader", "")
		grants := []sa.Grant{{Action: "server.view"}}
		for _, action := range actions {
			grants = append(grants, sa.Grant{Action: action})
		}
		raw, err := json.Marshal(grants)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.DB.ExecContext(ctx, `INSERT INTO server_access_memberships(user_id,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,grants)
			VALUES(?,?,?,?,'ns-uid','alpha','server-uid',?)`, person, cluster, registration, scope.DefaultNamespace, string(raw)); err != nil {
			t.Fatal(err)
		}
		token, csrf, err := session.Create(ctx, person)
		if err != nil {
			t.Fatal(err)
		}
		accounts[account] = credential{token, csrf}
	}
	call := func(account, method, path string, body io.Reader, want int) *httptest.ResponseRecorder {
		t.Helper()
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		req := httptest.NewRequestWithContext(ctx, method, path+sep+"cluster="+cluster, body)
		req.Header.Set("Accept", "application/problem+json")
		creds := accounts[account]
		req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: creds.token})
		req.Header.Set("X-Gameplane-CSRF", creds.csrf)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %s %s got %d, want %d: %s", account, method, path, rec.Code, want, rec.Body)
		}
		return rec
	}
	preview := func(account, action, want string, ref *previewResource) {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"requests": []previewRequest{{Action: action, Operation: access.Projection(action), Resource: ref}}})
		if err != nil {
			t.Fatal(err)
		}
		out := call(account, "POST", "/servers/alpha/access/preview", bytes.NewReader(raw), http.StatusOK)
		var decisions []access.Decision
		if err := json.Unmarshal(out.Body.Bytes(), &decisions); err != nil || len(decisions) != 1 || decisions[0].Status != want {
			t.Fatalf("preview %s %s %v: %s, want %s", account, action, ref, out.Body, want)
		}
	}
	backup := &previewResource{Name: "b1", UID: "backup-uid-1"}
	preview("history", "backups.view", access.Permitted, backup)
	call("history", "GET", "/backups/b1", nil, http.StatusOK)
	preview("history", "backups.download", access.Denied, backup)
	call("history", "GET", "/backups/b1:download", nil, http.StatusForbidden)
	preview("downloader", "backups.download", access.Permitted, backup)
	preview("downloader", "backups.download", access.Unavailable, &previewResource{Name: backup.Name, UID: "old-backup"})
	const upload = "/restores:upload?server=alpha&fileName=a.tar.gz&format=tar.gz"
	preview("confirmer", "restores.upload", access.Denied, nil)
	call("confirmer", "POST", upload, strings.NewReader(testUploadBody), http.StatusForbidden)
	preview("stager", "restores.upload", access.Permitted, nil)
	call("stager", "POST", upload, strings.NewReader(testUploadBody), http.StatusAccepted)

	restores := k.Dynamic.Resource(kube.GVRRestore).Namespace(scope.DefaultNamespace)
	staged, err := restores.Get(ctx, testRestoreName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if confirmed, _, _ := unstructured.NestedBool(staged.Object, "spec", "upload", "confirmed"); confirmed || staged.GetAnnotations()[access.RecoveryServerUID] != "server-uid" {
		t.Fatal("staging must retain the destination UID and await independent confirmation")
	}
	if err := unstructured.SetNestedField(staged.Object, "AwaitingConfirmation", "status", "phase"); err != nil {
		t.Fatal(err)
	}
	if err := unstructured.SetNestedField(staged.Object, "world", "status", "upload", "topFolder"); err != nil {
		t.Fatal(err)
	}
	staged.SetResourceVersion("44")
	staged.SetGeneration(3)
	if _, err := restores.Update(ctx, staged, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	ref := &previewResource{Name: testRestoreName, UID: testRestoreUID, Generation: 3}
	generic := staged.DeepCopy()
	if err := unstructured.SetNestedField(generic.Object, true, "spec", "upload", "confirmed"); err != nil {
		t.Fatal(err)
	}
	rawGeneric, err := json.Marshal(generic)
	if err != nil {
		t.Fatal(err)
	}
	call("confirmer", "PUT", "/restores/"+ref.Name, bytes.NewReader(rawGeneric), http.StatusForbidden)
	preview("confirmer", "restores.applyExisting", access.Unavailable, ref)
	keepTopFolder := false
	ref.DropTopFolder = &keepTopFolder
	confirm := func(account string, generation int64, want int) {
		t.Helper()
		raw, err := json.Marshal(confirmRestoreRequest{UID: ref.UID, Generation: generation, DropTopFolder: ref.DropTopFolder})
		if err != nil {
			t.Fatal(err)
		}
		call(account, "POST", "/restores/"+ref.Name+":confirm", bytes.NewReader(raw), want)
	}
	preview("stager", "restores.applyExisting", access.Denied, ref)
	schedule := fleetObject("BackupSchedule", scope.DefaultNamespace, "midnight", "schedule-uid")
	schedule.SetAnnotations(map[string]string{access.RecoveryServerUID: "server-uid"})
	schedule.Object["spec"] = map[string]any{"serverRef": map[string]any{"name": "alpha"}, "schedule": "0 0 * * *"}
	if _, err := k.Dynamic.Resource(kube.GVRs["schedules"]).Namespace(scope.DefaultNamespace).Create(ctx, schedule, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	call("history", "GET", "/schedules/midnight", nil, http.StatusOK)
	for _, hidden := range []string{"/backups/b1", "/schedules/midnight", "/restores/" + ref.Name} {
		account := "stager"
		if strings.HasPrefix(hidden, "/restores/") {
			account = "history"
		}
		found := call(account, "GET", hidden, nil, http.StatusNotFound)
		absent := call(account, "GET", hidden+"-missing", nil, http.StatusNotFound)
		if found.Body.String() != absent.Body.String() || !strings.Contains(found.Body.String(), "server.not_found") {
			t.Fatalf("distinguishable %s: %s vs %s", hidden, found.Body, absent.Body)
		}
	}
	var refusal string
	for _, name := range []string{ref.Name, ref.Name + "-missing"} {
		raw, err := json.Marshal(confirmRestoreRequest{UID: ref.UID, Generation: 3, DropTopFolder: ref.DropTopFolder})
		if err != nil {
			t.Fatal(err)
		}
		path := "/restores/" + name + ":confirm"
		rec := call("stager", "POST", path, bytes.NewReader(raw), http.StatusNotFound)
		if refusal != "" && rec.Body.String() != refusal {
			t.Fatalf("distinguishable confirmation refusals: %s vs %s", rec.Body, refusal)
		}
		refusal = rec.Body.String()
		var count int
		if err := store.DB.QueryRowContext(ctx, "SELECT count(*) FROM audit_events WHERE path=? AND status=404", path).Scan(&count); err != nil || count != 1 {
			t.Fatalf("refused confirmation audit rows for %s = %d, %v", path, count, err)
		}
	}
	stale := *ref
	stale.Generation = 2
	preview("confirmer", "restores.applyExisting", access.Unavailable, &stale)
	confirm("confirmer", 2, http.StatusConflict)
	preview("confirmer", "restores.applyExisting", access.Permitted, ref)
	confirm("confirmer", 3, http.StatusAccepted)
	result, err := restores.Get(ctx, ref.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if confirmed, _, _ := unstructured.NestedBool(result.Object, "spec", "upload", "confirmed"); !confirmed {
		t.Fatal("independent confirmer did not commit the reviewed restore generation")
	}
}
