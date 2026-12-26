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

func TestCoverageRequiresAValidGrant(t *testing.T) {
	want := Selector{Path: "data", Mode: "exact"}
	g := Grant{Action: "files.read", Selectors: []Selector{want}}
	action, ok := Lookup(g.Action)
	if !ok || len(action.Required) == 0 || len(action.Operations) == 0 {
		t.Fatal("missing file read policy")
	}
	action.SelectorKind = NoSelector
	action.Required[0] = "changed"
	action.Operations[0].Name = "changed"
	current, ok := Lookup(g.Action)
	if !ok || current.SelectorKind == action.SelectorKind || current.Required[0] == "changed" || current.Operations[0].Name == "changed" ||
		!g.Covers(want) || g.Covers(Selector{}) {
		t.Fatal("mutating a lookup result changed file read policy or coverage")
	}

	badRef := &PermissionReference{Template: "game", ID: "BAD", Definition: "v1"}
	for _, tc := range []struct {
		grant Grant
		err   string
	}{
		{Grant{Action: g.Action, Selectors: []Selector{{Path: "data", Mode: "exact", Field: "extra"}}}, "invalid or duplicate selector for files.read"},
		{Grant{Action: g.Action, Selectors: []Selector{want, {}}}, "invalid or duplicate selector for files.read"},
		{Grant{Action: g.Action, Selectors: []Selector{want, want}}, "invalid or duplicate selector for files.read"},
		{Grant{Action: g.Action, Selectors: g.Selectors, TemplatePermission: badRef}, "invalid template permission reference for files.read"},
		{Grant{Action: "files.future", Selectors: g.Selectors}, "unknown server action \"files.future\""},
		{Grant{Action: "files.future", Selectors: g.Selectors, TemplatePermission: badRef}, "invalid template permission reference for files.future"},
	} {
		if err := ValidateGrant(tc.grant); err == nil || err.Error() != tc.err {
			t.Errorf("ValidateGrant(%+v) = %v, want %q", tc.grant, err, tc.err)
		}
		if tc.grant.Covers(want) {
			t.Errorf("invalid grant covered %v: %+v", want, tc.grant)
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

func TestAdditionalSettingsKeepExactFieldScope(t *testing.T) {
	for _, pair := range [][3]string{
		{"lifecycle", "terminationGracePeriodSeconds", "stopGracePeriodSeconds"},
		{"networking", "loadBalancerClass", "addressPool"},
		{"networking", "tunnel.frp.caCertificate", "tunnel.frp.serverAddr"},
		{"networking", "dns.publicMappings", "dns.publish"},
		{"version", "templateRollout", "version"},
	} {
		for _, verb := range []string{"view", "edit"} {
			field := Selector{Field: pair[1]}
			grant := Grant{Action: "settings." + pair[0] + "." + verb, Selectors: []Selector{field}}
			if err := ValidateGrant(grant); err != nil || !grant.Covers(field) || grant.Covers(Selector{Field: pair[2]}) {
				t.Errorf("%s does not isolate %s from %s: %v", grant.Action, pair[1], pair[2], err)
			}
			grant.Selectors = []Selector{{Field: pair[1] + ".future"}}
			if ValidateGrant(grant) == nil {
				t.Errorf("unknown field accepted for %s", grant.Action)
			}
		}
	}
}
