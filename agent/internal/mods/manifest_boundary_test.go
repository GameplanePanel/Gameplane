package mods

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestInvalidManifestCannotAuthorizeUpdatesOrBeReplaced(t *testing.T) {
	const valid = `{"version":1,"mods":{"a.jar":{"provider":"r","projectId":"p"}}}`
	for name, raw := range map[string]string{
		"corrupt":          valid + "[",
		"oversized":        valid + strings.Repeat(" ", manifestByteLimit),
		"newer":            `{"version":2,"mods":{"a.jar":{"provider":"r","projectId":"p"}}}`,
		"unknown metadata": `{"version":1,"mods":{"a.jar":{"provider":"r","projectId":"p","extra":true}}}`,
		"duplicate":        `{"version":1,"mods":{"a.jar":{},"a.jar":{"provider":"r","projectId":"p"}}}`,
		"aliased property": `{"version":1,"mods":{"a.jar":{"provider":"r","ProjectId":"p"}}}`,
		"unsupported key":  `{"version":1,"mods":{"../a.jar":{"provider":"r","projectId":"p"}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			root := secRoot(t)
			if err := root.WriteFile("a.jar", []byte("a"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := root.WriteFile(manifestName, []byte(raw), 0o600); err != nil {
				t.Fatal(err)
			}
			h := &handler{}
			if m := manifestAt(root); len(m.Mods) != 0 {
				t.Fatal("invalid manifest supplied identity")
			}
			if h.replacement(root, "a.jar", &ModMeta{Provider: "r", ProjectID: "p"}) != nil {
				t.Fatal("invalid manifest approved replacement")
			}
			h.updateManifestInRoot(root, func(mods map[string]*ModMeta) { mods["a.jar"] = &ModMeta{Provider: "upload"} })
			if got, err := root.ReadFile(manifestName); err != nil || !bytes.Equal(got, []byte(raw)) {
				t.Fatalf("unreadable ledger overwritten: %v", err)
			}
		})
	}
}

func TestManifestLimitAndConcurrentReplacement(t *testing.T) {
	root := secRoot(t)
	const valid = `{"version":1,"mods":{"a.jar":{"provider":"r","projectId":"p"}}}`
	raw := valid + strings.Repeat(" ", manifestByteLimit-len(valid))
	if err := root.WriteFile(manifestName, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	m := manifestAt(root)
	if len(m.Mods) != 1 {
		t.Fatal("at-limit metadata dropped")
	}
	m.Mods["a.jar"].ProjectName = strings.Repeat("x", manifestByteLimit)
	if err := m.saveInRoot(root); err == nil {
		t.Fatal("oversize manifest saved")
	}
	if got, err := root.ReadFile(manifestName); err != nil || !bytes.Equal(got, []byte(raw)) {
		t.Fatal("oversize output altered existing manifest")
	}
	h := &handler{}
	h.updateManifestInRoot(root, func(mods map[string]*ModMeta) {
		if mods["a.jar"] == nil {
			t.Fatal("lost the reviewed manifest before the swap")
		}
		delete(mods, "a.jar")
		if err := root.Rename(manifestName, "original"); err != nil {
			t.Fatal(err)
		}
		if err := root.WriteFile(manifestName, []byte("changed"), 0o600); err != nil {
			t.Fatal(err)
		}
	})
	if got, err := root.ReadFile(manifestName); err != nil || string(got) != "changed" {
		t.Fatalf("unreviewed replacement deleted: %v", err)
	}
	if entries, err := os.ReadDir(root.Name()); err != nil || len(entries) != 2 {
		t.Fatalf("leaked temporary data: %v %v", entries, err)
	}
}
