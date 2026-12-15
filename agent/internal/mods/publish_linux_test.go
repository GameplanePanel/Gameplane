//go:build linux

package mods

import (
	"errors"
	"os"
	"testing"
)

func TestPartialCleanupNeverRestoresRemovedFiles(t *testing.T) {
	root := secRoot(t)
	for _, d := range []string{"pack", ".ex-temp"} {
		if err := root.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"pack/a", "pack/b", ".ex-temp/new"} {
		if err := root.WriteFile(f, []byte(f), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old, err := root.Lstat("pack")
	if err != nil {
		t.Fatal(err)
	}
	next, err := root.Lstat(".ex-temp")
	if err != nil {
		t.Fatal(err)
	}
	p := modPublication{root: root, name: "pack"}
	err = p.exchangeAndCleanup(".ex-temp", next, old, func(dir string) error {
		if err := root.Remove(dir + "/a"); err != nil {
			t.Fatal(err)
		}
		return os.ErrPermission
	})
	if err != nil {
		t.Fatal(err)
	}
	if !sameEntry(root, "pack", next) || !sameEntry(root, ".ex-temp", old) {
		t.Fatal("incomplete old folder returned to service")
	}
	if _, err := root.Lstat(".ex-temp/a"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("partial cleanup not exercised")
	}
	if content, err := root.ReadFile("pack/new"); err != nil || string(content) != ".ex-temp/new" {
		t.Fatalf("published data unavailable: %v", err)
	}
}
