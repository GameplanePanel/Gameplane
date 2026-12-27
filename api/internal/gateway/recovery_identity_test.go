package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

func TestArchiveWorkerRequiresCurrentServerIdentity(t *testing.T) {
	for _, kind := range []string{"backup", "restore"} {
		for _, variant := range []string{"missing", "replaced", "contradictory", "legacy"} {
			t.Run(kind+"/"+variant, func(t *testing.T) {
				h, cert := newFixture(t)
				var req *http.Request
				gvr, name := kube.GVRBackup, "bk-one"
				evidence := []string{"status", "captureManifest", "serverUID"}
				if kind == "backup" {
					target := backupExportFixture(t, h, "Ready", "exp-svc", "same-name")
					req = request(t, cert, http.MethodGet, backupExportPathFor(t, target))
				} else {
					target := restoreUploadFixture(t, h, "Receiving", "rs-svc", "same-name", true)
					req = request(t, cert, http.MethodPut, restoreUploadPathFor(t, target))
					req.Body = io.NopCloser(strings.NewReader(restoreUploadBody))
					req.ContentLength = int64(len(restoreUploadBody))
					gvr, name = kube.GVRRestore, target.Restore
					evidence = []string{"status", "recoveryPlan", "targetUID"}
				}
				res := h.client.Dynamic.Resource(gvr).Namespace("games")
				obj, err := res.Get(t.Context(), name, metav1.GetOptions{})
				if err != nil {
					t.Fatal(err)
				}
				obj.SetAnnotations(nil)
				if variant == "replaced" || variant == "contradictory" {
					obj.SetAnnotations(map[string]string{"gameplane.local/access-server-uid": "previous-uid"})
				}
				if variant == "legacy" || variant == "contradictory" {
					if err := unstructured.SetNestedField(obj.Object, "original-uid", evidence...); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := res.Update(t.Context(), obj, metav1.UpdateOptions{}); err != nil {
					t.Fatal(err)
				}
				called := false
				h.transport = func(TLSFiles) (*http.Transport, error) {
					called = true
					return nil, io.ErrUnexpectedEOF
				}
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				if called != (variant == "legacy") || !called && rec.Code != http.StatusNotFound {
					t.Fatalf("worker contacted=%t status=%d", called, rec.Code)
				}
			})
		}
	}
}

func TestRestoreUploadRequiresAdmittedSize(t *testing.T) {
	h, cert := newFixture(t)
	target := restoreUploadFixture(t, h, "Receiving", "rs-svc", "same-name", true)
	req := request(t, cert, http.MethodPut, restoreUploadPathFor(t, target))
	req.Body = io.NopCloser(strings.NewReader("different-size"))
	req.ContentLength = int64(len("different-size"))
	h.transport = func(TLSFiles) (*http.Transport, error) {
		t.Error("upload with mismatched size reached worker")
		return nil, io.ErrUnexpectedEOF
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("mismatched restore size returned %d", rec.Code)
	}
}
