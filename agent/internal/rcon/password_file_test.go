package rcon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestGamePasswordFileRotation(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "config")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "password")
	resolve := PasswordFromFile(root, path, false)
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
			resolve := PasswordFromFile(root, file, false)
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

	if got, err := PasswordFromFile(root, filepath.Join(root, "leaf"), false)(); err == nil || got != "" {
		t.Fatal("accepted a directory")
	}
	large := filepath.Join(root, "large")
	if err := os.WriteFile(large, []byte(strings.Repeat("p", maxPasswordFileBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := PasswordFromFile(root, large, false)(); err == nil || got != "" {
		t.Fatal("accepted an oversized password")
	}
}

func TestProjectedPasswordFileRotation(t *testing.T) {
	data := t.TempDir()
	volume := filepath.Join(data, "rcon")
	if err := os.Mkdir(volume, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(volume, "password")
	if err := os.Symlink("..data/password", file); err != nil {
		t.Fatal(err)
	}
	resolve := PasswordFromFile(t.TempDir(), file, false)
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
		// A separately mounted Secret nested under data uses its own root.
		f, err := openVolumePassword(volume, "password", unix.RESOLVE_NO_SYMLINKS)
		if err != nil {
			t.Fatal(err)
		}
		got, err := readPasswordFile(f)
		f.Close()
		if err != nil || got != version {
			t.Fatalf("nested projected password = %q, %v", got, err)
		}
	}
	link := filepath.Join(data, "link")
	if err := os.Symlink(volume, link); err != nil {
		t.Fatal(err)
	}
	if f, err := openVolumePassword(link, "password", unix.RESOLVE_NO_SYMLINKS); err == nil {
		f.Close()
		t.Fatal("accepted a symlink to a projected credential directory")
	}
}

func TestPasswordSourceErrors(t *testing.T) {
	root := t.TempDir()
	if _, err := PasswordFromFile(root, root, false)(); err == nil {
		t.Fatal("accepted the data directory as a password file")
	}
	if _, err := PasswordFromFile(root, filepath.Join(root, "password"), true)(); err == nil {
		t.Fatal("projected mode accepted a path other than the operator's fixed Secret path")
	}
	missing := filepath.Join(root, "not-mounted")
	if _, err := PasswordFromFile(missing, filepath.Join(missing, "password"), false)(); err == nil {
		t.Fatal("accepted a missing data mount")
	}
	f, err := os.OpenFile(filepath.Join(root, "write-only"), os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := readPasswordFile(f); err == nil {
		t.Fatal("expected read error from write-only descriptor")
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := readPasswordFile(f); err == nil {
		t.Fatal("expected stat error from closed descriptor")
	}
}

func TestRelativePasswordPathNeedsWorkingDirectory(t *testing.T) {
	root := t.TempDir()
	working := filepath.Join(root, "cwd")
	if err := os.Mkdir(working, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(working)
	if err := os.Remove(working); err != nil {
		t.Fatal(err)
	}
	for _, paths := range [][2]string{{".", filepath.Join(root, "password")}, {root, "password"}} {
		if _, err := PasswordFromFile(paths[0], paths[1], false)(); err == nil {
			t.Fatal("resolved a relative configuration without a working directory")
		}
	}
}
