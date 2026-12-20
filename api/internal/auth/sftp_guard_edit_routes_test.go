package auth

import (
	"net/http"
	"testing"
)

// TestSFTPRouteAllowedSetattrAndEditSessions checks that an SFTP session token may
// call the setattr, statfs and edit session routes, and nothing else around them.
func TestSFTPRouteAllowedSetattrAndEditSessions(t *testing.T) {
	allowed := []struct{ method, path string }{
		{http.MethodGet, "/servers/a/files/statfs"},
		{http.MethodGet, "/servers/a/files/readlink"},
		{http.MethodPost, "/servers/a/files/symlink"},
		{http.MethodPost, "/servers/a/files/link"},
		{http.MethodGet, "/servers/a/files/editread"},
		{http.MethodGet, "/servers/a/files/editstat"},
		{http.MethodPost, "/servers/a/files/setattr"},
		{http.MethodPost, "/servers/a/files/editopen"},
		{http.MethodPost, "/servers/a/files/edittruncate"},
		{http.MethodPost, "/servers/a/files/editsync"},
		{http.MethodPost, "/servers/a/files/editcommit"},
		{http.MethodPut, "/servers/a/files/editwrite"},
		{http.MethodDelete, "/servers/a/files/editabort"},
	}
	for _, c := range allowed {
		if !sftpRouteAllowed(c.method, c.path) {
			t.Errorf("%s %s refused, want allowed", c.method, c.path)
		}
	}
	refused := []struct{ method, path string }{
		{http.MethodPost, "/servers/a/files/readlink"},
		{http.MethodGet, "/servers/a/files/symlink"},
		{http.MethodPut, "/servers/a/files/symlink"},
		{http.MethodGet, "/servers/a/files/link"},
		{http.MethodDelete, "/servers/a/files/link"},
		{http.MethodPost, "/servers/a/files/linkx"},
		{http.MethodPost, "/servers/a/files/symlink/extra"},
		{http.MethodPost, "/servers/a/files/statfs"},
		{http.MethodPut, "/servers/a/files/statfs"},
		{http.MethodGet, "/servers/a/files/setattr"},
		{http.MethodPut, "/servers/a/files/setattr"},
		{http.MethodGet, "/servers/a/files/editopen"},
		{http.MethodGet, "/servers/a/files/editwrite"},
		{http.MethodPost, "/servers/a/files/editwrite"},
		{http.MethodDelete, "/servers/a/files/editwrite"},
		{http.MethodPost, "/servers/a/files/editabort"},
		{http.MethodGet, "/servers/a/files/editabort"},
		{http.MethodGet, "/servers/a/files/editcommit"},
		{http.MethodDelete, "/servers/a/files/editcommit"},
		{http.MethodPost, "/servers/a/files/editread"},
		{http.MethodPost, "/servers/a/files/editreadx"},
		{http.MethodPost, "/servers/a/files/setattr/extra"},
	}
	for _, c := range refused {
		if sftpRouteAllowed(c.method, c.path) {
			t.Errorf("%s %s allowed, want refused", c.method, c.path)
		}
	}
}
