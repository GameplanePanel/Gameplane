package access

import sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"

// CaptureView permits the redacted identity of a verified capture target
// solely for dispatch of an independently authorized fleet capture operation.
// A server.view Block, inactive subject, or credential restriction still wins.
func (s Snapshot) CaptureView(g Gates) bool {
	view := Request{Action: "server.view", Operation: Projection("server.view")}
	s.allows = append([]assignment{{source: Source{Kind: "capture-metadata"}, grants: []sa.Grant{{Action: "server.view"}}}}, s.allows...)
	return s.Decide(view, g).Status == Permitted
}
