package serveraccess

import "testing"

func TestSelectorValidationAndCoverage(t *testing.T) {
	for _, p := range []string{"", ".//here", "../file", "/root", "a/b/", "a/../b", "a//b", `a\b`, "a/%2e%2e/b", "a/%252fb", "C:/etc", "data/*", "bad\x00name"} {
		if ValidPath(p) {
			t.Errorf("uncanonical path %q", p)
		}
	}
	for _, p := range []string{".", "maps/event", "100% ready/game one"} {
		if !ValidPath(p) {
			t.Errorf("rejected path %q", p)
		}
	}
	subtree := Grant{Action: "files.list", Selectors: []Selector{{Path: "maps/event", Mode: "subtree"}}}
	for _, tc := range []struct {
		path string
		want bool
	}{
		{"maps/event", true}, {"maps/event/new/one", true}, {"maps/event-other", false}, {"maps/Event", false},
		{".", false}, {"maps/event/../secret", false},
	} {
		if got := subtree.Covers(Selector{Path: tc.path, Mode: "exact"}); got != tc.want {
			t.Errorf("subtree %s = %v", tc.path, got)
		}
	}
	root := Grant{Action: "files.stat", Selectors: []Selector{{Path: ".", Mode: "subtree"}}}
	if !root.Covers(Selector{Mode: "exact", Path: "."}) {
		t.Fatal("cannot stat root")
	}
	exact := Grant{Action: "files.list", Selectors: []Selector{{Path: "a", Mode: "exact"}}}
	if exact.Covers(Selector{Path: "a", Mode: "subtree"}) || exact.Covers(Selector{Path: "a/b", Mode: "exact"}) {
		t.Fatal("exact selector expanded")
	}
	unselected := Grant{Action: "files.read"}
	if unselected.Covers(Selector{Path: "data", Mode: "exact"}) {
		t.Fatal("empty path grant")
	}
	if (Grant{Action: "power.future"}).Covers(Selector{}) {
		t.Fatal("unknown action")
	}
	if !(Grant{Action: "power.restart"}).Covers(Selector{}) || (Grant{Action: "power.restart"}).Covers(Selector{Field: "extra"}) {
		t.Fatal("unparameterized action")
	}
	for _, g := range []Grant{
		{Action: "power.future"}, {Action: "server.view", Selectors: []Selector{{}}},
		{Action: "files.read", Selectors: []Selector{{Path: ".", Mode: "exact"}}},
		{Action: "files.read", Selectors: []Selector{{Path: "data", Mode: "exact", Template: "unverified"}}},
		{Action: "actions.run", Selectors: []Selector{{ActionID: "pause-match"}}},
		{Action: "settings.security.edit", Selectors: []Selector{{Field: "unknown"}}},
		{Action: "settings.game.edit", Selectors: []Selector{{Field: "KEY"}}},
		{Action: "settings.general.view", Selectors: []Selector{{Field: "description"}, {Field: "description"}}},
	} {
		if err := ValidateGrant(g); err == nil {
			t.Errorf("accepted %+v", g)
		}
	}
}

func TestValidateLocalSelector(t *testing.T) {
	for _, tc := range []struct {
		id string
		s  Selector
		ok bool
	}{
		{"server.view", Selector{}, true},
		{"power.restart", Selector{Field: "extra"}, false},
		{"actions.run", Selector{ActionID: "kick-player"}, true},
		{"actions.run", Selector{ActionID: "Module/Name"}, false},
		{"actions.run", Selector{ActionID: "kick-player", Field: "extra"}, false},
		{"actions.run", Selector{ActionID: "one", Template: "foreign"}, false},
		{"files.read", Selector{Path: "maps/one", Mode: "exact"}, true},
		{"files.read", Selector{Path: "maps/one", Mode: "unknown"}, false},
		{"settings.resources.edit", Selector{Field: "requests.cpu"}, true},
		{"settings.general.edit", Selector{Field: "image"}, false},
		{"settings.game.edit", Selector{Field: "AUTOSAVE_INTERVAL"}, true},
		{"metrics.view", Selector{Field: "server-fps"}, true},
		{"settings.environment.view", Selector{Field: "*"}, false},
		{"unknown", Selector{}, false},
	} {
		if ok := ValidateLocalSelector(tc.id, tc.s) == nil; ok != tc.ok {
			t.Errorf("%s %+v = %v", tc.id, tc.s, ok)
		}
	}
}
