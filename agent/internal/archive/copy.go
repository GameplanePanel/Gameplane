package archive

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/GameplanePanel/gameplane/agent/internal/recoverybuild"
)

const (
	// targetsDir holds one mount per restored volume: /targets/<logicalName>.
	targetsDir = "/targets"
)

// copyResult is the termination message of a copy run.
type copyResult struct {
	CopiedVolumes []string `json:"copiedVolumes"`
	Error         string   `json:"error,omitempty"`
	// SafetyCopy says what became of the old data (spec 048): one of the
	// safetyCopy* values. A run without ARCHIVE_COPY_SAFETY reports
	// safetyNotTaken; an older worker leaves it out, which reads the same.
	SafetyCopy string `json:"safetyCopy,omitempty"`
	// RestoredVolumes are the volumes put back from the safety copy.
	RestoredVolumes []string `json:"restoredVolumes,omitempty"`
	// RollbackError is why putting the old data back failed.
	RollbackError string `json:"rollbackError,omitempty"`
	// TouchedVolumes, with rollback-failed, are the volumes that may be
	// partly replaced.
	TouchedVolumes []string `json:"touchedVolumes,omitempty"`
}

// copyConfig is the input of one copy run.
type copyConfig struct {
	StagingDir string
	Volumes    []string
	// DropTopFolder is the top folder of a plain archive whose contents, not
	// the folder itself, fill the data volume. Empty copies the tree as staged.
	DropTopFolder string
	// AbsoluteLinks copies symlinks with an absolute target as they are. The
	// operator sets it for an archive with a Gameplane manifest only.
	AbsoluteLinks bool
	// Safety takes a safety copy of every target on the staging volume before
	// any target changes, and puts it back when the copy fails (spec 048).
	Safety bool
}

// copyConfigFromEnv reads ARCHIVE_COPY_VOLUMES, ARCHIVE_STAGING_DIR,
// ARCHIVE_COPY_DROP_TOP_FOLDER, ARCHIVE_COPY_ABSOLUTE_LINKS and
// ARCHIVE_COPY_SAFETY through getenv and validates them.
func copyConfigFromEnv(getenv func(string) string) (copyConfig, error) {
	raw := getenv("ARCHIVE_COPY_VOLUMES")
	if raw == "" {
		return copyConfig{}, errors.New("ARCHIVE_COPY_VOLUMES is required")
	}
	var vols []string
	for _, name := range strings.Split(raw, ",") {
		name = strings.TrimSpace(name)
		if !volumeNamePattern.MatchString(name) {
			return copyConfig{}, fmt.Errorf("ARCHIVE_COPY_VOLUMES: invalid volume name %q", name)
		}
		vols = append(vols, name)
	}
	staging := getenv("ARCHIVE_STAGING_DIR")
	if staging == "" {
		staging = defaultStagingDir
	}
	drop := getenv("ARCHIVE_COPY_DROP_TOP_FOLDER")
	if drop != "" {
		// A plain archive fills one volume, and the folder is one path element.
		if len(vols) != 1 {
			return copyConfig{}, errors.New("ARCHIVE_COPY_DROP_TOP_FOLDER needs exactly one volume")
		}
		if drop == "." || drop == ".." || strings.ContainsAny(drop, "/\\\x00") {
			return copyConfig{}, fmt.Errorf("ARCHIVE_COPY_DROP_TOP_FOLDER: invalid folder name %q", drop)
		}
	}
	return copyConfig{
		StagingDir: staging, Volumes: vols, DropTopFolder: drop,
		AbsoluteLinks: getenv("ARCHIVE_COPY_ABSOLUTE_LINKS") == "true",
		Safety:        getenv("ARCHIVE_COPY_SAFETY") == "true",
	}, nil
}

// runCopy replaces the contents of each target volume with the staged tree and
// returns the process exit code: 0 on success, 1 otherwise. The outcome is
// written to the termination log either way.
func runCopy(opts Options, getenv func(string) string, stderr io.Writer, targets string) int {
	cfg, err := copyConfigFromEnv(getenv)
	untouched := ""
	if getenv("ARCHIVE_COPY_SAFETY") == "true" {
		// Nothing has changed yet, so no old data needs keeping.
		untouched = safetyRemoved
	}
	if err != nil {
		return reportCopy(opts, copyResult{CopiedVolumes: []string{}, Error: err.Error(), SafetyCopy: untouched}, stderr)
	}
	unpacked := filepath.Join(cfg.StagingDir, "unpacked")
	expected := getenv("ARCHIVE_SOURCE_GAME_BUILD")
	if cfg.Safety {
		// The journal of an earlier run is read before the build check.
		return reportCopy(opts, safeCopy(cfg, unpacked, targets, expected), stderr)
	}
	if expected != "" {
		if err := checkCopyBuild(targets, expected); err != nil {
			return reportCopy(opts, copyResult{CopiedVolumes: []string{}, Error: err.Error(), SafetyCopy: untouched}, stderr)
		}
	}
	var copied []string
	if cfg.DropTopFolder != "" {
		copied, err = copyTopFolderContents(unpacked, targets, cfg.Volumes[0], cfg.DropTopFolder)
	} else {
		copied, err = copyVolumes(unpacked, targets, cfg.Volumes, withAbsoluteLinks(cfg.AbsoluteLinks))
	}
	res := copyResult{CopiedVolumes: copied}
	if err != nil {
		res.Error = truncateError(err.Error())
	}
	return reportCopy(opts, res, stderr)
}

// Check before emptying any target volume, including volumes ordered before primary.
func checkCopyBuild(targets, expected string) error {
	build, err := recoverybuild.Inspect(filepath.Join(targets, "primary"))
	if err != nil {
		return fmt.Errorf("inspect target game build: %w", err)
	}
	kind, _, _ := strings.Cut(build, ":")
	sourceKind, _, _ := strings.Cut(expected, ":")
	if build != "" && kind == sourceKind && build != expected {
		return fmt.Errorf("target game build %q differs from archive build %q", build, expected)
	}
	return nil
}

// reportCopy writes the termination message and returns the exit code.
func reportCopy(opts Options, res copyResult, stderr io.Writer) int {
	if res.Error != "" {
		_, _ = fmt.Fprintln(stderr, "copy: "+res.Error)
	}
	if err := WriteTermination(opts.TerminationLog, res); err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	if res.Error != "" {
		return 1
	}
	return 0
}

// copyOption changes how the volumes of one run are copied.
type copyOption func(*preparedVolume)

// withAbsoluteLinks copies symlinks with an absolute target instead of refusing
// the volume. Like every other link they are created, never followed.
func withAbsoluteLinks(allow bool) copyOption {
	return func(v *preparedVolume) { v.absLinks = allow }
}

// copyVolumes copies <stagingUnpacked>/volumes/<name> over <targets>/<name> for
// each name, in order. Every volume is opened and preflighted before any target
// is emptied, so a volume that cannot be restored leaves every target as it
// was. It returns the names copied before any failure.
func copyVolumes(stagingUnpacked, targets string, names []string, opts ...copyOption) ([]string, error) {
	copied := []string{}
	srcs := make([]volumeSource, 0, len(names))
	for _, name := range names {
		srcs = append(srcs, volumeSource{name: name, src: filepath.Join(stagingUnpacked, "volumes", name)})
	}
	vols, err := openVolumes(srcs, targets, opts...)
	if err != nil {
		return copied, err
	}
	defer closeVolumes(vols)
	if err := preflightVolumes(vols); err != nil {
		return copied, err
	}
	for _, v := range vols {
		if err := v.replace(); err != nil {
			return copied, fmt.Errorf("volume %q: %w", v.name, err)
		}
		copied = append(copied, v.name)
	}
	return copied, nil
}

// volumeSource is the staged tree src that fills the target volume name.
type volumeSource struct {
	name, src string
}

// openVolumes opens each staged tree and its target <targets>/<name>. It
// changes nothing; on an error every volume opened so far is closed.
func openVolumes(srcs []volumeSource, targets string, opts ...copyOption) ([]*preparedVolume, error) {
	vols := make([]*preparedVolume, 0, len(srcs))
	for _, s := range srcs {
		v, err := openVolume(s.src, filepath.Join(targets, s.name))
		if err != nil {
			closeVolumes(vols)
			return nil, fmt.Errorf("volume %q: %w", s.name, err)
		}
		v.name = s.name
		for _, opt := range opts {
			opt(v)
		}
		vols = append(vols, v)
	}
	return vols, nil
}

func closeVolumes(vols []*preparedVolume) {
	for _, v := range vols {
		v.close()
	}
}

// dirTime is a directory whose mode and times are set after its contents. path
// is relative to the root of the directory it belongs to.
type dirTime struct {
	path string
	info fs.FileInfo
}

// preparedVolume is one staged volume and its target mount, both opened through
// root-scoped handles and checked to be directories.
type preparedVolume struct {
	name             string
	dst              string
	srcRoot, dstRoot *os.Root
	// absLinks keeps symlinks with an absolute target.
	absLinks bool
}

func (v *preparedVolume) close() {
	_ = v.srcRoot.Close()
	_ = v.dstRoot.Close()
}

// copyVolume empties dst, which must be an existing mount, and copies the tree
// at src into it. Modes, symlinks and modification times are preserved; owner
// is left to the pod's fsGroup. The walk never follows symlinks. Every
// filesystem operation on either side goes through a root-scoped handle, so no
// name can resolve outside src or dst.
func copyVolume(src, dst string) error {
	v, err := openVolume(src, dst)
	if err != nil {
		return err
	}
	defer v.close()
	if err := preflightVolumes([]*preparedVolume{v}); err != nil {
		return err
	}
	return v.replace()
}

// openVolume opens the staged volume src and the target mount dst, both of
// which must be directories. It changes nothing.
func openVolume(src, dst string) (*preparedVolume, error) {
	// os.OpenRoot follows a symlink at the top level; refuse one explicitly so a
	// staged volume folder can never be redirected elsewhere.
	if li, err := os.Lstat(src); err == nil && li.Mode()&fs.ModeSymlink != 0 {
		return nil, errors.New("staged volume is a symlink")
	}
	// os.OpenRoot refuses a path that is not a directory.
	srcRoot, err := os.OpenRoot(src)
	if err != nil {
		return nil, fmt.Errorf("staged volume: %w", err)
	}
	dstRoot, err := os.OpenRoot(dst)
	if err != nil {
		_ = srcRoot.Close()
		return nil, fmt.Errorf("target mount: %w", err)
	}
	return &preparedVolume{dst: dst, srcRoot: srcRoot, dstRoot: dstRoot}, nil
}

// replace empties the target mount and copies the staged tree into it.
func (v *preparedVolume) replace() error {
	if err := clearDir(v.dstRoot); err != nil {
		return err
	}
	return copyTree(v.srcRoot, v.dstRoot, v.absLinks)
}

// copyTree copies the tree under srcRoot into dstRoot, which holds nothing
// but, at most, its own lost+found. Modes, symlinks and modification times are
// kept; a symlink with an absolute target is copied only when absLinks is set.
// The walk never follows symlinks, and a lost+found at the root of srcRoot is
// skipped. replace uses it to fill a target from the staged tree, and the
// safety copy (spec 048) to save a target and to put it back.
func copyTree(srcRoot, dstRoot *os.Root, absLinks bool) error {
	return copyTreeOf(srcRoot, dstRoot, absLinks, false)
}

// copyServerTree copies a server's own tree to or from its safety copy (spec
// 048). Unlike an uploaded tree it may hold named pipes, which are recreated,
// and Unix sockets, which are left out: they mean nothing without the process
// that listened on them.
func copyServerTree(srcRoot, dstRoot *os.Root) error {
	return copyTreeOf(srcRoot, dstRoot, true, true)
}

func copyTreeOf(srcRoot, dstRoot *os.Root, absLinks, serverTree bool) error {
	var dirs []dirTime
	err := fs.WalkDir(srcRoot.FS(), ".", func(rel string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case rel == ".":
			dirs = append(dirs, dirTime{path: ".", info: info})
			return nil
		case rel == lostAndFound && info.IsDir():
			// The target keeps its own lost+found (clearDir); a staged one from
			// another filesystem is not game data.
			return fs.SkipDir
		case info.IsDir():
			if err := dstRoot.Mkdir(rel, 0o700); err != nil {
				return fmt.Errorf("create directory %q: %w", rel, err)
			}
			dirs = append(dirs, dirTime{path: rel, info: info})
			return nil
		case info.Mode().IsRegular():
			return copyFile(srcRoot, dstRoot, rel, info)
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := srcRoot.Readlink(rel)
			if err != nil {
				return fmt.Errorf("read symlink %q: %w", rel, err)
			}
			if filepath.IsAbs(target) && !absLinks {
				return fmt.Errorf("symlink %q has an absolute target", rel)
			}
			if err := dstRoot.Symlink(target, rel); err != nil {
				return fmt.Errorf("create symlink %q: %w", rel, err)
			}
			return nil
		case serverTree && info.Mode()&fs.ModeSocket != 0:
			return nil
		case serverTree && info.Mode()&fs.ModeNamedPipe != 0:
			return makeFifo(dstRoot, rel, info)
		}
		return fmt.Errorf("entry %q: unsupported file type", rel)
	})
	if err != nil {
		return err
	}
	// Deepest directories first, so a read-only parent is fixed after its children.
	// The mount point itself is often owned by root rather than the worker, so a
	// refused mode or time change there keeps the mount as it is.
	for i := len(dirs) - 1; i >= 0; i-- {
		dt := dirs[i]
		if err := dstRoot.Chmod(dt.path, dt.info.Mode().Perm()); err != nil && !mountPointRefused(dt.path, err) {
			return fmt.Errorf("set directory mode: %w", err)
		}
		if err := dstRoot.Chtimes(dt.path, dt.info.ModTime(), dt.info.ModTime()); err != nil && !mountPointRefused(dt.path, err) {
			return fmt.Errorf("set directory times: %w", err)
		}
	}
	return nil
}

// makeFifo recreates named pipe rel of a server tree under dst with its mode
// and times. Its parent is a directory this run created, so the path cannot
// leave dst.
func makeFifo(dst *os.Root, rel string, info fs.FileInfo) error {
	name := filepath.Join(dst.Name(), rel)
	if err := unix.Mkfifo(name, uint32(info.Mode().Perm())); err != nil {
		return fmt.Errorf("create named pipe %q: %w", rel, err)
	}
	if err := dst.Chmod(rel, info.Mode().Perm()); err != nil {
		return fmt.Errorf("set named pipe mode %q: %w", rel, err)
	}
	if err := dst.Chtimes(rel, info.ModTime(), info.ModTime()); err != nil {
		return fmt.Errorf("set named pipe times %q: %w", rel, err)
	}
	return nil
}

// preflightVolume refuses a staged volume that the target mount cannot hold. It
// runs before clearDir empties the mount, so a refused restore leaves the data
// as it was. The staged tree is measured in blocks of the target's filesystem:
// a regular file takes its size rounded up to whole blocks, and a directory or
// symlink takes one block of metadata. Every entry takes one inode. The tree is
// compared with the mount's total blocks and inodes: a tree larger than the
// whole filesystem cannot fit whatever is removed. A filesystem reporting no
// inodes gets no inode check. preflightVolumes adds the check against the space
// the worker can actually use.
func preflightVolume(src *os.Root, dst string) error {
	_, err := measureVolume(src, dst)
	return err
}

// volumeNeed is what one staged volume needs on its target's filesystem.
type volumeNeed struct {
	st              unix.Statfs_t
	blocks, entries uint64
}

// measureVolume reads the target's filesystem, measures the staged tree in its
// blocks and applies checkFit.
func measureVolume(src *os.Root, dst string) (volumeNeed, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dst, &st); err != nil {
		return volumeNeed{}, fmt.Errorf("target mount: %w", err)
	}
	if st.Bsize <= 0 {
		return volumeNeed{}, errors.New("target mount reports no block size")
	}
	blocks, entries, err := measureStaged(src, int64(st.Bsize))
	if err != nil {
		return volumeNeed{}, err
	}
	if err := checkFit(blocks, entries, st); err != nil {
		return volumeNeed{}, err
	}
	return volumeNeed{st: st, blocks: blocks, entries: entries}, nil
}

// filesystemPool is the space one filesystem has left for the restored volumes
// on it, while they are replaced in order.
type filesystemPool struct {
	st             unix.Statfs_t
	blocks, inodes uint64
}

func newFilesystemPool(st unix.Statfs_t) *filesystemPool {
	return &filesystemPool{st: st, blocks: st.Bavail, inodes: st.Ffree}
}

// take replays one volume's replacement: its target is cleared, which adds what
// it frees to the pool, then its staged tree must fit in the pool, which then
// holds that much less for the volumes after it. A filesystem reporting no
// inodes gets no inode check.
func (p *filesystemPool) take(need volumeNeed, freed targetUse) error {
	p.blocks += freed.blocks
	p.inodes += freed.inodes
	if need.blocks > p.blocks {
		return fmt.Errorf("restored volume needs %d blocks of %d bytes; the target has %d usable after clearing", need.blocks, p.st.Bsize, p.blocks)
	}
	if p.st.Files > 0 && need.entries > p.inodes {
		return fmt.Errorf("restored volume has %d entries; the target has %d free inodes after clearing", need.entries, p.inodes)
	}
	p.blocks -= need.blocks
	p.inodes -= min(need.entries, p.inodes)
	return nil
}

// preflightVolumes checks every volume before any target is emptied, so one
// volume that cannot be restored leaves all of them as they were. Each staged
// tree must pass preflightVolume's total-size check. Then the replacement is
// replayed in order, per filesystem (targets on one device share its space):
// starting from the blocks and inodes available to the worker (statfs f_bavail
// and f_ffree, which leave out root-reserved blocks), each target adds what
// clearing it frees, measured from the allocated blocks of its current entries,
// and its staged tree must fit in what is left at that point. Quotas and space
// taken by other writers during the copy are not visible here, so the copy can
// still run out of space; this check refuses every restore that cannot fit.
func preflightVolumes(vols []*preparedVolume) error {
	pools := map[uint64]*filesystemPool{}
	for _, v := range vols {
		need, err := measureVolume(v.srcRoot, v.dst)
		if err != nil {
			return v.wrap(err)
		}
		freed, err := measureTarget(v.dstRoot, int64(need.st.Bsize))
		if err != nil {
			return v.wrap(err)
		}
		pool, ok := pools[freed.dev]
		if !ok {
			pool = newFilesystemPool(need.st)
			pools[freed.dev] = pool
		}
		if err := pool.take(need, freed); err != nil {
			return v.wrap(err)
		}
	}
	return nil
}

// wrap names the volume in err when it has a name (copyVolumes), and returns
// err unchanged otherwise (copyVolume).
func (v *preparedVolume) wrap(err error) error {
	if v.name == "" {
		return err
	}
	return fmt.Errorf("volume %q: %w", v.name, err)
}

// targetUse is what clearing a target mount frees, and the device of the
// filesystem that holds it (targets on one device share its free space).
type targetUse struct {
	dev            uint64
	blocks, inodes uint64
}

// measureTarget returns what clearDir frees on the target mount: its entries'
// allocated blocks, in blocks of bsize bytes rounded down, and their inodes. A
// hard-linked inode counts once, and an entry that cannot be read counts as
// freeing nothing. The filesystem's own lost+found at the root is not counted,
// since it is not game data and is left in place.
func measureTarget(dst *os.Root, bsize int64) (targetUse, error) {
	if bsize <= 0 {
		return targetUse{}, errors.New("target mount reports no block size")
	}
	var use targetUse
	seen := map[uint64]bool{}
	var allocated uint64
	err := fs.WalkDir(dst.FS(), ".", func(rel string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if rel == "lost+found" && d.IsDir() {
			return fs.SkipDir
		}
		sys := statOf(d)
		switch {
		case sys == nil:
		case rel == ".":
			use.dev = sys.Dev
		case !seen[sys.Ino]:
			seen[sys.Ino] = true
			use.inodes++
			if sys.Blocks > 0 {
				allocated += uint64(sys.Blocks) * 512
			}
		}
		return nil
	})
	if err != nil {
		return targetUse{}, fmt.Errorf("measure target mount: %w", err)
	}
	use.blocks = allocated / uint64(bsize)
	return use, nil
}

// statOf returns the raw stat of d, or nil when it cannot be read.
func statOf(d fs.DirEntry) *syscall.Stat_t {
	var sys *syscall.Stat_t
	if info, err := d.Info(); err == nil {
		sys, _ = info.Sys().(*syscall.Stat_t)
	}
	return sys
}

// measureStaged returns the blocks of bsize bytes and the entries (below the
// root, which is the mount point itself and is not counted) of the staged tree.
func measureStaged(src *os.Root, bsize int64) (blocks, entries uint64, err error) {
	err = fs.WalkDir(src.FS(), ".", func(rel string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if rel == "." {
			return nil
		}
		if rel == lostAndFound && d.IsDir() {
			return fs.SkipDir // never copied, see copyVolume
		}
		entries++
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			if n := (info.Size() + bsize - 1) / bsize; n > 0 {
				blocks += uint64(n)
			}
		} else {
			blocks++
		}
		return nil
	})
	if err != nil {
		return 0, 0, fmt.Errorf("measure staged volume: %w", err)
	}
	return blocks, entries, nil
}

// checkFit refuses a tree of blocks blocks and entries entries that the mount
// described by st cannot hold in total. A mount reporting no inodes gets no
// inode check.
func checkFit(blocks, entries uint64, st unix.Statfs_t) error {
	if blocks > uint64(st.Blocks) {
		return fmt.Errorf("restored volume needs %d blocks of %d bytes; the target mount has %d blocks", blocks, st.Bsize, uint64(st.Blocks))
	}
	if files := uint64(st.Files); files > 0 && entries > files {
		return fmt.Errorf("restored volume has %d entries; the target mount has %d inodes", entries, files)
	}
	return nil
}

// checkDroppedLinks refuses a symlink in the staged top folder whose target
// leaves that folder, or passes through another symlink (a chain is refused
// even when it stays inside). Dropping the folder moves its contents to the root of the
// mount, where a link that was valid inside the folder can climb out of the
// volume. The check reads the staged tree only, so it runs before the target
// is cleared.
func checkDroppedLinks(folder string) error {
	fd, err := unix.Open(folder, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("staged folder: %w", err)
	}
	defer func() { _ = unix.Close(fd) }()
	root, err := os.OpenRoot(folder)
	if err != nil {
		return fmt.Errorf("staged folder: %w", err)
	}
	defer func() { _ = root.Close() }()
	// The floor is 0: the folder is the root the dropped contents will sit under.
	x := &extractor{rootFD: fd}
	return fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		target, err := root.Readlink(rel)
		if err != nil {
			return fmt.Errorf("read symlink %q: %w", rel, err)
		}
		if err := x.checkTargetFrom(dirPos(rel), 0, target); err != nil {
			return fmt.Errorf("symlink %q: %w", rel, err)
		}
		return nil
	})
}

// mountPointRefused reports whether err is a permission refusal on the target
// mount point (".").
func mountPointRefused(path string, err error) bool {
	return path == "." && errors.Is(err, fs.ErrPermission)
}

// lostAndFound is the directory ext4 creates at the root of a volume. It is
// owned by root, so a worker running as the game UID cannot remove it, and it
// belongs to the filesystem rather than to the game data.
const lostAndFound = "lost+found"

// clearDir removes every entry inside dir but keeps dir itself, the mount point,
// and the filesystem's lost+found. Entries are removed through dir, so a
// symlink is removed rather than followed.
func clearDir(dir *os.Root) error {
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return fmt.Errorf("read target mount: %w", err)
	}
	for _, e := range entries {
		if e.Name() == lostAndFound && e.IsDir() {
			continue
		}
		if err := dir.RemoveAll(e.Name()); err != nil {
			return fmt.Errorf("clear target mount: %w", err)
		}
	}
	return nil
}

// copyFile copies one regular file named rel from srcRoot to dstRoot, keeping
// its permission bits and mtime.
func copyFile(srcRoot, dstRoot *os.Root, rel string, info fs.FileInfo) error {
	in, err := srcRoot.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return fmt.Errorf("open %q: %w", filepath.Base(rel), err)
	}
	defer func() { _ = in.Close() }()
	out, err := dstRoot.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create %q: %w", filepath.Base(rel), err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return fmt.Errorf("copy %q: %w", filepath.Base(rel), err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("close %q: %w", filepath.Base(rel), err)
	}
	if err := dstRoot.Chmod(rel, info.Mode().Perm()); err != nil {
		return fmt.Errorf("set mode of %q: %w", filepath.Base(rel), err)
	}
	return dstRoot.Chtimes(rel, info.ModTime(), info.ModTime())
}

// copyTopFolderContents copies the contents of <stagingUnpacked>/volumes/<name>/<folder>
// over <targets>/<name>: the choice to drop a plain archive's top folder.
// copyVolume refuses a source that is a symlink or not a directory.
func copyTopFolderContents(stagingUnpacked, targets, name, folder string) ([]string, error) {
	src := filepath.Join(stagingUnpacked, "volumes", name, folder)
	// Checked before copyVolume clears the target: a refused link leaves the data as it was.
	if err := checkDroppedLinks(src); err != nil {
		return []string{}, fmt.Errorf("volume %q: %w", name, err)
	}
	if err := copyVolume(src, filepath.Join(targets, name)); err != nil {
		return []string{}, fmt.Errorf("volume %q: %w", name, err)
	}
	return []string{name}, nil
}
