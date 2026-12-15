package serveraccess

import (
	"encoding/base64"
	"reflect"
	"strings"
	"testing"
)

func TestLiteralFilePaths(t *testing.T) {
	for _, name := range []string{"mods/[1.20.1] Sodium.jar", "world/backup:12", "a*b?", `a\b`, "file%20name"} {
		p, ok := CanonicalFilePath("/" + name)
		s := Selector{Path: name, Mode: "exact"}
		g := Grant{Action: "files.read", Selectors: []Selector{s}}
		if !ok || p != name || !g.Covers(s) || g.Covers(Selector{Path: "axb1", Mode: "exact"}) {
			t.Errorf("literal selector mismatch for %q", name)
		}
	}
	for _, name := range []string{"a/%2e%2E/b", "a/%252f/b", "../file", "a//b", "a\x00b"} {
		if ValidFilePath(name) {
			t.Errorf("ambiguous path %q", name)
		}
	}
}

func TestFilePolicyWireAndCanonicalPaths(t *testing.T) {
	for raw, want := range map[string]string{"": ".", "/": ".", ".": ".", "dir/file": "dir/file", "/dir/file": "dir/file", "/dir/": "", "/dir//file": "", "dir/../secret": "", "dir/%2f": "", "////": "", "/.": ""} {
		got, ok := CanonicalFilePath(raw)
		if ok != (want != "") || ok && got != want {
			t.Errorf("%q -> %q, %t", raw, got, ok)
		}
	}
	p := FilePolicy{UID: "abc", Allow: map[string][]Selector{"files.stat": {{Path: "notes", Mode: "exact"}}}}
	raw, err := p.Encode()
	if err != nil {
		t.Fatal(err)
	}
	actual, err := DecodeFilePolicy(raw)
	if err != nil || !reflect.DeepEqual(p, actual) {
		t.Fatal(actual, err)
	}
	for _, bad := range []string{"", "%", strings.Repeat("x", 129<<10), base64.RawURLEncoding.EncodeToString([]byte("{}")), base64.RawURLEncoding.EncodeToString([]byte("{"))} {
		if _, err := DecodeFilePolicy(bad); err == nil {
			t.Fatal("invalid policy")
		}
	}
	p.UID = strings.Repeat("x", 97<<10)
	if _, err := p.Encode(); err == nil {
		t.Fatal("oversized policy")
	}
}

func TestFilePolicyBreadcrumbsAndDirectoryMoves(t *testing.T) {
	const list = "files.list"
	p := FilePolicy{UID: "abc", Allow: map[string][]Selector{list: {{Path: "maps/event", Mode: "subtree"}, {Path: "logs/one", Mode: "exact"}}}, Block: map[string][]Selector{list: {{Path: "maps/event/secret", Mode: "subtree"}, {Path: "maps/event", Mode: "exact"}, {Path: "logs/one", Mode: "exact"}}}}
	for _, c := range []struct {
		path                   string
		entry, reachable, tree bool
	}{
		{".", false, true, false}, {"maps", false, true, false}, {"maps/event", false, true, false}, {"maps/event/config", true, true, true}, {"maps/event/secret", false, false, false}, {"maps/event/secret/x", false, false, false}, {"maps/event-old", false, false, false}, {"logs", false, false, false}, {"logs/one", false, false, false}, {"dir/../logs", false, false, false},
	} {
		if p.Allows(list, c.path) != c.entry || p.Reachable(list, c.path) != c.reachable || p.AllowsTree(list, c.path) != c.tree {
			t.Errorf("file policy on %s: allows=%t reachable=%t tree=%t", c.path, p.Allows(list, c.path), p.Reachable(list, c.path), p.AllowsTree(list, c.path))
		}
	}
	delete(p.Block, list)
	if !p.Reachable(list, "logs") || p.AllowsTree(list, "logs") || FileChild(".", "logs") != "logs" {
		t.Fatal("exact path breadcrumb")
	}
	p.Block[list] = []Selector{{Path: ".", Mode: "subtree"}}
	if p.Reachable(list, "maps") {
		t.Fatal("blocked subtree disclosed a breadcrumb")
	}
}

func TestSFTPOpenProbeEffects(t *testing.T) {
	root := Selector{Path: ".", Mode: "subtree"}
	p := FilePolicy{Allow: map[string][]Selector{}, Block: map[string][]Selector{}}
	for _, k := range strings.Fields("read download upload write create list mkdir delete") {
		p.Allow["files."+k] = []Selector{root}
	}
	for _, k := range strings.Fields("read write mkdir delete") {
		if !p.CanProbe(k, "doc") {
			t.Fatal(k)
		}
	}
	for _, k := range strings.Fields("stat invalid") {
		if p.CanProbe(k, "doc") {
			t.Fatal(k)
		}
	}
	p.Block["files.read"] = []Selector{root}
	if p.CanProbe("read", "doc") || !p.CanProbe("write", "doc") {
		t.Fatal("download or new file")
	}
	delete(p.Allow, "files.create")
	if p.CanProbe("write", "doc") {
		t.Fatal("write without overwrite read")
	}
	delete(p.Allow, "files.list")
	if p.CanProbe("mkdir", "doc") || p.CanProbe("delete", "doc") {
		t.Fatal("mutation without view")
	}
}
