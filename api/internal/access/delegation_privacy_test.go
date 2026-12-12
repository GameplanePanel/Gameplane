package access

import "testing"

func TestDelegatePreviewPreservesAuditSources(t *testing.T) {
	actor := Snapshot{Target: target("survival"), UserID: 9, PrimaryAdmin: true, enabled: true}
	original := Decision{
		Request: req("server.view"),
		Grants:  []Source{{Kind: "direct", ID: "membership-id", Role: "observer"}},
		Blocks:  []Source{{Kind: "stale-block", ID: "exception-id", Scope: "previous-uid"}},
		Needed:  []Decision{{Request: req("logs.live")}},
	}
	changes := []Change{{Before: original, After: original}}
	projected := DelegatePreview(actor, changes)
	if len(projected) != 1 {
		t.Fatal("missing permitted projection")
	}
	for _, d := range []Decision{projected[0].Before, projected[0].After} {
		if len(d.Needed) != 0 || d.Grants[0] != (Source{Kind: "direct"}) || d.Blocks[0] != (Source{Kind: "block"}) {
			t.Fatalf("projected source: %+v", d)
		}
	}
	for _, d := range []Decision{changes[0].Before, changes[0].After} {
		if len(d.Needed) != 1 || d.Grants[0].ID != "membership-id" || d.Blocks[0].ID != "exception-id" || d.Blocks[0].Kind != "stale-block" {
			t.Fatalf("audit source changed during projection: %+v", d)
		}
	}
}
