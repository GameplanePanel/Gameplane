package handlers

import (
	"net/http"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/ws"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"github.com/go-chi/chi/v5"
)

// Resolve the catalog against the real handler mounts. Find returns the
// chosen route pattern, which catches an unmounted action falling through to
// a generic resource-by-name handler.
func TestOrdinaryOperationsHaveMountedRoutes(t *testing.T) {
	r := chi.NewRouter()
	reg := kube.NewRegistry("local")
	MountResources(r, reg, nil)
	MountServerSettings(r, reg, nil)
	MountServerMembers(r, nil, nil)
	MountFleet(r, reg, nil)
	MountServerCapabilities(r, reg, nil, CaptureConfig{})
	MountPodEvents(r, reg)
	MountPods(r, reg, "")
	MountEvents(r, reg)
	MountLifecycle(r, reg)
	MountTunnelCredentials(r, reg)
	MountRegistryWithRegistry(r, reg, nil)
	MountModUpdatesWithRegistry(r, reg, nil, nil)
	MountModIDsWithRegistry(r, reg)
	MountBackupArchives(r, reg, nil, BackupArchiveConfig{})
	ws.Mount(r, reg, "", "", "")

	examples := strings.NewReplacer("{name}", "arena", "{project}", "example", "{user}", "39")
	for _, action := range sa.Catalog() {
		for _, op := range action.Operations {
			method, path, _ := strings.Cut(op.Name, " ")
			switch op.Transport {
			case "HTTP", "SSE":
			case "WebSocket":
				method, path = http.MethodGet, op.Name
			case "SFTP", "MCP":
				continue // These have their own protocol commands.
			default:
				t.Fatalf("unknown transport in %s: %s", action.ID, op.Transport)
			}
			matched := r.Find(chi.NewRouteContext(), method, examples.Replace(path))
			if matched == "" {
				t.Errorf("%s: unmounted %v", action.ID, op)
				continue
			}
			pattern := path
			if prefix, _, section := strings.Cut(path, "/settings/"); section {
				pattern = prefix + "/settings/{section}"
			}
			if got := strings.TrimSuffix(matched, "/"); got != pattern {
				t.Errorf("%s: %v matched %q, want %q", action.ID, op, got, pattern)
			}
		}
	}
}
