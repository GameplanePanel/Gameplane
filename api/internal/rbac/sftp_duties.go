package rbac

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
)

// SFTPClusterDuty applies a workload grant only to this whole registration.
// The original cluster:manage permission administered every registered endpoint.
func SFTPClusterDuty(u *auth.User, cluster, key string) bool {
	return u.Can("cluster:manage", false, "", "") || u.Can(key, true, cluster, "")
}

func sftpDutyRoute(u *auth.User, method, path string) bool {
	p := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if len(p) < 3 {
		return false
	}
	switch p[0] {
	case "clusters":
		if p[1] == "" {
			return false
		}
		can := func(k string) bool { return SFTPClusterDuty(u, p[1], k) }
		endpoint := can("sftp:endpoint:read")
		tokens := can("sftp:tokens:read")
		switch {
		case len(p) == 3 && p[2] == "sftp" && method == http.MethodGet:
			return endpoint || tokens
		case len(p) == 3 && p[2] == "sftp" && method == http.MethodPut:
			return endpoint && can("sftp:endpoint:edit")
		case len(p) == 3 && p[2] == "sftp-token" && method == http.MethodPost:
			return tokens && can("sftp:tokens:issue")
		case len(p) == 4 && p[2] == "sftp-token" && method == http.MethodDelete:
			return tokens && can("sftp:tokens:revoke")
		}
	case "users":
		if _, err := strconv.ParseInt(p[1], 10, 64); err != nil || p[2] != "sftp" {
			return false
		}
		if !u.Can("userSftp:read", false, "", "") {
			return false
		}
		switch {
		case len(p) == 3 && method == http.MethodGet:
			return true
		case len(p) == 4 && method == http.MethodDelete && p[3] == "password":
			return u.Can("userSftp:revokePassword", false, "", "")
		case len(p) == 5 && method == http.MethodDelete && p[3] == "keys":
			return u.Can("userSftp:revokeKey", false, "", "")
		}
	}
	return false
}
