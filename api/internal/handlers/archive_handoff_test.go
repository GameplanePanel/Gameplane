package handlers

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	ktesting "k8s.io/client-go/testing"
)

func TestArchiveHandoffRechecksOpeningGrant(t *testing.T) {
	for _, operation := range []string{"upload", "download"} {
		t.Run(operation, func(t *testing.T) {
			var revoked atomic.Bool
			ctx := auth.WithUser(t.Context(), &auth.User{ID: 42})
			ctx = access.WithBinding(ctx, access.Binding{
				Server: access.Server{Target: access.Target{
					Cluster: scope.DefaultCluster, Namespace: scope.DefaultNamespace, Name: "alpha", UID: "server-uid",
				}},
				Revalidate: func(context.Context, int64) bool { return !revoked.Load() },
			})
			server := newUploadServerFixture(nil)
			backup := newBackupFixture("b1", "Succeeded", "")
			backup.SetAnnotations(map[string]string{access.RecoveryServerUID: "server-uid"})
			k := fakeRestoreClient(server, backup)
			dyn := k.Dynamic.(*dynamicfake.FakeDynamicClient)
			dyn.PrependReactor("create", "backupexports", exportReactor("Ready", ""))
			dyn.PrependReactor("create", "restores", restoreCreateReactor("Receiving", "receiver", "", func() { revoked.Store(true) }))
			worker := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPut {
					t.Error("upload reached worker after staging permission was lost")
				}
				revoked.Store(true)
				_, _ = io.WriteString(w, "private archive")
			}))
			defer worker.Close()
			h := newUploadTestHandler(t, newTestStore(t), k)
			h.tlsClient = worker.Client()
			h.exportURL = func(backupExportHost, string) *url.URL { u, _ := url.Parse(worker.URL); return u }
			h.uploadURL = h.exportURL
			rec := httptest.NewRecorder()
			if operation == "download" {
				req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/backups/b1:download", nil)
				newBackupTestRouter(h).ServeHTTP(rec, req)
			} else {
				req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/restores:upload?server=alpha&fileName=world.zip&format=zip", strings.NewReader(testUploadBody))
				newUploadTestRouter(h).ServeHTTP(rec, req)
				if uploadRestoreExists(t, k, testRestoreName) {
					t.Fatal("staging restore survived refused upload")
				}
			}
			if !revoked.Load() || rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "private archive") {
				t.Fatalf("revoked=%t status=%d body=%s", revoked.Load(), rec.Code, rec.Body)
			}
		})
	}
}

func TestArchiveHandoffRejectsReplacementWorkers(t *testing.T) {
	for _, resource := range []string{"backupexports", "restores"} {
		t.Run(resource, func(t *testing.T) {
			k := fakeRestoreClient(newUploadServerFixture(nil), newBackupFixture("b1", "Succeeded", ""))
			dyn := k.Dynamic.(*dynamicfake.FakeDynamicClient)
			dyn.PrependReactor("create", "backupexports", exportReactor("Ready", ""))
			dyn.PrependReactor("create", "restores", restoreCreateReactor("Receiving", "receiver", "", nil))
			dyn.PrependReactor("get", resource, func(a ktesting.Action) (bool, runtime.Object, error) {
				obj, err := dyn.Tracker().Get(a.GetResource(), a.GetNamespace(), a.(ktesting.GetAction).GetName())
				if err != nil {
					return true, nil, err
				}
				replacement := obj.(*unstructured.Unstructured).DeepCopy()
				replacement.SetUID("replacement")
				return true, replacement, nil
			})
			h := newUploadTestHandler(t, newTestStore(t), k)
			worker := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				t.Error("replacement worker was contacted")
				w.WriteHeader(http.StatusOK)
			}))
			defer worker.Close()
			h.tlsClient = worker.Client()
			h.exportURL = func(backupExportHost, string) *url.URL { u, _ := url.Parse(worker.URL); return u }
			h.uploadURL = h.exportURL
			var rec *httptest.ResponseRecorder
			if resource == "backupexports" {
				rec = doProblem(t, newBackupTestRouter(h), "/backups/b1:download")
			} else {
				rec = doUpload(t, newUploadTestRouter(h), "server=alpha&fileName=world.zip&format=zip")
			}
			if rec.Code < 400 {
				t.Fatalf("accepted a replacement worker: %d", rec.Code)
			}
		})
	}
}

func TestRestoreConfirmationRejectsAlreadyConfirmedOrDeletingUpload(t *testing.T) {
	for _, deleting := range []bool{false, true} {
		upload := newUploadRestoreFixture("staged", "AwaitingConfirmation", 3, !deleting)
		if deleting {
			now := metav1.Now()
			upload.SetDeletionTimestamp(&now)
		}
		k := fakeRestoreClient(upload)
		h := newUploadTestHandler(t, newTestStore(t), k)
		rec := doConfirm(t, newUploadTestRouter(h), "staged", `{"generation":3}`)
		if rec.Code != http.StatusConflict {
			t.Fatalf("accepted stale confirmation deleting=%t status=%d", deleting, rec.Code)
		}
		if got, err := kube.GetRestore(t.Context(), k.Dynamic, scope.DefaultNamespace, "staged"); err != nil || got.Spec.Upload.Confirmed == deleting {
			t.Fatal("stale confirmation changed the stored upload")
		}
	}
}

func TestRestoreConfirmationPatchesOnlyReviewedVersion(t *testing.T) {
	upload := newUploadRestoreFixture("staged", "AwaitingConfirmation", 3, false)
	upload.SetResourceVersion("44")
	k := fakeRestoreClient(upload)
	dyn := k.Dynamic.(*dynamicfake.FakeDynamicClient)
	gets := 0
	dyn.PrependReactor("get", "restores", func(ktesting.Action) (bool, runtime.Object, error) {
		gets++
		if gets == 1 {
			return false, nil, nil
		}
		changed := upload.DeepCopy()
		changed.SetResourceVersion("45")
		changed.SetAnnotations(map[string]string{access.RecoveryServerUID: "changed-target"})
		return true, changed, nil
	})
	dyn.PrependReactor("patch", "restores", func(a ktesting.Action) (bool, runtime.Object, error) {
		if !bytes.Contains(a.(ktesting.PatchAction).GetPatch(), []byte(`"resourceVersion":"44"`)) {
			t.Error("restore confirmation used a version that was never reviewed")
		}
		return false, nil, nil
	})
	h := newUploadTestHandler(t, newTestStore(t), k)
	rec := doConfirm(t, newUploadTestRouter(h), "staged", `{"generation":3}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("unchanged upload returned %d", rec.Code)
	}
}

func TestArchiveUploadChecksAccessAtFirstRead(t *testing.T) {
	src := strings.NewReader("protected")
	body := &uploadBodyReader{r: src, remaining: int64(src.Len()), authorize: func() bool { return false }}
	got, err := io.ReadAll(body)
	if err == nil || len(got) != 0 || src.Len() != len("protected") {
		t.Fatal("client bytes were forwarded after revocation during worker dial")
	}
}
