package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"
)

func TestDeleteBackupPreservesUIDAndVersion(t *testing.T) {
	rt, u, k, gs := inlineTestPlacement(t, "servers:read", "backups:read", "backups:write")
	r := mountedFleet(rt)
	backup := admissionBackup(t, k, gs, "restic-snapshot")
	backup.SetResourceVersion("43")
	if _, err := k.Dynamic.Resource(kube.GVRs["backups"]).Namespace(gs.GetNamespace()).Update(t.Context(), backup, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	const current = "expectedUID=backup-id&expectedResourceVersion=43"
	for _, tc := range []struct {
		q      string
		header []string
		status int
	}{
		{"expectedUID=backup-id", nil, 400},
		{"expectedResourceVersion=43", nil, 400},
		{"expectedUID=&expectedResourceVersion=43", nil, 400},
		{current + "&expectedUID=backup-id", nil, 400},
		{current + "&expectedResourceVersion=43", nil, 400},
		{current, []string{"mismatch"}, 400},
		{current, []string{"backup-id", "backup-id"}, 400},
		{"expectedUID=previous&expectedResourceVersion=43", nil, 409},
		{"expectedUID=backup-id&expectedResourceVersion=42", nil, 409},
		{current, []string{"backup-id"}, 204},
	} {
		req := httptest.NewRequestWithContext(auth.WithUser(t.Context(), u), http.MethodDelete, "/backups/saved?"+tc.q, nil)
		for _, value := range tc.header {
			req.Header.Add("X-Gameplane-Backup-UID", value)
		}
		rr := httptest.NewRecorder()
		r.ServeHTTP(rr, req)
		if rr.Code != tc.status {
			t.Fatalf("%s %v got %d want %d %s", tc.q, tc.header, rr.Code, tc.status, rr.Body)
		}
		deleted := false
		for _, act := range k.Dynamic.(*dynamicfake.FakeDynamicClient).Actions() {
			if !act.Matches("delete", "backups") {
				continue
			}
			pre := act.(clienttesting.DeleteAction).GetDeleteOptions().Preconditions
			if deleted || pre == nil || pre.UID == nil || *pre.UID != backup.GetUID() || pre.ResourceVersion == nil || *pre.ResourceVersion != "43" {
				t.Fatalf("wrong preconditions %+v", pre)
			}
			deleted = true
		}
		if deleted != (tc.status == 204) {
			t.Fatalf("unexpected delete for %s %v", tc.q, tc.header)
		}
	}
}

func TestArchiveSelectionRejectsAmbiguityBeforeCreatingWorkers(t *testing.T) {
	const current = "expectedUID=backup-uid-1"
	for _, tc := range []struct {
		name, method, query string
		header              []string
		status              int
	}{
		{"download-old", "GET", "expectedUID=previous", nil, 404},
		{"download-duplicate", "GET", current + "&" + current, nil, 400},
		{"download-empty", "GET", "expectedUID=", nil, 400},
		{"download-conflict", "GET", current, []string{"previous"}, 400},
		{"download-header", "GET", "", []string{"previous"}, 404},
		{"download-version", "GET", current + "&expectedResourceVersion=5", nil, 400},
		{"download-format", "GET", "format=zip&format=tar.gz", nil, 400},
		{"upload-old", "POST", validUploadQuery, []string{"previous"}, 404},
		{"upload-duplicate", "POST", validUploadQuery, []string{"server-uid", "server-uid"}, 400},
		{"upload-empty", "POST", validUploadQuery, []string{""}, 400},
		{"upload-server", "POST", validUploadQuery + "&server=alpha", nil, 400},
		{"upload-format", "POST", validUploadQuery + "&format=zip", nil, 400},
		{"upload-template", "POST", validUploadQuery + "&template=a&template=b", nil, 400},
		{"upload-file", "POST", validUploadQuery + "&fileName=other", nil, 400},
		{"revoked-before-export", "GET", current, []string{"backup-uid-1"}, 404},
		{"revoked-before-stage", "POST", validUploadQuery, []string{"server-uid"}, 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := fakeRestoreClient(newUploadServerFixture(nil), newBackupFixture("b1", "Succeeded", ""))
			h := newUploadTestHandler(t, newTestStore(t), k)
			r := newUploadTestRouter(h)
			req := uploadRequest(t, "/restores:upload?"+tc.query, []byte(testUploadBody), -1)
			header := "X-Gameplane-Server-UID"
			if tc.method == "GET" {
				req = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/backups/b1:download?"+tc.query, nil)
				header = "X-Gameplane-Backup-UID"
				r = newBackupTestRouter(h)
			}
			if tc.name == "revoked-before-export" || tc.name == "revoked-before-stage" {
				ctx := auth.WithUser(req.Context(), &auth.User{ID: 22})
				req = req.WithContext(access.WithBinding(ctx, access.Binding{Revalidate: func(context.Context, int64) bool { return false }}))
			}
			for _, value := range tc.header {
				req.Header.Add(header, value)
			}
			rr := httptest.NewRecorder()
			r.ServeHTTP(rr, req)
			if rr.Code != tc.status {
				t.Fatalf("%d %s want %d", rr.Code, rr.Body, tc.status)
			}
			for _, a := range k.Dynamic.(*dynamicfake.FakeDynamicClient).Actions() {
				if a.GetVerb() == "create" {
					t.Fatalf("worker created before checking selection: %+v", a)
				}
			}
		})
	}
}
