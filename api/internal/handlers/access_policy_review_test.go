package handlers

import (
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
)

func TestPolicyTargetCountsActivePermissionTransitionsOnly(t *testing.T) {
	grant := access.Decision{Status: access.Permitted, Grants: []access.Source{{Kind: "direct-role"}}}
	other := access.Decision{Status: access.Permitted, Grants: []access.Source{{Kind: "inherited-role"}}}
	unavailable := access.Decision{Status: access.Unavailable}
	target := policyTarget{Decisions: []access.Change{{Before: grant, After: other}}}
	if target.activePermissionChange() {
		t.Fatal("source-only change counted as a permission change")
	}
	for _, change := range []access.Change{{Before: grant, After: unavailable}, {Before: unavailable, After: grant}} {
		target.Decisions = []access.Change{change}
		for _, flags := range [][2]bool{{false, false}, {false, true}, {true, false}, {true, true}} {
			target.Suspended, target.PendingSetup = flags[0], flags[1]
			if got := target.activePermissionChange(); got != (!flags[0] && !flags[1]) {
				t.Fatalf("suspended/pending=%v, change=%+v, counted=%v", flags, change, got)
			}
		}
	}
}
