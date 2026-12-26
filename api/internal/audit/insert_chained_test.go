package audit

import "context"

// insertChained appends one row from separate fields. Production code builds an
// Event and calls insertChainedEvent; the chain tests still use this form.
func (a *Auditor) insertChained(ctx context.Context, ts, actor, method, path, target, reason string, status int, ip string) error {
	return a.insertChainedEvent(ctx, Event{TS: ts, Actor: actor, Method: method, Path: path, Target: target, Status: status, IP: ip, Reason: reason})
}
