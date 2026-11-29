package recoverybuild

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

const steamManifest = `"AppState" {
	"appid" "2394010" "StateFlags" "4" "buildid" "12345678"
	"InstalledDepots" { "2394011" { "manifest" "90876" "buildid" "ignored" } }
}`

func put(t *testing.T, root, rel, data string) {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func expect(t *testing.T, root, identity string, bad bool) {
	t.Helper()
	got, err := Inspect(root)
	if got != identity || (err != nil) != bad {
		t.Fatalf("Inspect = %q, %v; want %q, error=%v", got, err, identity, bad)
	}
}

func TestInstalledGameBuild(t *testing.T) {
	root := t.TempDir()
	expect(t, root, "", false)
	const file = "steamapps/appmanifest_2394010.acf"
	put(t, root, file, steamManifest)
	expect(t, root, "steam:2394010:12345678", false)
	put(t, root, file, strings.Replace(steamManifest, "12345678", "12345679", 1))
	expect(t, root, "steam:2394010:12345679", false)
	put(t, root, "steamapps/appmanifest_123.acf", strings.Replace(steamManifest, "2394010", "123", 1))
	expect(t, root, "", false)
	put(t, root, ".gameplane-build-id", "engine-A:9.0+linux\r\n")
	expect(t, root, "marker:engine-A:9.0+linux", false)
}

func TestInvalidBuildHasNoIdentity(t *testing.T) {
	for _, content := range []string{
		`"Unexpected" {}`, `"AppState"`, `"AppState" { "appid" } `, `"AppState" { "appid" {} }`,
		strings.TrimSuffix(steamManifest, "}"), steamManifest + "garbage",
		strings.Replace(steamManifest, `"4"`, `"6"`, 1),
		strings.Replace(steamManifest, `"2394010"`, `"42"`, 1),
		strings.Replace(steamManifest, `"12345678"`, `"0"`, 1),
		strings.Replace(steamManifest, `"12345678"`, `"123" "buildid" "456"`, 1),
		strings.Replace(steamManifest, `"buildid" "12345678"`, "", 1),
	} {
		root := t.TempDir()
		put(t, root, "steamapps/appmanifest_2394010.acf", content)
		expect(t, root, "", true)
	}
	root := t.TempDir()
	expect(t, filepath.Join(root, "missing"), "", true)
	put(t, root, "steamapps/common/unrelated", "data")
	expect(t, root, "", false)
	put(t, root, "steamapps/appmanifest_invalid.acf", steamManifest)
	expect(t, root, "", true)
	root = t.TempDir()
	put(t, root, "steamapps/appmanifest_9999999999.acf", strings.Replace(steamManifest, "2394010", "9999999999", 1))
	expect(t, root, "", true)
	root = t.TempDir()
	put(t, root, "steamapps/appmanifest_2394010.acf", strings.Repeat(" ", (1<<20)+1))
	expect(t, root, "", true)
	for _, content := range []string{"", "first\nsecond", "a\n\n", "embedded space", strings.Repeat("a", 129)} {
		root := t.TempDir()
		put(t, root, ".gameplane-build-id", content)
		expect(t, root, "", true)
	}
}

func TestReaderRejectsLinksAndSpecialFiles(t *testing.T) {
	outside := t.TempDir()
	put(t, outside, "build", "outside")
	put(t, outside, "appmanifest_2394010.acf", steamManifest)
	for _, tc := range []struct{ link, dest string }{
		{".gameplane-build-id", filepath.Join(outside, "build")},
		{"steamapps", outside},
		{"steamapps/appmanifest_2394010.acf", filepath.Join(outside, "appmanifest_2394010.acf")},
	} {
		root := t.TempDir()
		link := filepath.Join(root, tc.link)
		if err := os.MkdirAll(filepath.Dir(link), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(tc.dest, link); err != nil {
			t.Fatal(err)
		}
		expect(t, root, "", true)
	}
	root := t.TempDir()
	if err := unix.Mkfifo(filepath.Join(root, ".gameplane-build-id"), 0600); err != nil {
		t.Fatal(err)
	}
	expect(t, root, "", true)
}

func TestBuildMarkerMustStillIdentifyTheFileRead(t *testing.T) {
	root := t.TempDir()
	const markerName = ".gameplane-build-id"
	put(t, root, markerName, "first")
	dir, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	name := filepath.Join(root, markerName)
	original, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyRegular(dir, markerName, original, original.Size()-1); err == nil {
		t.Fatal("accepted an incomplete read")
	}
	put(t, root, "new-marker", "other")
	if err := os.Rename(filepath.Join(root, "new-marker"), name); err != nil {
		t.Fatal(err)
	}
	if err := verifyRegular(dir, markerName, original, original.Size()); err == nil {
		t.Fatal("accepted a replacement with the same size")
	}
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	if err := verifyRegular(dir, markerName, original, original.Size()); err == nil {
		t.Fatal("accepted a removed build marker")
	} else if errors.Is(err, errAbsentAtOpen) {
		t.Fatal("classified a marker removed during inspection as initially absent")
	}
	if _, err := readRegular(dir, markerName, 130); !errors.Is(err, errAbsentAtOpen) {
		t.Fatalf("initially absent marker produced %v", err)
	}
}
