package archive

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/sys/unix"
)

// extractor writes entries below a root directory descriptor. It never
// follows a symlink: every path is walked with openat(O_NOFOLLOW) from the
// root descriptor, so an entry cannot write outside the root through a link
// that an earlier entry created.
type extractor struct {
	rootFD  int
	max     int64
	zip     bool
	written int64
	// absLinks keeps symlinks with an absolute target as they are. It is set for
	// an archive with a Gameplane manifest: the export copies the links of the
	// server's volume unchanged. They are only created, never followed.
	absLinks bool
	// maxEntries caps the entries written (files, directories, links); zero
	// means no cap. entries counts the entries written so far.
	maxEntries int64
	entries    int64
	// files maps the destination of every regular file written to its size,
	// which is what a later hard link may refer to.
	files map[string]int64
	// dirs maps directory destinations to the mode they get at the end.
	dirs map[string]fs.FileMode
}

// extractAll streams the archive and writes every kept entry.
func (x *extractor) extractAll(archivePath, format string, lay layout) error {
	s, err := openStream(archivePath, format)
	if err != nil {
		return err
	}
	defer func() { _ = s.close() }()

	for {
		e, err := s.next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name, err := cleanEntryName(e.name)
		if err != nil {
			return err
		}
		if name == "" {
			continue
		}
		if e.kind == entrySpecial {
			return fmt.Errorf("entry %q: devices, FIFOs and sockets are not allowed", e.name)
		}
		dst, keep, err := lay.dest(name, e.kind == entryDir)
		if err != nil {
			return err
		}
		if !keep {
			continue
		}
		x.entries++
		if x.maxEntries > 0 && x.entries > x.maxEntries {
			return fmt.Errorf("%w (%d entries)", errEntryLimit, x.maxEntries)
		}
		if err := x.entry(s, e, dst, lay); err != nil {
			return fmt.Errorf("entry %q: %w", e.name, err)
		}
	}
}

func (x *extractor) entry(s entryStream, e rawEntry, dst string, lay layout) error {
	switch e.kind {
	case entryDir:
		// The owner always keeps rwx so the copy worker and the game server,
		// which run as the volume owner, can still walk the tree.
		mode := e.mode&0o777 | 0o700
		if x.zip {
			mode = zipDirMode
		}
		return x.mkdir(dst, mode)
	case entryFile:
		// The owner always keeps read and write so the copy worker can read it.
		mode := e.mode&0o777 | 0o600
		if x.zip {
			mode = zipFileMode
		}
		body, err := s.body()
		if err != nil {
			return err
		}
		return x.file(dst, mode, body)
	case entrySymlink:
		return x.symlink(dst, e.linkname)
	case entryHardlink:
		return x.hardlink(dst, e.linkname, lay)
	}
	return errors.New("unsupported entry type")
}

// openDirAt returns a new descriptor for dir, a slash-separated path below
// rootFD. When create is set, missing directories are made. The caller closes
// the result.
func openDirAt(rootFD int, dir string, create bool) (int, error) {
	fd, err := unix.Dup(rootFD)
	if err != nil {
		return -1, fmt.Errorf("duplicate root descriptor: %w", err)
	}
	if dir == "." || dir == "" {
		return fd, nil
	}
	for _, el := range strings.Split(dir, "/") {
		next, err := openNoFollowDir(fd, el, create)
		_ = unix.Close(fd)
		if err != nil {
			return -1, err
		}
		fd = next
	}
	return fd, nil
}

// openNoFollowDir opens one directory component below dirFD without following
// a symlink, creating it when create is set and it is missing.
func openNoFollowDir(dirFD int, name string, create bool) (int, error) {
	flags := unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	fd, err := unix.Openat(dirFD, name, flags, 0)
	if errors.Is(err, unix.ENOENT) && create {
		if err := unix.Mkdirat(dirFD, name, 0o755); err != nil && !errors.Is(err, unix.EEXIST) {
			return -1, fmt.Errorf("create directory %q: %w", name, err)
		}
		fd, err = unix.Openat(dirFD, name, flags, 0)
	}
	if err != nil {
		return -1, fmt.Errorf("directory %q: %w", name, err)
	}
	return fd, nil
}

// parentFD returns a descriptor for the directory that holds name, creating
// missing parents, and the base name inside it.
func (x *extractor) parentFD(name string) (int, string, error) {
	fd, err := openDirAt(x.rootFD, path.Dir(name), true)
	if err != nil {
		return -1, "", err
	}
	return fd, path.Base(name), nil
}

func (x *extractor) mkdir(dst string, mode fs.FileMode) error {
	pfd, base, err := x.parentFD(dst)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(pfd) }()
	if err := unix.Mkdirat(pfd, base, 0o755); err != nil && !errors.Is(err, unix.EEXIST) {
		return fmt.Errorf("create directory: %w", err)
	}
	fd, err := openNoFollowDir(pfd, base, false)
	if err != nil {
		return err
	}
	_ = unix.Close(fd)
	delete(x.files, dst)
	x.dirs[dst] = mode
	return nil
}

// createFile creates base in pfd exclusively. An existing entry of that name
// is replaced (unlinked, never followed); a directory is refused by unlink.
func createFile(pfd int, base string) (int, error) {
	flags := unix.O_WRONLY | unix.O_CREAT | unix.O_EXCL | unix.O_NOFOLLOW | unix.O_CLOEXEC
	fd, err := unix.Openat(pfd, base, flags, 0o600)
	if errors.Is(err, unix.EEXIST) {
		if err := unix.Unlinkat(pfd, base, 0); err != nil {
			return -1, fmt.Errorf("replace existing entry: %w", err)
		}
		fd, err = unix.Openat(pfd, base, flags, 0o600)
	}
	return fd, err
}

func (x *extractor) file(dst string, mode fs.FileMode, body io.Reader) error {
	pfd, base, err := x.parentFD(dst)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(pfd) }()
	fd, err := createFile(pfd, base)
	if err != nil {
		return fmt.Errorf("create file: %w", err)
	}
	f := os.NewFile(uintptr(fd), base)

	limit := x.max - x.written
	n, err := io.Copy(f, io.LimitReader(body, limit+1))
	if err != nil {
		_ = f.Close()
		return fmt.Errorf("write file: %w", err)
	}
	if n > limit {
		_ = f.Close()
		return fmt.Errorf("%w (%d bytes)", errSizeLimit, x.max)
	}
	if err := f.Chmod(mode); err != nil {
		_ = f.Close()
		return fmt.Errorf("set mode: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close file: %w", err)
	}
	x.written += n
	x.files[dst] = n
	return nil
}

// checkLinkTarget refuses a symlink target that could let the link reach
// outside the unpacked root. The target is walked from the link's directory
// over the tree extracted so far. Each step is checked against the real tree:
// ".." steps up one directory, and a component that is an existing symlink is
// refused, so no chain of links is followed while it is checked. A ".." that
// follows a component which is missing or not a directory is refused too,
// because a later entry may still create or change that component. Directories
// cannot be replaced by a later entry, so a validated ".." chain stays inside
// the root.
func (x *extractor) checkLinkTarget(dst, target string) error {
	// pos holds the directories from the root to the current position. The
	// link's own directory exists (parentFD created it) and is a real directory.
	pos := dirPos(dst)
	// floor keeps a link inside its own volume: under volumes/<name>/ a ".."
	// may not climb above that folder, because each volume is copied to its
	// own target claim and a link into a sibling volume would point outside it.
	floor := 0
	if len(pos) >= 2 && pos[0] == "volumes" {
		floor = 2
	}
	return x.checkTargetFrom(pos, floor, target)
}

// dirPos returns the directories of the slash-separated path p, from the root
// down to its parent. A name at the top level has none.
func dirPos(p string) []string {
	if d := path.Dir(p); d != "." {
		return strings.Split(d, "/")
	}
	return nil
}

// checkTargetFrom checks the symlink target from the directory pos, which is
// below the root descriptor x.rootFD. A ".." may not climb to floor or above.
// checkLinkTarget applies it to a link being extracted; the copy of a dropped
// top folder applies it with floor 0 to the links already in the staged tree.
func (x *extractor) checkTargetFrom(pos []string, floor int, target string) error {
	if target == "" {
		return errors.New("symlink with an empty target")
	}
	if strings.ContainsRune(target, 0) {
		return errors.New("symlink target contains a NUL byte")
	}
	if strings.HasPrefix(target, "/") {
		return fmt.Errorf("absolute symlink target %q", target)
	}
	// stable is true while every component of pos is an existing directory.
	stable := true
	for _, el := range strings.Split(target, "/") {
		switch el {
		case "", ".":
			continue
		case "..":
			if len(pos) <= floor {
				return fmt.Errorf("symlink target %q escapes its volume folder", target)
			}
			if !stable {
				return fmt.Errorf("symlink target %q steps up through an entry not yet extracted", target)
			}
			pos = pos[:len(pos)-1]
			continue
		}
		pos = append(pos, el)
		if !stable {
			continue
		}
		// Every earlier component is a real directory, so the kernel does not
		// follow a link while resolving this path; only the last one is inspected.
		rel := strings.Join(pos, "/")
		var st unix.Stat_t
		err := unix.Fstatat(x.rootFD, rel, &st, unix.AT_SYMLINK_NOFOLLOW)
		switch {
		case errors.Is(err, unix.ENOENT), errors.Is(err, unix.ENOTDIR):
			stable = false
		case err != nil:
			return fmt.Errorf("inspect symlink target %q: %w", target, err)
		case st.Mode&unix.S_IFMT == unix.S_IFLNK:
			return fmt.Errorf("symlink target %q passes through existing symlink %q", target, rel)
		case st.Mode&unix.S_IFMT != unix.S_IFDIR:
			stable = false
		}
	}
	return nil
}

// keepsAbsolute reports whether a link is restored with its absolute target.
// Only a link inside a volume folder qualifies: "volumes" and the volume folders
// themselves are opened by path later, so they must never be links elsewhere.
func (x *extractor) keepsAbsolute(dst, target string) bool {
	pos := dirPos(dst)
	return x.absLinks && len(pos) >= 2 && pos[0] == "volumes" &&
		strings.HasPrefix(target, "/") && !strings.ContainsRune(target, 0)
}

func (x *extractor) symlink(dst, target string) error {
	pfd, base, err := x.parentFD(dst)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(pfd) }()
	if !x.keepsAbsolute(dst, target) {
		if err := x.checkLinkTarget(dst, target); err != nil {
			return err
		}
	}
	err = unix.Symlinkat(target, pfd, base)
	if errors.Is(err, unix.EEXIST) {
		if err := unix.Unlinkat(pfd, base, 0); err != nil {
			return fmt.Errorf("replace existing entry: %w", err)
		}
		err = unix.Symlinkat(target, pfd, base)
	}
	if err != nil {
		return fmt.Errorf("create symlink: %w", err)
	}
	// The name now holds a symlink: a later hard link must not reuse the
	// regular file recorded earlier under the same name.
	delete(x.files, dst)
	return nil
}

// hardlink links dst to a regular file extracted earlier in this run. The
// linked content counts against the size cap again, because a copy of it is
// made when the volume is restored.
func (x *extractor) hardlink(dst, rawTarget string, lay layout) error {
	t, err := cleanEntryName(rawTarget)
	if err != nil {
		return fmt.Errorf("hard link target: %w", err)
	}
	if t == "" {
		return errors.New("hard link target is the archive root")
	}
	td, keep, err := lay.dest(t, false)
	if err != nil {
		return fmt.Errorf("hard link target: %w", err)
	}
	if !keep {
		return fmt.Errorf("hard link target %q is not part of the archive layout", rawTarget)
	}
	size, ok := x.files[td]
	if !ok {
		return fmt.Errorf("hard link target %q is outside the archive or not yet extracted", rawTarget)
	}
	if limit := x.max - x.written; size > limit {
		return fmt.Errorf("%w (%d bytes)", errSizeLimit, x.max)
	}

	tfd, err := openDirAt(x.rootFD, path.Dir(td), false)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(tfd) }()
	pfd, base, err := x.parentFD(dst)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(pfd) }()
	tbase := path.Base(td)
	var st unix.Stat_t
	if err := unix.Fstatat(tfd, tbase, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return fmt.Errorf("hard link target %q is not a regular file: %w", rawTarget, err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return fmt.Errorf("hard link target %q is not a regular file", rawTarget)
	}
	err = unix.Linkat(tfd, tbase, pfd, base, 0)
	if errors.Is(err, unix.EEXIST) {
		if err := unix.Unlinkat(pfd, base, 0); err != nil {
			return fmt.Errorf("replace existing entry: %w", err)
		}
		err = unix.Linkat(tfd, tbase, pfd, base, 0)
	}
	if err != nil {
		return fmt.Errorf("create hard link: %w", err)
	}
	x.written += size
	x.files[dst] = size
	return nil
}

// applyDirModes sets the final mode of every directory from the archive. The
// deepest directories go first so a restrictive parent does not block them.
func (x *extractor) applyDirModes() error {
	names := make([]string, 0, len(x.dirs))
	for n := range x.dirs {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool {
		return strings.Count(names[i], "/") > strings.Count(names[j], "/")
	})
	for _, n := range names {
		fd, err := openDirAt(x.rootFD, n, false)
		if err != nil {
			return fmt.Errorf("entry %q: %w", n, err)
		}
		err = unix.Fchmod(fd, uint32(x.dirs[n].Perm()))
		_ = unix.Close(fd)
		if err != nil {
			return fmt.Errorf("entry %q: set mode: %w", n, err)
		}
	}
	return nil
}

// volumeDirs lists the volume folders that exist after unpacking, in manifest
// order. Gameplane archives use the folder name; a legacy data/ folder is "data".
func volumeDirs(root string, sc scanResult, lay layout) []string {
	out := []string{}
	names := []string{plainVolume}
	if lay.gameplane {
		names = names[:0]
		for _, v := range sc.manifest.Volumes {
			names = append(names, strings.TrimPrefix(v.Folder, "volumes/"))
		}
	}
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		fi, err := os.Lstat(filepath.Join(root, "volumes", name))
		if err != nil || !fi.IsDir() {
			continue
		}
		out = append(out, name)
	}
	return out
}
