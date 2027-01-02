package access

import (
	"context"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func effectiveRuntime(obj *unstructured.Unstructured, spec map[string]any) (string, string) {
	dataRoot, _, _ := unstructured.NestedString(obj.Object, "spec", "storage", "mountPath")
	if dataRoot == "" {
		dataRoot, _, _ = unstructured.NestedString(spec, "storage", "mountPath")
	}
	if dataRoot == "" {
		dataRoot = "/data"
	}
	image, _, _ := unstructured.NestedString(obj.Object, "spec", "image")
	version, valid := runtimeVersion(obj, spec)
	if !valid {
		return "", ""
	}
	if image == "" && version != nil {
		image, _ = version["image"].(string)
	}
	if image == "" {
		image, _ = spec["image"].(string)
	}
	return image, dataRoot
}

// Request qualifies a canonical selector from this server's verified runtime.
// Clients cannot override provenance or supply their own definition digest.
func (s Server) Request(action string, selector sa.Selector, operation sa.Operation) Request {
	selector.Template, selector.Definition = "", ""
	if action == "actions.run" && s.reviewCommands != nil {
		if reviewed, ok := s.reviewCommands[selector]; ok {
			return Request{Action: action, Selector: reviewed, Operation: operation}
		}
	}
	a, _ := sa.Lookup(action)
	if s.Target.Template != "" && a.SelectorKind != sa.NoSelector {
		digest, err := sa.BundledDefinition(s.templateSpec, s.image, s.dataRoot, action, selector)
		if err == nil {
			selector.Template = s.Target.Template
			selector.Definition = digest
		}
	}
	return Request{Action: action, Selector: selector, Operation: operation}
}

// Gates supplies credential restrictions and the normal action checks that
// can be decided from this verified server alone. Compound transports add
// their exact destination/path/other-resource checks through Gates.Resolve.
func (s Server) Gates(ctx context.Context) Gates {
	return Gates{
		filePreview: func(snapshot Snapshot) (sa.FilePolicy, bool) {
			return snapshot.FilePolicy(ctx, s, false)
		},
		server: &s,
		Credential: func(r Request) bool {
			if caller, ok := auth.SFTPCallerFromContext(ctx); ok {
				return caller.SessionID != 0 && caller.Cluster == s.Target.Cluster &&
					(r.Action == "server.view" || r.Action == "sftp.connect" || strings.HasPrefix(r.Action, "files."))
			}
			if _, ok := auth.MCPTokenFromContext(ctx); ok {
				if r.Operation.Transport == "MCP" {
					return true
				}
				if r.Operation.Transport != "HTTP" || !strings.HasPrefix(r.Operation.Name, "GET ") {
					return false
				}
				path := strings.ReplaceAll(strings.TrimPrefix(r.Operation.Name, "GET "), "{name}", s.Target.Name)
				return auth.MCPReadRoute(path)
			}
			return auth.UserFromContext(ctx) != nil
		},
		Resolve: func(r Request, a sa.Action) ([]Request, bool) {
			switch a.Check {
			case "module-content-policy":
				return nil, s.contentAvailable(r.Action)
			case "redacted-uid-projection", "redacted-field", "credential-recipient":
				return nil, true
			case "wake-enabled":
				enabled, _, _ := unstructured.NestedBool(s.Object.Object, "spec", "idle", "enabled")
				return nil, enabled
			case "console-transport":
				if s.templateSpec == nil {
					return nil, false
				}
				mode := s.consoleMode()
				if strings.HasSuffix(r.Operation.Name, "/console-pty") {
					return nil, mode == "pty"
				}
				return nil, mode == "rcon"
			case "effective-module-metric", "module-player-projection", "visible-player-projection", "supported-kick", "supported-ban-and-roster-if-live", "supported-unban", "module-allowlist", "reviewed-command-and-effects":
				return s.gameGate(r)
			case "all-changed-fields-and-effects":
				// These typed fields only change the resource named in the
				// projection. Other fields require the adapter's effect plan.
				return nil, (r.Action == "settings.general.edit" && r.Selector.Field == "description") ||
					(r.Action == "settings.networking.edit" && r.Selector.Field == "hostname")
			default:
				return nil, false
			}
		},
	}
}
