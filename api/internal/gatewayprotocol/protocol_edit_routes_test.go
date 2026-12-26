package gatewayprotocol

import (
	"net/http"
	"testing"
)

// TestOperationAllowlistSetattrAndEditSessions checks the body limits of the
// setattr, statfs and edit session operations the gateway forwards.
func TestFileReadinessIsFiniteAndScoped(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		ok           bool
	}{
		{"GET", ScopedFilesReady, true}, {"POST", ScopedFilesReady, false}, {"HEAD", ScopedFilesReady, false},
		{"GET", "/files/ready", false}, {"GET", ScopedFilesReady + "/", false},
	} {
		limit, allowed := Allowed(tc.method, tc.path)
		if allowed != tc.ok || limit != 0 || Streaming(tc.path) || LongRunningOperation(tc.method, tc.path) {
			t.Errorf("unexpected readiness policy for %s %s", tc.method, tc.path)
		}
	}
}

func TestOperationAllowlistSetattrAndEditSessions(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		limit        int64
		allowed      bool
	}{
		{http.MethodGet, "/files/statfs", 0, true},
		{http.MethodGet, "/files/readlink", 0, true},
		{http.MethodPost, "/files/symlink", 64 << 20, true},
		{http.MethodPost, "/files/link", 64 << 20, true},
		{http.MethodGet, "/files/editread", 0, true},
		{http.MethodGet, "/files/editstat", 0, true},
		{http.MethodPost, "/files/setattr", 64 << 20, true},
		{http.MethodPost, "/files/editopen", 64 << 20, true},
		{http.MethodPost, "/files/edittruncate", 64 << 20, true},
		{http.MethodPost, "/files/editsync", 64 << 20, true},
		{http.MethodPost, "/files/editcommit", 64 << 20, true},
		{http.MethodPut, "/files/editwrite", DefaultStreamBodyLimit, true},
		{http.MethodDelete, "/files/editabort", 64 << 20, true},
		// Wrong methods and unknown names are not forwarded.
		{http.MethodPost, "/files/readlink", 0, false},
		{http.MethodGet, "/files/symlink", 0, false},
		{http.MethodPut, "/files/symlink", 0, false},
		{http.MethodGet, "/files/link", 0, false},
		{http.MethodDelete, "/files/link", 0, false},
		{http.MethodPost, "/files/statfs", 0, false},
		{http.MethodGet, "/files/setattr", 0, false},
		{http.MethodPut, "/files/setattr", 0, false},
		{http.MethodGet, "/files/editopen", 0, false},
		{http.MethodPost, "/files/editwrite", 0, false},
		{http.MethodGet, "/files/editwrite", 0, false},
		{http.MethodDelete, "/files/editwrite", 0, false},
		{http.MethodGet, "/files/editabort", 0, false},
		{http.MethodPost, "/files/editabort", 0, false},
		{http.MethodGet, "/files/editcommit", 0, false},
		{http.MethodPut, "/files/editcommit", 0, false},
		{http.MethodPost, "/files/editread", 0, false},
		{http.MethodPost, "/files/editwrite/../editabort", 0, false},
	} {
		for _, path := range []string{tc.path, "/scoped" + tc.path} {
			limit, ok := Allowed(tc.method, path)
			if limit != tc.limit || ok != tc.allowed || Streaming(path) {
				t.Errorf("%s %s = %d %v, want ordinary HTTP %d %v", tc.method, path, limit, ok, tc.limit, tc.allowed)
			}
		}
	}
}
