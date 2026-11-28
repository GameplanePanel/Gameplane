package rcon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGamePasswordFileRotation(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "config")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "password")
	resolve := PasswordFromFile(root, path)
	for _, value := range []string{"first", "second"} {
		next := filepath.Join(dir, "next")
		if err := os.WriteFile(next, []byte(value+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(next, path); err != nil {
			t.Fatal(err)
		}
		if got, err := resolve(); err != nil || got != value {
			t.Fatalf("rotated game password = %q, %v", got, err)
		}
	}
}

func TestGamePasswordFileRefusesInvalidReplacements(t *testing.T) {
	root := t.TempDir()
	for _, component := range []string{"parent", "leaf"} {
		t.Run(component, func(t *testing.T) {
			dir := filepath.Join(root, component)
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(dir, "password")
			if err := os.WriteFile(file, []byte("initial"), 0o600); err != nil {
				t.Fatal(err)
			}
			resolve := PasswordFromFile(root, file)
			if got, err := resolve(); err != nil || got != "initial" {
				t.Fatalf("initial password = %q, %v", got, err)
			}
			replaced := file
			if component == "parent" {
				replaced = dir
			}
			// An absolute link is invalid beneath a pinned directory, even
			// when its target is another fixture in the same temporary tree.
			if err := os.Rename(replaced, replaced+".old"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(replaced+".old", replaced); err != nil {
				t.Fatal(err)
			}
			if got, err := resolve(); err == nil || got != "" {
				t.Fatalf("accepted replaced %s", component)
			}
		})
	}

	if got, err := PasswordFromFile(root, filepath.Join(root, "leaf"))(); err == nil || got != "" {
		t.Fatal("accepted a directory")
	}
	large := filepath.Join(root, "large")
	if err := os.WriteFile(large, []byte(strings.Repeat("p", maxPasswordFileBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := PasswordFromFile(root, large)(); err == nil || got != "" {
		t.Fatal("accepted an oversized password")
	}
}

func TestProjectedPasswordFileRotation(t *testing.T) {
	volume := t.TempDir()
	file := filepath.Join(volume, "password")
	if err := os.Symlink("..data/password", file); err != nil {
		t.Fatal(err)
	}
	resolve := PasswordFromFile(t.TempDir(), file)
	for _, version := range []string{"..v1", "..v2"} {
		dir := filepath.Join(volume, version)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "password"), []byte(version), 0o600); err != nil {
			t.Fatal(err)
		}
		next := filepath.Join(volume, "..next")
		if err := os.Symlink(version, next); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(next, filepath.Join(volume, "..data")); err != nil {
			t.Fatal(err)
		}
		if got, err := resolve(); err != nil || got != version {
			t.Fatalf("projected password = %q, %v", got, err)
		}
	}
}
