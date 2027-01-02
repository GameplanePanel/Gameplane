package archive

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// rawEntry is one archive entry as the format reader reports it.
type rawEntry struct {
	name     string
	kind     entryKind
	mode     fs.FileMode
	linkname string
}

// entryStream reads the entries of one archive in order.
type entryStream interface {
	// next advances to the next entry and returns io.EOF after the last one.
	next() (rawEntry, error)
	// body returns the content of the entry last returned by next.
	body() (io.Reader, error)
	close() error
}

// openStream opens an archive for sequential reading in the given format.
func openStream(p, format string) (entryStream, error) {
	switch format {
	case "tar.gz":
		return openTarStream(p)
	case "zip":
		return openZipStream(p)
	}
	return nil, fmt.Errorf("unsupported archive format %q", format)
}

// tarStream reads a gzip-compressed tar archive.
type tarStream struct {
	f  *os.File
	gz *gzip.Reader
	tr *tar.Reader
}

// openArchiveFile opens the archive at p through a root scoped to its directory.
// The returned file stays valid after the root is closed.
func openArchiveFile(p string) (*os.File, error) {
	dir, err := os.OpenRoot(filepath.Dir(p))
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	return dir.Open(filepath.Base(p))
}

func openTarStream(p string) (*tarStream, error) {
	f, err := openArchiveFile(p)
	if err != nil {
		return nil, fmt.Errorf("open archive: %w", err)
	}
	gz, err := gzip.NewReader(f)
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("read archive: %w", err)
	}
	return &tarStream{f: f, gz: gz, tr: tar.NewReader(gz)}, nil
}

func (s *tarStream) next() (rawEntry, error) {
	var hdr *tar.Header
	for {
		h, err := s.tr.Next()
		if errors.Is(err, io.EOF) {
			// Read the gzip stream to its end so the CRC32 and size
			// trailer are verified, and refuse non-zero trailing data.
			// The drain is capped: zero runs compress about 1000:1, so an
			// unbounded drain would let a small upload cost gigabytes of
			// decompression before extraction even starts.
			var zc zeroChecker
			n, derr := io.Copy(&zc, io.LimitReader(s.gz, maxTarTrailerBytes+1))
			if derr != nil {
				return rawEntry{}, fmt.Errorf("read archive: %w", derr)
			}
			if n > maxTarTrailerBytes {
				return rawEntry{}, fmt.Errorf("read archive: more than %d bytes after tar end marker", maxTarTrailerBytes)
			}
			if zc.dirty {
				return rawEntry{}, errors.New("read archive: unexpected data after tar end marker")
			}
			return rawEntry{}, io.EOF
		}
		if err != nil {
			return rawEntry{}, fmt.Errorf("read archive: %w", err)
		}
		if h.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		hdr = h
		break
	}
	// Masking in int64 first bounds the value to 0o777, so the conversion cannot overflow.
	perm := hdr.Mode & 0o777
	e := rawEntry{name: hdr.Name, mode: fs.FileMode(perm), linkname: hdr.Linkname}
	switch hdr.Typeflag {
	case tar.TypeReg:
		e.kind = entryFile
	case tar.TypeDir:
		e.kind = entryDir
	case tar.TypeSymlink:
		e.kind = entrySymlink
	case tar.TypeLink:
		e.kind = entryHardlink
	default:
		e.kind = entrySpecial
	}
	return e, nil
}

// maxTarTrailerBytes caps the zero padding accepted after the tar end
// marker. tar writers pad to their record size (10 KiB by default); 1 MiB
// leaves room for large blocking factors.
const maxTarTrailerBytes = 1 << 20

// zeroChecker discards writes and records whether any byte was non-zero.
type zeroChecker struct{ dirty bool }

func (z *zeroChecker) Write(p []byte) (int, error) {
	for _, b := range p {
		if b != 0 {
			z.dirty = true
			break
		}
	}
	return len(p), nil
}

func (s *tarStream) body() (io.Reader, error) {
	return s.tr, nil
}

func (s *tarStream) close() error {
	gzErr := s.gz.Close()
	fErr := s.f.Close()
	if gzErr != nil {
		return gzErr
	}
	return fErr
}

// zipStream reads a zip archive in central directory order.
type zipStream struct {
	zr  *zip.ReadCloser
	idx int
	cur io.ReadCloser
}

func openZipStream(p string) (*zipStream, error) {
	zr, err := zip.OpenReader(p)
	if err != nil {
		return nil, fmt.Errorf("read archive: %w", err)
	}
	return &zipStream{zr: zr}, nil
}

func (s *zipStream) next() (rawEntry, error) {
	if s.cur != nil {
		_ = s.cur.Close()
		s.cur = nil
	}
	if s.idx >= len(s.zr.File) {
		return rawEntry{}, io.EOF
	}
	f := s.zr.File[s.idx]
	s.idx++
	m := f.Mode()
	e := rawEntry{name: f.Name, mode: m.Perm()}
	switch {
	case m.IsDir() || strings.HasSuffix(f.Name, "/"):
		e.kind = entryDir
	case m&fs.ModeSymlink != 0:
		e.kind = entrySymlink
		target, err := s.readSymlink(f)
		if err != nil {
			return rawEntry{}, err
		}
		e.linkname = target
	case m.Type()&(fs.ModeDevice|fs.ModeCharDevice|fs.ModeNamedPipe|fs.ModeSocket|fs.ModeIrregular) != 0:
		e.kind = entrySpecial
	default:
		e.kind = entryFile
	}
	return e, nil
}

// readSymlink reads the stored target of a zip symlink entry.
func (s *zipStream) readSymlink(f *zip.File) (string, error) {
	rc, err := f.Open()
	if err != nil {
		return "", fmt.Errorf("open %q: %w", f.Name, err)
	}
	defer func() { _ = rc.Close() }()
	raw, err := io.ReadAll(io.LimitReader(rc, maxSymlinkTargetBytes+1))
	if err != nil {
		return "", fmt.Errorf("read symlink %q: %w", f.Name, err)
	}
	if len(raw) > maxSymlinkTargetBytes {
		return "", fmt.Errorf("symlink %q: target too long", f.Name)
	}
	return string(raw), nil
}

func (s *zipStream) body() (io.Reader, error) {
	f := s.zr.File[s.idx-1]
	rc, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("open %q: %w", f.Name, err)
	}
	s.cur = rc
	return rc, nil
}

func (s *zipStream) close() error {
	if s.cur != nil {
		_ = s.cur.Close()
		s.cur = nil
	}
	return s.zr.Close()
}
