package gatewayprotocol

import (
	"net/http"
	"strings"
)

// LongRunningOperation identifies streams and transfers whose response headers
// may arrive only after lengthy work. Caller cancellation and gateway lifetime
// limits still apply; ordinary operations keep their short timeouts.
func LongRunningOperation(method, path string) bool {
	if strings.HasPrefix(path, "/scoped/files/") || path == "/scoped/mods/upload" || path == "/scoped/mods/install" {
		path = strings.TrimPrefix(path, "/scoped")
	}
	if path == "/files/archive" {
		return method == http.MethodGet || method == http.MethodPost
	}
	if method == http.MethodGet {
		return Streaming(path) || path == "/files/download" || path == "/logs/download"
	}
	if method == http.MethodPut {
		return path == "/files/stream" || path == "/files/editwrite"
	}
	if path == ScopedMods+"/install" || path == ScopedMods+"/upload" {
		return method == http.MethodPost
	}
	if method == http.MethodDelete {
		return path == "/files/editabort"
	}
	return method == http.MethodPost && (path == "/files/upload" || path == "/mods/upload" || path == "/mods/install" ||
		path == "/files/editopen" || path == "/files/editcommit")
}
