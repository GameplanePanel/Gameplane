package archive

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// writeEntryCapArchive writes a tar.gz holding one one-byte file per name.
func writeEntryCapArchive(t *testing.T, names ...string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "archive.tar.gz")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, n := range names {
		if err := tw.WriteHeader(&tar.Header{Name: n, Typeflag: tar.TypeReg, Mode: 0o644, Size: 1}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

// extractWithCap runs extractAll over p with the given entry cap (zero: none).
func extractWithCap(t *testing.T, p string, maxEntries int64) error {
	t.Helper()
	sc, err := scanArchive(p, UnpackOptions{Format: "tar.gz", MaxBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Open(t.TempDir(), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.Close(fd) }()
	x := &extractor{
		rootFD:     fd,
		max:        1 << 20,
		maxEntries: maxEntries,
		files:      map[string]int64{},
		dirs:       map[string]fs.FileMode{},
	}
	return x.extractAll(p, "tar.gz", newLayout(sc))
}

// Three entries under a cap of two are refused by unpack, which names the limit.
func TestExtractAllRefusesMoreEntriesThanCap(t *testing.T) {
	p := writeEntryCapArchive(t, "world/a", "world/b", "world/c")
	if err := extractWithCap(t, p, 2); !errors.Is(err, errEntryLimit) {
		t.Fatalf("error = %v, want errEntryLimit", err)
	}
}

// Exactly as many entries as the cap is accepted, and a zero cap means no cap.
func TestExtractAllAcceptsEntriesWithinCap(t *testing.T) {
	p := writeEntryCapArchive(t, "world/a", "world/b", "world/c")
	if err := extractWithCap(t, p, 3); err != nil {
		t.Fatalf("cap 3 refused 3 entries: %v", err)
	}
	if err := extractWithCap(t, p, 0); err != nil {
		t.Fatalf("zero cap refused entries: %v", err)
	}
}
