package serveraccess

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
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
	for _, name := range []string{"a/%2e%2E/b", "a/%252f/b", "x%25%32%66y", "a/.%25%32%45/b", "../file", "a//b", "a\x00b"} {
		if ValidFilePath(name) {
			t.Errorf("ambiguous path %q", name)
		}
	}
}

func TestFilePolicyRejectsMalformedGrantsAndBlocks(t *testing.T) {
	root := Selector{Path: ".", Mode: "subtree"}
	for _, group := range []map[string][]Selector{
		{"files.missing": {root}},
		{"server.view": {root}},
		{"files.read": nil},
		{"files.read": {}},
		{"files.read": {root, root}},
		{"files.read": {{Path: "visible", Mode: "other"}}},
		{"files.read": {{Path: ".", Mode: "exact"}}},
		{"files.read": {{Path: "/other", Mode: "subtree"}}},
		{"files.read": {{Path: "a/%25%32%66", Mode: "exact"}}},
		{"files.read": {{Path: "x", Mode: "exact", Field: "secret"}}},
		{"files.read": {{Path: "x", Mode: "exact", Template: "unresolved", Definition: "old"}}},
	} {
		for _, p := range []FilePolicy{
			{UID: "one", Allow: group},
			{UID: "one", Allow: map[string][]Selector{"files.read": {root}}, Block: group},
		} {
			raw, err := json.Marshal(p)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := p.Encode(); err == nil {
				t.Fatalf("encoded malformed policy: %s", raw)
			}
			if decoded, err := DecodeFilePolicy(base64.RawURLEncoding.EncodeToString(raw)); err == nil || decoded.Allow != nil {
				t.Fatalf("accepted malformed projection %s", raw)
			}
		}
	}
	for _, wire := range []string{
		`{"uid":"one","uid":"two","allow":{}}`,
		`{"uid":"one","allow":{},"blocks":{"files.read":[{"path":".","mode":"subtree"}]}}`,
		`{"uid":"one","allow":{},"block":{"files.read":[{"path":".","mode":"subtree"}]},"block":{}}`,
		`{"uid":"one","allow":{"files.read":[{"path":"a","path":".","mode":"subtree"}]}}`,
		`{"uid":"one","allow":{},"editOwner":"user"}`,
	} {
		if _, err := DecodeFilePolicy(base64.RawURLEncoding.EncodeToString([]byte(wire))); err == nil {
			t.Fatalf("accepted ambiguous policy %s", wire)
		}
	}
}

func TestRootGrantDoesNotReachInvalidPaths(t *testing.T) {
	const list = "files.list"
	p := FilePolicy{Allow: map[string][]Selector{list: {{Path: ".", Mode: "subtree"}}}}
	for _, dir := range []string{"", "/", "../other", "a//b", "a/%252e", "a%25%32%66b", "bad\x00name"} {
		if p.Allows(list, dir) || p.Reachable(list, dir) || p.AllowsTree(list, dir) || p.AllowsChild(dir, list) {
			t.Fatalf("invalid directory became visible: %q", dir)
		}
	}
}

func TestFileRequestRequiresCanonicalSelectorsAndOneOperation(t *testing.T) {
	p := FilePolicy{UID: "one", Allow: map[string][]Selector{}, EditOwner: strings.Repeat("1", 64)}
	for _, action := range Catalog() {
		if action.SelectorKind == PathSelector {
			p.Allow[action.ID] = []Selector{{Path: ".", Mode: "subtree"}}
		}
	}
	for _, tc := range []struct {
		op, query string
		want      bool
	}{
		{"stat", "path=file&intent=write&follow=true", true},
		{"stat", "path=file&intent=", false},
		{"stat", "path=file&intent=read&intent=write", false},
		{"statfs", "path=file&intent=read", false},
		{"readlink", "path=file&intent=mkdir", false},
		{"editopen", "path=x&existing=true", true},
		{"editopen", "path=x&existing=1", false},
		{"editopen", "path=x&excl=true&existing=true", false},
		{"editread", "path=x&id=a&id=b", false},
		{"editcommit", "path=x", false},
		{"setattr", "path=x&path=y", false},
		{"symlink", "path=x&target=/absolute", false},
		{"symlink", "path=dir/x&target=../file", true},
		{"symlink", "path=x&target=foo/%252e", false},
		{"link", "path=x&target=y&target=z", false},
		{"link", "path=x&target=/", false},
		{"link", "path=x&target=/file", true},
		{"write", "path=x&target=z", false},
		{"archiveDownload", "path=x&path=y", true},
		{"archiveCreate", "path=x&dest=out.zip&dest=second.zip", false},
		{"stream", "path=x&offset=-1", false},
		{"stream", "path=x&offset=1", true},
		{"unknown", "path=x", false},
	} {
		q, err := url.ParseQuery(tc.query)
		if err != nil {
			t.Fatal(err)
		}
		if got := p.AllowsFileRequest(tc.op, q); got != tc.want {
			t.Fatalf("%s?%s = %t, want %t", tc.op, tc.query, got, tc.want)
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

func TestRenamePolicyChecksBothPathsAndReplacement(t *testing.T) {
	const from, to = "in/a", "out/b"
	p := FilePolicy{Allow: map[string][]Selector{}, Block: map[string][]Selector{}}
	for _, id := range strings.Fields("rename read delete create list write mkdir") {
		p.Allow["files."+id] = []Selector{{Path: ".", Mode: "subtree"}}
	}
	for _, kind := range []string{"file", "directory"} {
		if !p.AllowsRename(from, to, kind, false) || !p.AllowsRename(from, to, kind, true) {
			t.Fatalf("complete %s grant refused", kind)
		}
		for _, path := range []string{".", from, "../b", "in", "in/a/sub", strings.Repeat("a/", MaxFileDepth) + "b"} {
			if p.AllowsRename(from, path, kind, false) || p.AllowsRename(path, from, kind, false) {
				t.Errorf("invalid %s move involving %q", kind, path)
			}
		}
	}
	if p.AllowsRename(from, to, "unknown", false) {
		t.Fatal("unknown entry type")
	}
	for _, tc := range []struct {
		kind, action, path string
		victimOnly         bool
	}{
		{"file", "rename", from, false}, {"file", "rename", to, false},
		{"file", "delete", from, false}, {"file", "read", from, false},
		{"file", "create", to, false}, {"file", "list", to, false},
		{"file", "write", to, true}, {"file", "read", to, true},
		{"directory", "delete", to, true}, {"directory", "mkdir", to, false},
		{"directory", "list", from + "/later", false}, {"directory", "create", to + "/later", false},
	} {
		action := "files." + tc.action
		p.Block[action] = []Selector{{Path: tc.path, Mode: "exact"}}
		if p.AllowsRename(from, to, tc.kind, true) || p.AllowsRename(from, to, tc.kind, false) != tc.victimOnly {
			t.Errorf("wrong %s move decision with %s blocked on %s", tc.kind, action, tc.path)
		}
		delete(p.Block, action)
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
