package archive

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"

	"golang.org/x/sys/unix"
)

// Spec 048: before a copy run empties any target, it copies every target's
// current tree to <staging>/safety/volumes/<name> and records its progress in
// <staging>/safety/journal.json. When the copy fails, the touched targets are
// put back from those trees, by the copy run itself or, when it was cut off, by
// a rollback run that reads the journal.

const (
	safetyDir      = "safety"
	journalVersion = 1
)

// Values of copyResult.SafetyCopy.
const (
	// safetyRemoved: no old data needs keeping. Either every target was
	// replaced, or none was changed.
	safetyRemoved = "removed"
	// safetyRolledBack: every target the run touched was put back.
	safetyRolledBack = "rolled-back"
	// safetyRollbackFailed: putting the old data back failed; the safety
	// copy is still on the staging volume.
	safetyRollbackFailed = "rollback-failed"
	// A run without ARCHIVE_COPY_SAFETY, like an older worker, leaves the key
	// out; the operator reads that as "not-taken".
)

// Run states of the journal.
const (
	runTaking      = "taking"
	runCopying     = "copying"
	runRollingBack = "rolling-back"
	runRolledBack  = "rolled-back"
	runDone        = "done"
)

// Volume states of the journal. A volume is Replacing before its target is
// cleared, so every target that may have changed is Replacing or later.
const (
	volSaving    = "Saving"
	volSaved     = "Saved"
	volReplacing = "Replacing"
	volReplaced  = "Replaced"
	volRestoring = "Restoring"
	volRestored  = "Restored"
)

var (
	journalPath  = path.Join(safetyDir, "journal.json")
	knownRuns    = []string{runTaking, runCopying, runRollingBack, runRolledBack, runDone}
	knownStates  = []string{volSaving, volSaved, volReplacing, volReplaced, volRestoring, volRestored}
	touchedState = []string{volReplacing, volReplaced, volRestoring, volRestored}
)

type journalVolume struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

// journal is the progress record of one restore's safety copy.
type journal struct {
	Version int             `json:"version"`
	Run     string          `json:"run"`
	Volumes []journalVolume `json:"volumes"`
}

// set records the state of the volume name, adding it in order when new.
func (j *journal) set(name, state string) {
	for i := range j.Volumes {
		if j.Volumes[i].Name == name {
			j.Volumes[i].State = state
			return
		}
	}
	j.Volumes = append(j.Volumes, journalVolume{Name: name, State: state})
}

// touchedNames lists the volumes whose target may have changed.
func (j *journal) touchedNames() []string {
	names := []string{}
	for _, v := range j.Volumes {
		if slices.Contains(touchedState, v.State) {
			names = append(names, v.Name)
		}
	}
	return names
}

// touched reports whether any target may have changed.
func (j *journal) touched() bool {
	return slices.ContainsFunc(j.Volumes, func(v journalVolume) bool {
		return slices.Contains(touchedState, v.State)
	})
}

// safetyStore is the safety folder on the staging volume, reached through a
// root-scoped handle on the staging mount.
type safetyStore struct {
	dir  string
	root *os.Root
}

// openSafetyStore opens the staging mount at dir. A read-only mount is refused
// before anything changes: the safety copy could not be written.
func openSafetyStore(dir string) (*safetyStore, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return nil, fmt.Errorf("staging volume: %w", err)
	}
	if st.Flags&unix.ST_RDONLY != 0 {
		return nil, errors.New("staging volume is mounted read-only; the safety copy needs it writable")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("staging volume: %w", err)
	}
	return &safetyStore{dir: dir, root: root}, nil
}

func (s *safetyStore) close() { _ = s.root.Close() }

func volumeSafetyDir(name string) string {
	return path.Join(safetyDir, "volumes", name)
}

// readJournal returns the journal, or found false when there is none. A
// journal of another version, or one that names an unknown state or a volume
// outside names, is refused.
func (s *safetyStore) readJournal(names []string) (*journal, bool, error) {
	data, err := s.root.ReadFile(journalPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read safety journal: %w", err)
	}
	var j journal
	if err := json.Unmarshal(data, &j); err != nil {
		return nil, false, fmt.Errorf("read safety journal: %w", err)
	}
	if j.Version != journalVersion {
		return nil, false, fmt.Errorf("safety journal version %d is not supported", j.Version)
	}
	if !slices.Contains(knownRuns, j.Run) {
		return nil, false, fmt.Errorf("safety journal: unknown run state %q", j.Run)
	}
	for _, v := range j.Volumes {
		if !volumeNamePattern.MatchString(v.Name) || !slices.Contains(names, v.Name) {
			return nil, false, fmt.Errorf("safety journal: unexpected volume %q", v.Name)
		}
		if !slices.Contains(knownStates, v.State) {
			return nil, false, fmt.Errorf("safety journal: volume %q has unknown state %q", v.Name, v.State)
		}
	}
	return &j, true, nil
}

// writeJournal replaces the journal atomically: a temporary file is written
// and synced, renamed over the journal, and the folder is synced.
func (s *safetyStore) writeJournal(j *journal) error {
	data, err := json.Marshal(j)
	if err != nil {
		return fmt.Errorf("encode safety journal: %w", err)
	}
	tmp := journalPath + ".tmp"
	f, err := s.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("write safety journal: %w", err)
	}
	_, werr := f.Write(data)
	if err := errors.Join(werr, f.Sync(), f.Close()); err != nil {
		return fmt.Errorf("write safety journal: %w", err)
	}
	if err := s.root.Rename(tmp, journalPath); err != nil {
		return fmt.Errorf("write safety journal: %w", err)
	}
	return syncOpened(s.root, safetyDir, func(d *os.File) error { return d.Sync() }, "sync safety folder")
}

// syncOpened opens name in root, runs sync on it and closes it.
func syncOpened(root *os.Root, name string, sync func(*os.File) error, what string) error {
	d, err := root.Open(name)
	if err == nil {
		err = errors.Join(sync(d), d.Close())
	}
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// syncFilesystem flushes every write on the filesystem that holds root
// (syncfs), so a journal state recorded afterwards never claims data the
// page cache still holds.
func syncFilesystem(root *os.Root) error {
	return syncOpened(root, ".", func(d *os.File) error { return unix.Syncfs(int(d.Fd())) }, "sync filesystem")
}

// makeDirsWritable gives every directory under name in root mode 0700, so
// a tree with read-only directories can be removed. Errors are ignored: the
// removal that follows reports what is left.
func makeDirsWritable(root *os.Root, name string) {
	_ = fs.WalkDir(root.FS(), name, func(rel string, d fs.DirEntry, walkErr error) error {
		if walkErr == nil && d.IsDir() && rel != "." {
			_ = root.Chmod(rel, 0o700)
		}
		return nil
	})
}

// reset removes any earlier safety folder and creates an empty one.
func (s *safetyStore) reset() error {
	s.discard()
	if err := s.root.MkdirAll(path.Join(safetyDir, "volumes"), 0o700); err != nil {
		return fmt.Errorf("create safety folder: %w", err)
	}
	return nil
}

// discard removes the safety folder. A saved tree can hold read-only
// directories, so every directory is made writable first. It is best effort:
// the staging claim is deleted with the restore anyway.
func (s *safetyStore) discard() {
	makeDirsWritable(s.root, safetyDir)
	_ = s.root.RemoveAll(safetyDir)
}

// checkRoom refuses a safety copy that the staging filesystem cannot hold:
// the allocated blocks and the inodes of every target, in order, must fit in
// what the worker can use there. A filesystem reporting no inodes gets no
// inode check.
func (s *safetyStore) checkRoom(vols []*preparedVolume) error {
	var st unix.Statfs_t
	if err := unix.Statfs(s.dir, &st); err != nil {
		return fmt.Errorf("staging volume: %w", err)
	}
	blocks, inodes := st.Bavail, st.Ffree
	for _, v := range vols {
		use, err := measureTarget(v.dstRoot, st.Bsize)
		if err != nil {
			return v.wrap(err)
		}
		if use.blocks > blocks || (st.Files > 0 && use.inodes > inodes) {
			return fmt.Errorf("the temporary upload volume has no room for a safety copy of %s", v.name)
		}
		blocks -= use.blocks
		inodes -= min(use.inodes, inodes)
	}
	return nil
}

// save copies the current tree of v's target into the safety folder. Every
// entry must be readable: an entry the worker cannot read fails the copy, so a
// safety copy is never silently incomplete.
func (s *safetyStore) save(v *preparedVolume, j *journal) error {
	j.set(v.name, volSaving)
	if err := s.writeJournal(j); err != nil {
		return err
	}
	dir := volumeSafetyDir(v.name)
	if err := s.root.Mkdir(dir, 0o700); err != nil {
		return fmt.Errorf("create safety folder: %w", err)
	}
	saved, err := s.root.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("open safety folder: %w", err)
	}
	defer func() { _ = saved.Close() }()
	// Absolute symlinks are the server's own data and are kept as they are.
	if err := copyServerTree(v.dstRoot, saved); err != nil {
		return err
	}
	// The copy keeps the old modes, so an entry read through the worker's
	// group can end up unreadable to its new owner, the worker: a roll-back
	// would then stop after the target was cleared.
	if err := checkReadable(saved); err != nil {
		return err
	}
	j.set(v.name, volSaved)
	return s.writeJournal(j)
}

// checkReadable opens every file and directory of root, so a tree the worker
// cannot read back is refused before it is relied on.
func checkReadable(root *os.Root) error {
	return fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return fmt.Errorf("safety copy %q is not readable: %w", rel, walkErr)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		f, err := root.Open(rel)
		if err != nil {
			return fmt.Errorf("safety copy %q is not readable: %w", rel, err)
		}
		return f.Close()
	})
}

// restore puts the saved tree of the volume name back on its target.
func (s *safetyStore) restore(name, targets string, j *journal) error {
	j.set(name, volRestoring)
	if err := s.writeJournal(j); err != nil {
		return err
	}
	saved, err := s.root.OpenRoot(volumeSafetyDir(name))
	if err != nil {
		return fmt.Errorf("open safety copy: %w", err)
	}
	defer func() { _ = saved.Close() }()
	target, err := os.OpenRoot(filepath.Join(targets, name))
	if err != nil {
		return fmt.Errorf("target mount: %w", err)
	}
	defer func() { _ = target.Close() }()
	// The replaced tree can hold read-only directories from the archive.
	makeDirsWritable(target, ".")
	if err := clearDir(target); err != nil {
		return err
	}
	if err := copyServerTree(saved, target); err != nil {
		return err
	}
	if err := syncFilesystem(target); err != nil {
		return err
	}
	j.set(name, volRestored)
	return s.writeJournal(j)
}

// rollBack puts back every volume the journal says may have changed and
// returns the volumes that are back as they were.
func (s *safetyStore) rollBack(j *journal, targets string) ([]string, error) {
	j.Run = runRollingBack
	if err := s.writeJournal(j); err != nil {
		return nil, err
	}
	restored := []string{}
	for _, v := range slices.Clone(j.Volumes) {
		switch v.State {
		case volRestored:
		case volReplacing, volReplaced, volRestoring:
			if err := s.restore(v.Name, targets, j); err != nil {
				return restored, fmt.Errorf("volume %q: %w", v.Name, err)
			}
		default:
			continue // never touched
		}
		restored = append(restored, v.Name)
	}
	j.Run = runRolledBack
	return restored, s.writeJournal(j)
}

// finishRollback rolls back after cause and records the outcome in res.
func (s *safetyStore) finishRollback(res copyResult, j *journal, targets string, cause error) copyResult {
	res.Error = truncateError(cause.Error())
	restored, err := s.rollBack(j, targets)
	if len(restored) > 0 {
		res.RestoredVolumes = restored
	}
	if err != nil {
		res.SafetyCopy = safetyRollbackFailed
		res.RollbackError = truncateError(err.Error())
		res.TouchedVolumes = j.touchedNames()
		return res
	}
	res.SafetyCopy = safetyRolledBack
	return res
}

// copySources lists the staged tree of each volume of the run.
func copySources(cfg copyConfig, unpacked string) ([]volumeSource, error) {
	if cfg.DropTopFolder != "" {
		name := cfg.Volumes[0]
		src := filepath.Join(unpacked, "volumes", name, cfg.DropTopFolder)
		if err := checkDroppedLinks(src); err != nil {
			return nil, fmt.Errorf("volume %q: %w", name, err)
		}
		return []volumeSource{{name: name, src: src}}, nil
	}
	srcs := make([]volumeSource, 0, len(cfg.Volumes))
	for _, name := range cfg.Volumes {
		srcs = append(srcs, volumeSource{name: name, src: filepath.Join(unpacked, "volumes", name)})
	}
	return srcs, nil
}

// safeCopy is a copy run with ARCHIVE_COPY_SAFETY: every volume is opened and
// preflighted, the safety copy of every target is taken, then the targets are
// replaced in order. On a failure after the first target was touched, every
// touched target is put back. A journal left by an earlier run of the same
// restore is resumed: a run cut off after touching a target is rolled back,
// never copied again over it.
func safeCopy(cfg copyConfig, unpacked, targets, expectedBuild string) copyResult {
	res := copyResult{CopiedVolumes: []string{}, SafetyCopy: safetyRemoved}
	fail := func(err error) copyResult {
		res.Error = truncateError(err.Error())
		return res
	}
	s, err := openSafetyStore(cfg.StagingDir)
	if err != nil {
		// A journal of an earlier run may be there: whether a target changed
		// is unknown, so the old data is kept.
		res.SafetyCopy = safetyRollbackFailed
		res.RollbackError = truncateError(err.Error())
		return fail(err)
	}
	defer s.close()
	j, found, err := s.readJournal(cfg.Volumes)
	if err != nil {
		// Whether a target changed is unknown: keep the old data.
		res.SafetyCopy = safetyRollbackFailed
		res.RollbackError = truncateError(err.Error())
		return fail(err)
	}
	if found {
		switch {
		case j.Run == runDone:
			res.CopiedVolumes = cfg.Volumes
			return res
		case j.Run == runRollingBack || j.Run == runRolledBack || j.touched():
			return s.finishRollback(res, j, targets, errors.New("an earlier copy run of this restore stopped partway"))
		}
		// Taken or taking, nothing touched: start again.
	}
	// Only a fresh run checks the build, still before any target changes:
	// a run cut off while it replaced primary can leave a broken marker.
	if expectedBuild != "" {
		if err := checkCopyBuild(targets, expectedBuild); err != nil {
			return fail(err)
		}
	}

	srcs, err := copySources(cfg, unpacked)
	if err != nil {
		return fail(err)
	}
	vols, err := openVolumes(srcs, targets, withAbsoluteLinks(cfg.AbsoluteLinks))
	if err != nil {
		return fail(err)
	}
	defer closeVolumes(vols)
	if err := preflightVolumes(vols); err != nil {
		return fail(err)
	}

	j = &journal{Version: journalVersion, Run: runTaking, Volumes: []journalVolume{}}
	if err := s.reset(); err != nil {
		return fail(err)
	}
	if err := s.checkRoom(vols); err != nil {
		s.discard()
		return fail(err)
	}
	for _, v := range vols {
		if err := s.save(v, j); err != nil {
			s.discard()
			return fail(fmt.Errorf("volume %q: safety copy: %w", v.name, err))
		}
	}
	// The safety copy must be on disk before any target is cleared.
	err = syncFilesystem(s.root)
	if err == nil {
		j.Run = runCopying
		err = s.writeJournal(j)
	}
	if err != nil {
		s.discard()
		return fail(err)
	}

	copied := []string{}
	for _, v := range vols {
		j.set(v.name, volReplacing)
		err := s.writeJournal(j)
		if err == nil {
			err = v.replace()
		}
		if err == nil {
			err = syncFilesystem(v.dstRoot)
		}
		if err == nil {
			j.set(v.name, volReplaced)
			err = s.writeJournal(j)
		}
		if err != nil {
			res.CopiedVolumes = copied
			return s.finishRollback(res, j, targets, fmt.Errorf("volume %q: %w", v.name, err))
		}
		copied = append(copied, v.name)
	}
	res.CopiedVolumes = copied
	j.Run = runDone
	// Every target holds the restored data. A journal left at copying would
	// only make a later rollback run put the old data back, which is safe.
	_ = s.writeJournal(j)
	return res
}

// runRollback is the worker mode rollback: it puts back every target the
// journal on the staging volume says may have changed, and returns the process
// exit code (0 when every such target is back). It never reads the staged
// archive. Without a journal no target was touched.
func runRollback(opts Options, getenv func(string) string, stderr io.Writer, targets string) int {
	res := copyResult{CopiedVolumes: []string{}, SafetyCopy: safetyRollbackFailed}
	fail := func(err error) int {
		res.RollbackError = truncateError(err.Error())
		res.Error = res.RollbackError
		return reportCopy(opts, res, stderr)
	}
	cfg, err := copyConfigFromEnv(getenv)
	if err != nil {
		return fail(err)
	}
	s, err := openSafetyStore(cfg.StagingDir)
	if err != nil {
		return fail(err)
	}
	defer s.close()
	j, found, err := s.readJournal(cfg.Volumes)
	if err != nil {
		return fail(err)
	}
	if !found {
		res.SafetyCopy = safetyRemoved
		return reportCopy(opts, res, stderr)
	}
	restored, err := s.rollBack(j, targets)
	if len(restored) > 0 {
		res.RestoredVolumes = restored
	}
	if err != nil {
		res.TouchedVolumes = j.touchedNames()
		return fail(err)
	}
	res.SafetyCopy = safetyRolledBack
	return reportCopy(opts, res, stderr)
}
