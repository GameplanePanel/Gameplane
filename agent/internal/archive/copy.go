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
}

// copyConfig is the input of one copy run.
type copyConfig struct {
	StagingDir string
	Volumes    []string
	// DropTopFolder is the top folder of a plain archive whose contents, not
	// the folder itself, fill the data volume. Empty copies the tree as staged.
	DropTopFolder string
}

// copyConfigFromEnv reads ARCHIVE_COPY_VOLUMES, ARCHIVE_STAGING_DIR and
// ARCHIVE_COPY_DROP_TOP_FOLDER through getenv and validates them.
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
	return copyConfig{StagingDir: staging, Volumes: vols, DropTopFolder: drop}, nil
}

// runCopy replaces the contents of each target volume with the staged tree and
// returns the process exit code: 0 on success, 1 otherwise. The outcome is
// written to the termination log either way.
func runCopy(opts Options, getenv func(string) string, stderr io.Writer, targets string) int {
	cfg, err := copyConfigFromEnv(getenv)
	if err != nil {
		return reportCopy(opts, copyResult{CopiedVolumes: []string{}, Error: err.Error()}, stderr)
	}
	if expected := getenv("ARCHIVE_SOURCE_GAME_BUILD"); expected != "" {
		if err := checkCopyBuild(targets, expected); err != nil {
			return reportCopy(opts, copyResult{CopiedVolumes: []string{}, Error: err.Error()}, stderr)
		}
	}
	unpacked := filepath.Join(cfg.StagingDir, "unpacked")
	var copied []string
	if cfg.DropTopFolder != "" {
		copied, err = copyTopFolderContents(unpacked, targets, cfg.Volumes[0], cfg.DropTopFolder)
	} else {
		copied, err = copyVolumes(unpacked, targets, cfg.Volumes)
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

// copyVolumes copies <stagingUnpacked>/volumes/<name> over <targets>/<name> for
// each name, in order. Every volume is opened and preflighted before any target
// is emptied, so a volume that cannot be restored leaves every target as it
// was. It returns the names copied before any failure.
func copyVolumes(stagingUnpacked, targets string, names []string) ([]string, error) {
	copied := []string{}
	vols := make([]*preparedVolume, 0, len(names))
	defer func() {
		for _, v := range vols {
			v.close()
		}
	}()
	for _, name := range names {
		v, err := openVolume(filepath.Join(stagingUnpacked, "volumes", name), filepath.Join(targets, name))
		if err != nil {
			return copied, fmt.Errorf("volume %q: %w", name, err)
		}
		v.name = name
		vols = append(vols, v)
	}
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

// openVolume opens the staged volume src and the target mount dst and checks
// both are directories. It changes nothing.
func openVolume(src, dst string) (*preparedVolume, error) {
	// os.OpenRoot follows a symlink at the top level; refuse one explicitly so a
	// staged volume folder can never be redirected elsewhere.
	if li, err := os.Lstat(src); err == nil && li.Mode()&fs.ModeSymlink != 0 {
		return nil, errors.New("staged volume is a symlink")
	}
	srcRoot, err := os.OpenRoot(src)
	if err != nil {
		return nil, fmt.Errorf("staged volume: %w", err)
	}
	si, err := srcRoot.Stat(".")
	if err != nil {
		_ = srcRoot.Close()
		return nil, fmt.Errorf("staged volume: %w", err)
	}
	if !si.IsDir() {
		_ = srcRoot.Close()
		return nil, errors.New("staged volume is not a directory")
	}
	dstRoot, err := os.OpenRoot(dst)
	if err != nil {
		_ = srcRoot.Close()
		return nil, fmt.Errorf("target mount: %w", err)
	}
	v := &preparedVolume{dst: dst, srcRoot: srcRoot, dstRoot: dstRoot}
	di, err := dstRoot.Stat(".")
	if err != nil {
		v.close()
		return nil, fmt.Errorf("target mount: %w", err)
	}
	if !di.IsDir() {
		v.close()
		return nil, errors.New("target mount is not a directory")
	}
	return v, nil
}

// replace empties the target mount and copies the staged tree into it.
func (v *preparedVolume) replace() error {
	srcRoot, dstRoot := v.srcRoot, v.dstRoot
	if err := clearDir(dstRoot); err != nil {
		return err
	}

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
			if filepath.IsAbs(target) {
				return fmt.Errorf("symlink %q has an absolute target", rel)
			}
			if err := dstRoot.Symlink(target, rel); err != nil {
				return fmt.Errorf("create symlink %q: %w", rel, err)
			}
			return nil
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

// filesystemUse sums, for one filesystem, what the restored volumes on it need
// and what clearing their targets frees.
type filesystemUse struct {
	st                   unix.Statfs_t
	names                []string
	need, entries        uint64
	freedBlocks, freedIn uint64
}

// preflightVolumes checks every volume before any target is emptied, so one
// volume that cannot be restored leaves all of them as they were. Each staged
// tree must pass preflightVolume's total-size check. Then, per filesystem (two
// targets on one filesystem share its space), the staged trees must fit in the
// blocks and inodes available to the worker (statfs f_bavail and f_ffree, which
// leave out root-reserved blocks) plus what clearing the targets frees, measured
// from the allocated blocks of their current entries. Quotas and space taken by
// other writers during the copy are not visible here, so the copy can still run
// out of space; this check refuses every restore that cannot fit.
func preflightVolumes(vols []*preparedVolume) error {
	byFS := map[string]*filesystemUse{}
	var order []*filesystemUse
	for _, v := range vols {
		need, err := measureVolume(v.srcRoot, v.dst)
		if err != nil {
			return v.wrap(err)
		}
		freedBlocks, freedIn, err := measureTarget(v.dstRoot, int64(need.st.Bsize))
		if err != nil {
			return v.wrap(err)
		}
		key := fmt.Sprint(need.st.Fsid)
		if need.st.Fsid == (unix.Fsid{}) {
			// No filesystem ID: never merge with another target.
			key = "path:" + v.dst
		}
		use, ok := byFS[key]
		if !ok {
			use = &filesystemUse{st: need.st}
			byFS[key] = use
			order = append(order, use)
		}
		use.names = append(use.names, v.name)
		use.need += need.blocks
		use.entries += need.entries
		use.freedBlocks += freedBlocks
		use.freedIn += freedIn
	}
	for _, use := range order {
		if err := checkUsable(use); err != nil {
			return err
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

// checkUsable refuses the restored volumes of one filesystem when they need more
// blocks or inodes than the worker can use there after clearing the targets.
func checkUsable(use *filesystemUse) error {
	st := use.st
	what, need, have := "restored volume", "needs", "has"
	if len(use.names) > 0 && use.names[0] != "" {
		what, need, have = fmt.Sprintf("restored volumes %q", use.names), "need", "have"
	}
	if avail := uint64(st.Bavail) + use.freedBlocks; use.need > avail {
		return fmt.Errorf("%s %s %d blocks of %d bytes; the target has %d usable after clearing", what, need, use.need, st.Bsize, avail)
	}
	if st.Files > 0 {
		if avail := uint64(st.Ffree) + use.freedIn; use.entries > avail {
			return fmt.Errorf("%s %s %d entries; the target has %d free inodes after clearing", what, have, use.entries, avail)
		}
	}
	return nil
}

// measureTarget returns what clearDir frees on the target mount: its entries'
// allocated blocks, in blocks of bsize bytes rounded down, and their inodes. A
// hard-linked inode counts once. The filesystem's own lost+found at the root is
// not counted, since it is not game data and is left in place.
func measureTarget(dst *os.Root, bsize int64) (blocks, inodes uint64, err error) {
	if bsize <= 0 {
		return 0, 0, errors.New("target mount reports no block size")
	}
	seen := map[uint64]bool{}
	var allocated uint64
	err = fs.WalkDir(dst.FS(), ".", func(rel string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if rel == "." {
			return nil
		}
		if rel == "lost+found" && d.IsDir() {
			return fs.SkipDir
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		sys, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return nil
		}
		if seen[sys.Ino] {
			return nil
		}
		seen[sys.Ino] = true
		inodes++
		if sys.Blocks > 0 {
			allocated += uint64(sys.Blocks) * 512
		}
		return nil
	})
	if err != nil {
		return 0, 0, fmt.Errorf("measure target mount: %w", err)
	}
	return allocated / uint64(bsize), inodes, nil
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

// clearDir removes every entry inside dir but keeps dir itself, the mount point.
// Entries are removed through dir, so a symlink is removed rather than followed.
func clearDir(dir *os.Root) error {
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return fmt.Errorf("read target mount: %w", err)
	}
	for _, e := range entries {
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
