package files

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func TestScopedLinkOperationsRequireEveryEffect(t *testing.T) {
	v := newScopedVolume(t)
	put(t, filepath.Join(v.root, "private", "config"), "secret")
	for _, tc := range []struct {
		method, route, block string
	}{
		{"GET", "statfs?path=/", "stat"},
		{"GET", "readlink?path=alias", "stat"},
		{"POST", "setattr?path=alias&size=0", "write"},
		{"POST", "chown?path=alias&uid=1", "read"},
		{"POST", "symlink?path=alias&target=private/config", "read"},
		{"POST", "link?path=alias&target=private/config", "download"},
		{"POST", "link?path=alias&target=private/config", "create"},
		{"POST", "symlink?path=alias&target=private/config", "list"},
	} {
		v.Block = map[string][]sa.Selector{"files." + tc.block: {{Path: "private/config", Mode: "exact"}}}
		v.call(t, tc.method, tc.route, "", http.StatusForbidden)
	}
	v.Block = nil
	v.call(t, "POST", "link?path=alias&target=private/config&target=other", "", 403)
	v.call(t, "POST", "link?path=alias&target=../outside", "", 403)
	v.call(t, "POST", "symlink?path=alias&target=../outside", "", 400)
	v.call(t, "POST", "symlink?path=alias&target=private/config", "", 204)
	if target := v.call(t, "GET", "readlink?path=alias", "", 200); !strings.Contains(target, "private/config") {
		t.Fatalf("link target %s", target)
	}
	v.call(t, "POST", "link?path=hard&target=private/config", "", 204)
	v.call(t, "GET", "statfs?path=/", "", 200)
	v.call(t, "POST", "setattr?path=hard&size=3", "", 204)
	if got := v.call(t, "GET", "read?path=alias", "", 200); got != "sec" {
		t.Fatalf("read through alias: %q", got)
	}
}

func TestScopedLinkAndHardLinkCannotBypassBlocks(t *testing.T) {
	v := newScopedVolume(t)
	source := filepath.Join(v.root, "private", "save")
	put(t, source, "secret")
	put(t, filepath.Join(v.root, "regular"), "allowed")
	if err := os.Link(source, filepath.Join(v.root, "hard")); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{"link": "private/save", "folder": "private"} {
		if err := os.Symlink(target, filepath.Join(v.root, name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"link", "folder/save", "hard"} {
		v.Block = nil
		for _, intent := range []string{"read", "write"} {
			probe := "stat?follow=true&intent=" + intent + "&path="
			body := v.call(t, "GET", probe+name, "", 200)
			var projection map[string]any
			if err := json.Unmarshal([]byte(body), &projection); err != nil || projection["dir"] != false ||
				intent == "read" && projection["size"] != float64(6) || intent == "write" && len(projection) != 1 {
				t.Fatalf("probe %s: %s, %v", intent, body, err)
			}
			v.Block = map[string][]sa.Selector{"files.read": {{Path: "private", Mode: "subtree"}}}
			v.call(t, "GET", probe+name, "", 403)
			v.call(t, "GET", probe+"regular", "", 200)
			v.Block = nil
		}
		v.Block = map[string][]sa.Selector{"files.read": {{Path: "private", Mode: "subtree"}}}
		for _, op := range []string{"read", "download", "archive"} {
			v.call(t, "GET", op+"?path="+name, "", 403)
		}
		v.call(t, "PUT", "stream?offset=1&path="+name, "x", 403)
		v.call(t, "POST", "editopen?keep=true&path="+name, "", 403)
		v.call(t, "POST", "write?path="+name, "x", 403)
		v.Block = map[string][]sa.Selector{"files.stat": {{Path: "private", Mode: "subtree"}}}
		v.call(t, "GET", "stat?follow=true&path="+name, "", 403)
	}
	if got, err := os.ReadFile(source); err != nil || string(got) != "secret" {
		t.Fatalf("blocked source changed: %q, %v", got, err)
	}
}

func TestScopedLinkParentAndReservedNames(t *testing.T) {
	v := newScopedVolume(t)
	put(t, filepath.Join(v.root, "other", ".config"), "ordinary")
	put(t, filepath.Join(v.root, "other", ".gameplane-internal"), "hidden")
	if err := os.Symlink("other", filepath.Join(v.root, "alias")); err != nil {
		t.Fatal(err)
	}
	if raw := v.call(t, "GET", "list?path=alias", "", 200); !strings.Contains(raw, ".config") || strings.Contains(raw, ".gameplane") {
		t.Fatalf("listing: %s", raw)
	}
	v.call(t, "GET", "read?path=alias/.gameplane-internal", "", 400)
	v.Block = map[string][]sa.Selector{"files.mkdir": {{Path: "other", Mode: "subtree"}}}
	v.call(t, "POST", "mkdir?path=alias/new", "", 403)
	v.call(t, "POST", "create?path=alias/new/file", "oops", 403)
	v.Block = map[string][]sa.Selector{"files.list": {{Path: "other", Mode: "subtree"}}}
	v.call(t, "GET", "list?path=alias", "", 403)
	if _, err := os.Stat(filepath.Join(v.root, "other", "new")); !os.IsNotExist(err) {
		t.Fatalf("denied operation created a parent: %v", err)
	}
}
