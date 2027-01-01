package archive

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"path"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	// kindGameplane marks an archive written by Gameplane (manifest at the root).
	kindGameplane = "gameplane"
	// kindPlain marks any other archive, unpacked as the "data" volume.
	kindPlain = "plain"
	// legacyFolder is the single data folder of capture format 1 archives.
	legacyFolder = "data"
	// plainVolume is the volume a plain archive is placed in.
	plainVolume = "data"
	// maxSymlinkTargetBytes caps the stored target of a zip symlink.
	maxSymlinkTargetBytes = 4096
	// zipFileMode and zipDirMode replace the stored permissions of zip entries.
	zipFileMode fs.FileMode = 0o644
	zipDirMode  fs.FileMode = 0o755
)

// errSizeLimit reports that the unpacked content exceeds the configured cap.
var errSizeLimit = errors.New("unpacked size limit exceeded")

// errEntryLimit reports that the archive has more entries than the staging
// volume has inodes for.
var errEntryLimit = errors.New("archive entry limit exceeded")

// UnpackOptions configures one Unpack run.
type UnpackOptions struct {
	// Format is the archive format: "tar.gz" or "zip".
	Format string
	// Plain forces plain handling even when a Gameplane manifest is present.
	Plain bool
	// MaxBytes caps the bytes written to the unpacked tree.
	MaxBytes int64
}

// UnpackResult describes an unpacked archive.
type UnpackResult struct {
	// Kind is kindGameplane or kindPlain.
	Kind string
	// Manifest is the decoded manifest of a Gameplane archive, nil otherwise.
	Manifest *Manifest
	// UnpackedBytes counts the file content written, hard link copies included.
	UnpackedBytes int64
	// Volumes lists the volume folders under volumes/ that hold data.
	Volumes []string
	// ZipPermissionsReset is true when zip entry permissions were replaced.
	ZipPermissionsReset bool
	// TopFolder is the single top-level folder every entry of a plain archive
	// sits under, or "". It is kept in the unpacked tree.
	TopFolder string
}

// entryKind classifies one archive entry.
type entryKind int

const (
	entryFile entryKind = iota
	entryDir
	entrySymlink
	entryHardlink
	entrySpecial
)

// Unpack extracts the archive at archivePath into root, which must exist and
// be empty. Refused entries (absolute or ".." names, escaping symlinks, absolute
// symlinks in an archive without a manifest, hard links outside the archive,
// devices and FIFOs, or content above opts.MaxBytes) abort the run with an error
// that names the entry.
//
// A Gameplane archive (its first entry is the manifest) is laid out as
// volumes/<name>/ per its manifest. Any other archive is placed under
// volumes/data/ exactly as archived. When every entry of such an archive sits
// under one top folder, the result names it: the user chooses before the copy
// whether that folder or its contents fill the data volume.
func Unpack(archivePath, root string, opts UnpackOptions) (UnpackResult, error) {
	if opts.MaxBytes <= 0 {
		return UnpackResult{}, errors.New("unpack size limit must be positive")
	}
	if opts.Format != "tar.gz" && opts.Format != "zip" {
		return UnpackResult{}, fmt.Errorf("unsupported archive format %q", opts.Format)
	}
	sc, err := scanArchive(archivePath, opts)
	if err != nil {
		return UnpackResult{}, err
	}
	lay := newLayout(sc)

	rootFD, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return UnpackResult{}, fmt.Errorf("open unpack root: %w", err)
	}
	defer func() { _ = unix.Close(rootFD) }()

	// The staging volume holds at most as many entries as it has inodes. A
	// filesystem that reports none gets no cap.
	var st unix.Statfs_t
	if err := unix.Fstatfs(rootFD, &st); err != nil {
		return UnpackResult{}, fmt.Errorf("statfs unpack root: %w", err)
	}
	// A count beyond int64 cannot be reached by an archive; treat it as no cap.
	var maxEntries int64
	if st.Files <= math.MaxInt64 {
		maxEntries = int64(st.Files)
	}
	x := &extractor{
		rootFD:     rootFD,
		max:        opts.MaxBytes,
		maxEntries: maxEntries,
		zip:        opts.Format == "zip",
		absLinks:   !lay.plain,
		files:      map[string]int64{},
		dirs:       map[string]fs.FileMode{},
	}
	if lay.plain {
		// A plain archive always has its volume, even when it is empty.
		fd, err := openDirAt(rootFD, path.Join("volumes", plainVolume), true)
		if err != nil {
			return UnpackResult{}, err
		}
		_ = unix.Close(fd)
	}
	if err := x.extractAll(archivePath, opts.Format, lay); err != nil {
		return UnpackResult{}, err
	}
	if err := x.applyDirModes(); err != nil {
		return UnpackResult{}, err
	}

	res := UnpackResult{
		Kind:                sc.kind,
		Manifest:            sc.manifest,
		UnpackedBytes:       x.written,
		Volumes:             volumeDirs(root, sc, lay),
		ZipPermissionsReset: opts.Format == "zip",
		TopFolder:           sc.wrapper,
	}
	return res, nil
}

// scanResult is what the first pass learns about an archive.
type scanResult struct {
	kind     string
	manifest *Manifest
	// wrapper is the single top-level folder every entry sits under, or "".
	wrapper string
}

// scanArchive reads every entry header of the archive (bodies are only read
// for the manifest) to detect the archive kind and any wrapping folder.
func scanArchive(p string, opts UnpackOptions) (scanResult, error) {
	s, err := openStream(p, opts.Format)
	if err != nil {
		return scanResult{}, err
	}
	defer func() { _ = s.close() }()

	sc := scanResult{kind: kindPlain}
	var (
		first   = true
		seen    bool
		wrapOK  = true
		wrapper string
	)
	for {
		e, err := s.next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return scanResult{}, err
		}
		name, err := cleanEntryName(e.name)
		if err != nil {
			return scanResult{}, err
		}
		if first && name == ManifestName && e.kind == entryFile && !opts.Plain {
			body, err := s.body()
			if err != nil {
				return scanResult{}, err
			}
			m, err := DecodeManifest(body)
			if err != nil {
				return scanResult{}, fmt.Errorf("archive manifest: %w", err)
			}
			sc.kind = kindGameplane
			sc.manifest = &m
		}
		first = false
		if name == "" {
			continue
		}
		elems := strings.Split(name, "/")
		deeper := len(elems) > 1 || e.kind == entryDir
		if !seen {
			wrapper = elems[0]
			seen = true
		}
		if elems[0] != wrapper || !deeper {
			wrapOK = false
		}
	}
	if sc.kind == kindPlain && seen && wrapOK {
		sc.wrapper = wrapper
	}
	return sc, nil
}

// layout maps archive names to their place under the unpacked root.
type layout struct {
	plain     bool
	gameplane bool
	legacy    bool
	// folders lists the capture format 2 volume folders ("volumes/<name>").
	folders []string
}

func newLayout(sc scanResult) layout {
	l := layout{plain: sc.kind == kindPlain}
	if sc.kind != kindGameplane {
		return l
	}
	l.gameplane = true
	for _, v := range sc.manifest.Volumes {
		if v.Folder == legacyFolder {
			l.legacy = true
			continue
		}
		l.folders = append(l.folders, v.Folder)
	}
	return l
}

// dest returns the path under the unpacked root for an archive name, and
// false when the entry is dropped. Entries outside the layout are an error.
func (l layout) dest(name string, dir bool) (string, bool, error) {
	var dst string
	if l.gameplane {
		if name == ManifestName {
			return "", false, nil
		}
		d, ok := l.gameplaneDest(name)
		if !ok {
			return "", false, fmt.Errorf("entry %q is outside the volumes in the archive manifest", name)
		}
		dst = d
	} else {
		dst = path.Join("volumes", plainVolume, name)
	}
	if !dir && (dst == "volumes" || path.Dir(dst) == "volumes") {
		return "", false, fmt.Errorf("entry %q must be a directory", name)
	}
	return dst, true, nil
}

func (l layout) gameplaneDest(name string) (string, bool) {
	if name == "volumes" {
		return name, true
	}
	if l.legacy {
		if name == legacyFolder {
			return path.Join("volumes", legacyFolder), true
		}
		if strings.HasPrefix(name, legacyFolder+"/") {
			return path.Join("volumes", name), true
		}
	}
	for _, f := range l.folders {
		if name == f || strings.HasPrefix(name, f+"/") {
			return name, true
		}
	}
	return "", false
}

// cleanEntryName validates a raw archive name and returns its clean form. The
// empty result names the archive root, which carries nothing to extract.
func cleanEntryName(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("entry with an empty name")
	}
	if strings.ContainsRune(raw, 0) {
		return "", fmt.Errorf("entry %q: name contains a NUL byte", raw)
	}
	if strings.HasPrefix(raw, "/") {
		return "", fmt.Errorf("entry %q: absolute path", raw)
	}
	for _, el := range strings.Split(raw, "/") {
		if el == ".." {
			return "", fmt.Errorf("entry %q: parent directory reference", raw)
		}
	}
	name := path.Clean(raw)
	if name == "." {
		return "", nil
	}
	return name, nil
}
