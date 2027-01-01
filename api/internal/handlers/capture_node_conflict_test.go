package handlers

import (
	"errors"
	"net/http"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

// A conflicting opt-in patch is answered with 409 and must be audited with that status, not 500.
func TestNodeCaptureConflictIsAuditedWithItsStatus(t *testing.T) {
	gs := newCaptureServerObj("game", true)
	gs.SetUID("server-uid")
	k := fakeCaptureClient(gs)
	k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("patch", "gameservers", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewConflict(kube.GVRs["servers"].GroupResource(), "game", errors.New("the object has been modified"))
	})
	store := newTestStore(t)
	user := testAdminUser()
	router := mountCaptureTestRouter(t, k, captureTestCfg, audit.New(store), user)
	rr := doWithUser(t, router, http.MethodPost, "/servers/game:capture-node-enable", nil, user)
	if rr.Code != http.StatusConflict {
		t.Fatalf("status %d %s", rr.Code, rr.Body)
	}
	var count int
	if err := store.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM audit_events WHERE reason = ? AND status = ?", "node_diagnostics_update_failed", http.StatusConflict).Scan(&count); err != nil || count != 1 {
		t.Fatalf("audit rows with status 409 = %d, err %v", count, err)
	}
}
