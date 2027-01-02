package issuer

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Something else in the certificate folder is an error, never a reason to make
// a new CA: only ErrNotFound does that.
func TestFileStoreReportsAFolderItCannotRead(t *testing.T) {
	for _, tc := range []struct {
		name     string
		prepare  func(folder string) error
		notFound bool
	}{
		{"nothing there", func(string) error { return nil }, true},
		{"the generation is gone", func(folder string) error { return os.Symlink("..g1", filepath.Join(folder, dataLink)) }, true},
		{"no link", func(folder string) error { return os.WriteFile(filepath.Join(folder, dataLink), nil, 0o600) }, false},
		{"the generation is a file", func(folder string) error {
			if err := os.WriteFile(filepath.Join(folder, "..g1"), nil, 0o600); err != nil {
				return err
			}
			return os.Symlink("..g1", filepath.Join(folder, dataLink))
		}, false},
		{"a folder instead of a file", func(folder string) error {
			if err := os.MkdirAll(filepath.Join(folder, "..g1", "tls.crt"), 0o700); err != nil {
				return err
			}
			return os.Symlink("..g1", filepath.Join(folder, dataLink))
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			store, err := NewFileStore(dir, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			folder := filepath.Join(dir, CASecret)
			if err := os.Mkdir(folder, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := tc.prepare(folder); err != nil {
				t.Fatal(err)
			}
			_, err = store.GetSecret(t.Context(), "", CASecret)
			if err == nil || errors.Is(err, ErrNotFound) != tc.notFound {
				t.Fatalf("err = %v, want not found = %t", err, tc.notFound)
			}
		})
	}
}

func TestFileStoreReportsAFailedWrite(t *testing.T) {
	inTheWay := func(path string) error {
		if err := os.MkdirAll(path, 0o700); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(path, "kept"), nil, 0o600)
	}
	for _, tc := range []struct {
		name    string
		prepare func(folder string) error
	}{
		{"a file has the folder's name", func(folder string) error { return os.WriteFile(folder, nil, 0o600) }},
		{"the next link is a folder", func(folder string) error { return inTheWay(filepath.Join(folder, "..data_next")) }},
		{"the current link is a folder", func(folder string) error { return inTheWay(filepath.Join(folder, dataLink)) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			store, err := NewFileStore(dir, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := tc.prepare(filepath.Join(dir, CASecret)); err != nil {
				t.Fatal(err)
			}
			if err := store.CreateSecret(t.Context(), &Secret{Name: CASecret, Data: map[string][]byte{"ca.crt": []byte("x")}}); err == nil {
				t.Fatal("the failed write was not reported")
			}
		})
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewFileStore(file, nil, nil); err == nil {
		t.Error("a file was accepted as the certificate folder")
	}
}
