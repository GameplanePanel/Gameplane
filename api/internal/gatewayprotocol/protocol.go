// Package gatewayprotocol defines the private, versioned agent gateway protocol.
package gatewayprotocol

import (
	"errors"
	"net/http"
	"regexp"
	"strings"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/util/validation"
)

// Target binds an operation to one immutable GameServer identity.
type Target struct {
	Cluster   string
	Namespace string
	Name      string
	UID       string
}

var uidPattern = regexp.MustCompile(`^[a-zA-Z0-9-]{1,128}$`)

// Path constructs a gateway path from validated identity components.
func Path(target Target, agentPath string) (string, error) {
	if len(validation.IsDNS1123Subdomain(target.Cluster)) != 0 ||
		len(validation.IsDNS1123Label(target.Namespace)) != 0 ||
		len(validation.IsDNS1123Label(target.Name)) != 0 || !uidPattern.MatchString(target.UID) {
		return "", errors.New("invalid gateway target")
	}
	if !knownPath(agentPath) {
		return "", errors.New("unsupported agent path")
	}
	return "/v1/clusters/" + target.Cluster + "/namespaces/" + target.Namespace + "/servers/" + target.Name + "/uids/" + target.UID + agentPath, nil
}

// ParsePath accepts only the canonical versioned gateway route.
func ParsePath(path string) (Target, string, error) {
	parts := strings.Split(path, "/")
	if len(parts) < 11 || parts[0] != "" || parts[1] != "v1" || parts[2] != "clusters" || parts[4] != "namespaces" || parts[6] != "servers" || parts[8] != "uids" {
		return Target{}, "", errors.New("invalid gateway path")
	}
	target := Target{Cluster: parts[3], Namespace: parts[5], Name: parts[7], UID: parts[9]}
	agentPath := "/" + strings.Join(parts[10:], "/")
	canonical, err := Path(target, agentPath)
	if err != nil || canonical != path {
		return Target{}, "", errors.New("invalid gateway path")
	}
	return target, agentPath, nil
}

// DefaultStreamBodyLimit is the body cap for files/stream when the gateway has no configured
// limit. The gateway replaces it with its configured FilesMaxUploadBytes.
const DefaultStreamBodyLimit int64 = 20 << 30

// ScopedMods requires an agent that binds every content operation to the
// selected data volume and verifies the installed artifact on replacement.
const ScopedMods = "/scoped/content/v1/mods"

// ScopedFilesReady verifies a UID-matched file agent without reading a file.
const ScopedFilesReady = "/scoped/files/ready"

// scopedOperation maps only the aliases that share body and deadline
// policies with their unscoped operations. The forwarded path stays intact.
func scopedOperation(path string) string {
	if strings.HasPrefix(path, "/scoped/files/") || path == "/scoped/mods/upload" || path == "/scoped/mods/install" || path == "/scoped/actions/run" {
		return strings.TrimPrefix(path, "/scoped")
	}
	return path
}

// Allowed returns the request body cap for the exact supported operation.
func Allowed(method, path string) (int64, bool) {
	if path == ScopedMods {
		return 0, method == http.MethodGet || method == http.MethodDelete
	}
	if path == ScopedFilesReady || path == "/scoped/files/review" || path == "/scoped/players" || path == sa.ScopedStatus {
		return 0, method == http.MethodGet
	}
	path = scopedOperation(path)
	switch method {
	case http.MethodGet:
		if Streaming(path) {
			return 0, true
		}
		switch path {
		case "/logs/download", "/logs/history", "/files/list", "/files/stat", "/files/read", "/files/download", "/files/archive", "/files/statfs", "/files/readlink", "/files/editread", "/files/editstat", "/players", "/players/banned", "/players/whitelist", "/players/operators", "/status", "/mods":
			return 0, true
		}
	case http.MethodPost:
		switch path {
		case ScopedMods + "/install":
			return 4 << 10, true
		case "/actions/run":
			return 16 << 10, true
		case "/files/archive":
			return 0, true
		case "/files/rename":
			return 1 << 20, true
		case "/mods/upload", ScopedMods + "/upload":
			return 512 << 20, true
		case "/files/write", "/files/create", "/files/upload", "/files/mkdir", "/files/chown", "/files/setattr", "/files/symlink", "/files/link", "/files/editopen", "/files/edittruncate", "/files/editsync", "/files/editcommit", "/players/kick", "/players/ban", "/players/unban", "/players/whitelist/add", "/players/whitelist/remove", "/mods/install":
			return 64 << 20, true
		}
	case http.MethodPut:
		if path == "/files/stream" || path == "/files/editwrite" {
			return DefaultStreamBodyLimit, true
		}
	case http.MethodDelete:
		if path == "/files/delete" || path == "/files/editabort" || path == "/mods" {
			return 64 << 20, true
		}
	}
	return 0, false
}

// Streaming identifies routes whose response is a WebSocket stream.
func Streaming(path string) bool {
	return path == "/console" || path == "/logs/tail" || path == "/logs/live"
}

func knownPath(path string) bool {
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete} {
		if _, ok := Allowed(method, path); ok {
			return true
		}
	}
	return false
}
