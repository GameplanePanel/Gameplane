package rbac

import (
	"net/http"
	"testing"
)

// TestFileActionForRouteSetattrAndEditSessions covers the routes added with
// setattr, statfs and edit sessions (agent spec 040 SFTP parity).
func TestFileActionForRouteSetattrAndEditSessions(t *testing.T) {
	cases := []struct {
		method, path string
		want         FileAction
		ok           bool
	}{
		{http.MethodGet, "/servers/srv/files/statfs", FileStat, true},
		{http.MethodGet, "/servers/srv/files/readlink", FileStat, true},
		{http.MethodPost, "/servers/srv/files/symlink", FileCreate, true},
		{http.MethodPost, "/servers/srv/files/link", FileCreate, true},
		{http.MethodGet, "/servers/srv/files/editread", FileWrite, true},
		{http.MethodGet, "/servers/srv/files/editstat", FileWrite, true},
		{http.MethodPost, "/servers/srv/files/setattr", FileWrite, true},
		{http.MethodPost, "/servers/srv/files/editopen", FileWrite, true},
		{http.MethodPost, "/servers/srv/files/edittruncate", FileWrite, true},
		{http.MethodPost, "/servers/srv/files/editsync", FileWrite, true},
		{http.MethodPost, "/servers/srv/files/editcommit", FileWrite, true},
		{http.MethodPut, "/servers/srv/files/editwrite", FileWrite, true},
		{http.MethodDelete, "/servers/srv/files/editabort", FileWrite, true},
		// Only the methods above map: the same names on other methods are not file routes.
		{http.MethodPost, "/servers/srv/files/readlink", "", false},
		{http.MethodPut, "/servers/srv/files/readlink", "", false},
		{http.MethodGet, "/servers/srv/files/symlink", "", false},
		{http.MethodDelete, "/servers/srv/files/symlink", "", false},
		{http.MethodGet, "/servers/srv/files/link", "", false},
		{http.MethodPut, "/servers/srv/files/link", "", false},
		{http.MethodPost, "/servers/srv/files/statfs", "", false},
		{http.MethodPut, "/servers/srv/files/statfs", "", false},
		{http.MethodGet, "/servers/srv/files/setattr", "", false},
		{http.MethodGet, "/servers/srv/files/editopen", "", false},
		{http.MethodGet, "/servers/srv/files/editwrite", "", false},
		{http.MethodPost, "/servers/srv/files/editwrite", "", false},
		{http.MethodDelete, "/servers/srv/files/editwrite", "", false},
		{http.MethodGet, "/servers/srv/files/editcommit", "", false},
		{http.MethodDelete, "/servers/srv/files/editcommit", "", false},
		{http.MethodGet, "/servers/srv/files/editabort", "", false},
		{http.MethodPost, "/servers/srv/files/editabort", "", false},
	}
	for _, tc := range cases {
		action, server, ok := FileActionForRoute(tc.method, tc.path)
		if ok != tc.ok || action != tc.want {
			t.Errorf("%s %s = (%q, %v), want (%q, %v)", tc.method, tc.path, action, ok, tc.want, tc.ok)
		}
		if ok && server != "srv" {
			t.Errorf("%s %s server = %q, want srv", tc.method, tc.path, server)
		}
	}
}
