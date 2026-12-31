package handlers

import (
	"net/http"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// Someone who may only see installed modules learns why one failed, but never
// the operator's text, which can name servers.
func TestInstalledModuleReaderSeesFailureReason(t *testing.T) {
	mod := newModuleWithStatus("arena", map[string]any{"name": "arena"}, map[string]any{
		"phase": "Failed", "lastError": "in use by private-server",
		"conditions": []any{map[string]any{"type": "Ready", "status": "False", "reason": "InUse", "message": "private-server"}},
	})
	router := mountModulesRouter(t, fakeKubeClient(mod))
	viewer := inventoryUser(scope.DefaultCluster, "*", "modules:installed:read")
	for _, target := range []string{"/modules", "/modules/arena"} {
		rr := doWithUser(t, router, http.MethodGet, target, nil, viewer)
		if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"reason":"InUse"`) {
			t.Errorf("%s: no failure reason: %d %s", target, rr.Code, rr.Body)
		}
		if strings.Contains(rr.Body.String(), "private-server") {
			t.Errorf("%s: exposed the operator's text: %s", target, rr.Body)
		}
	}
}
