package access

import (
	"testing"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func TestDelegatePreviewPreservesAuditSources(t *testing.T) {
	f := newPolicy(t)
	tgt := target("survival")
	f.direct(tgt, "", sa.Grant{Action: "server.view"}, sa.Grant{Action: "members.view"}, sa.Grant{Action: "members.invite"})
	actor := f.snap(tgt)
	original := Decision{
		Request: req("server.view"),
		Grants:  []Source{{Kind: "direct", ID: "membership-id", Role: "observer"}},
		Blocks:  []Source{{Kind: "stale-block", ID: "exception-id", Scope: "previous-uid"}},
		Needed:  []Decision{{Request: req("logs.live")}},
	}
	private := Decision{Request: req("power.restart"), Grants: []Source{{Kind: "owner", ID: "owner-id"}}}
	changes := []Change{{Before: original, After: original}, {Before: private, After: private}}
	projected := DelegatePreview(actor, changes, Gates{})
	if len(projected) != 1 || projected[0].After.Request.Action != "server.view" {
		t.Fatalf("projected decisions outside the caller's authority: %+v", projected)
	}
	for _, d := range []Decision{projected[0].Before, projected[0].After} {
		if len(d.Needed) != 0 || len(d.Grants) != 1 || len(d.Blocks) != 1 || d.Grants[0] != (Source{Kind: "direct"}) || d.Blocks[0] != (Source{Kind: "block"}) {
			t.Fatalf("projected source: %+v", d)
		}
	}
	for _, d := range []Decision{changes[0].Before, changes[0].After} {
		if len(d.Needed) != 1 || d.Grants[0].ID != "membership-id" || d.Blocks[0].ID != "exception-id" || d.Blocks[0].Kind != "stale-block" {
			t.Fatalf("audit source changed during projection: %+v", d)
		}
	}
}
