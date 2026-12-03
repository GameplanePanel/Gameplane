package rbac

import (
	"context"
	"net/http"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
)

// CaptureDuty carries the backends allowed by the current operation and target.
type CaptureDuty struct{ Server, Node bool }
type captureKey struct{}

func captureDuty(req *http.Request, u *auth.User, name, cl, ns string) (CaptureDuty, bool) {
	path := strings.TrimPrefix(req.URL.Path, "/servers/"+name)
	var op string
	switch req.Method + " " + path {
	case "GET :capture", "GET :captures":
		op = "read"
	case "GET :capture-file":
		op = "download"
	case "POST :capture-enable", "POST :capture-node-enable":
		op = "enable"
	case "POST :capture-disable", "POST :capture-node-disable":
		op = "disable"
	case "POST :capture-start":
		op = "start"
	case "POST :capture-stop":
		op = "stop"
	case "DELETE :capture":
		op = "delete"
	default:
		return CaptureDuty{}, false
	}
	d := CaptureDuty{}
	if path != ":capture-node-enable" && path != ":capture-node-disable" {
		d.Server = InfrastructureAllowed(u, cl, ns, "captures:server:"+op, "captures:manage")
	}
	d.Node = InfrastructureAllowed(u, cl, ns, "captures:node:"+op, "captures:manage")
	return d, true
}

// CaptureFrom returns the authorized capture backend set for a bound request.
func CaptureFrom(ctx context.Context) (CaptureDuty, bool) {
	d, ok := ctx.Value(captureKey{}).(CaptureDuty)
	return d, ok
}
