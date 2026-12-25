package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"
)

// Parallel downloads cannot all pass the count before the first export exists.
func TestBackupDownloadParallelRequestsStayUnderCap(t *testing.T) {
	store := newTestStore(t)
	k := fakeBackupClient(newBackupFixture("b1", "Succeeded", ""))
	dyn := k.Dynamic.(*dynamicfake.FakeDynamicClient)
	dyn.PrependReactor("create", "backupexports", exportReactor("Pending", ""))
	// A slow create widens the gap between the count and the new export.
	dyn.PrependReactor("create", "backupexports", func(clienttesting.Action) (bool, runtime.Object, error) {
		time.Sleep(20 * time.Millisecond)
		return false, nil, nil
	})
	h := newBackupTestHandler(t, store, k, 1)
	router := newBackupTestRouter(h)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	const requests = 8
	codes := make(chan int, requests)
	var wg sync.WaitGroup
	for range requests {
		wg.Go(func() {
			rr := httptest.NewRecorder()
			router.ServeHTTP(rr, httptest.NewRequestWithContext(ctx, http.MethodGet, "/backups/b1:download", nil))
			codes <- rr.Code
		})
	}
	// One request holds the only export; all others are refused at once.
	for range requests - 1 {
		if code := <-codes; code != http.StatusTooManyRequests {
			t.Errorf("status = %d, want 429", code)
		}
	}
	list, err := k.Dynamic.Resource(kube.GVRBackupExport).Namespace(scope.DefaultNamespace).List(t.Context(), metav1.ListOptions{})
	if err != nil {
		t.Fatalf("list exports: %v", err)
	}
	if len(list.Items) != 1 {
		t.Errorf("exports = %d, want 1", len(list.Items))
	}
	cancel()
	wg.Wait()
}

func TestReserveExportEndsWithTheRequest(t *testing.T) {
	h := &backupArchiveHandler{}
	release, err := h.reserveExport(t.Context(), "local", "games")
	if err != nil {
		t.Fatalf("reserveExport: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := h.reserveExport(ctx, "local", "games"); err == nil {
		t.Fatal("a second turn was given while the first is held")
	}
	other, err := h.reserveExport(t.Context(), "local", "other")
	if err != nil {
		t.Fatalf("another namespace waits: %v", err)
	}
	other()
	release()
	release()
	again, err := h.reserveExport(t.Context(), "local", "games")
	if err != nil {
		t.Fatalf("turn not given back: %v", err)
	}
	again()
}
