package audit

import (
	"errors"
	"net/http"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

// WebhookTarget is where a webhook sink posts events. An empty URL means that
// there is no receiver now. Auth, when set, is sent as the Authorization header.
type WebhookTarget struct {
	URL  string
	Auth string
}

// errNoWebhookTarget ends a delivery pass quietly: the receiver went away.
var errNoWebhookTarget = errors.New("audit webhook has no receiver")

// NewFollowingWebhookSink is NewDurableWebhookSink for a receiver that can
// come, change and go while the process runs, such as the audit syslog bridge
// add-on (spec 058). current is asked before every attempt.
//
// While there is no receiver nothing is sent and the saved position stays, so
// the events recorded in the meantime are sent once a receiver is back. An
// install that never had one has no position: the first receiver starts with
// the first event recorded after it appeared, not with the stored history.
func NewFollowingWebhookSink(current func() WebhookTarget, store *db.Store) *WebhookSink {
	s := NewDurableWebhookSink("", "", store)
	s.current = current
	return s
}

// target returns the receiver in effect now.
func (s *WebhookSink) target() WebhookTarget {
	if s.current != nil {
		return s.current()
	}
	return WebhookTarget{URL: s.url, Auth: s.auth}
}

// active reports whether the sink has a receiver now. Only a following sink
// can be without one.
func (s *WebhookSink) active() bool {
	return s != nil && (s.current == nil || s.target().URL != "")
}

// UseTransport sets how the sink connects. Call it before Start.
func (s *WebhookSink) UseTransport(transport http.RoundTripper) { s.client.Transport = transport }
