package archive

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// safetyTarget is one target volume of a safety test: old.txt (mode 0640,
// fixed mtime), keep/ with nested.txt, a relative and an absolute symlink, and
// a lost+found folder the copy must leave alone.
func safetyTarget(t *testing.T, targets, name string) string {
	t.Helper()
	dir := filepath.Join(targets, name)
	for _, d := range []string{"keep", "lost+found"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	old := filepath.Join(dir, "old.txt")
	if err := os.WriteFile(old, []byte("old "+name), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(old, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "keep", "nested.txt"), []byte("nested"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../old.txt", filepath.Join(dir, "keep", "rel")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/data/elsewhere", filepath.Join(dir, "abs")); err != nil {
		t.Fatal(err)
	}
	mt := time.Unix(1600000000, 0)
	if err := os.Chtimes(old, mt, mt); err != nil {
		t.Fatal(err)
	}
	return dir
}

// requireOldTarget checks that dir holds exactly what safetyTarget put there.
func requireOldTarget(t *testing.T, dir, name string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if want := []string{"abs", "keep", "lost+found", "old.txt"}; !slices.Equal(got, want) {
		t.Fatalf("%s holds %v, want %v", name, got, want)
	}
	b, err := os.ReadFile(filepath.Join(dir, "old.txt"))
	if err != nil || string(b) != "old "+name {
		t.Fatalf("old.txt = %q, %v", b, err)
	}
	info, err := os.Lstat(filepath.Join(dir, "old.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o640 || !info.ModTime().Equal(time.Unix(1600000000, 0)) {
		t.Errorf("old.txt mode %v mtime %v, want 0640 and the original time", info.Mode().Perm(), info.ModTime())
	}
	if b, err := os.ReadFile(filepath.Join(dir, "keep", "nested.txt")); err != nil || string(b) != "nested" {
		t.Errorf("keep/nested.txt = %q, %v", b, err)
	}
	for link, want := range map[string]string{"keep/rel": "../old.txt", "abs": "/data/elsewhere"} {
		if got, err := os.Readlink(filepath.Join(dir, link)); err != nil || got != want {
			t.Errorf("%s -> %q, %v; want %q", link, got, err, want)
		}
	}
}

// stageSafetyVolume writes <staging>/unpacked/volumes/<name> holding new.txt.
func stageSafetyVolume(t *testing.T, staging, name string) string {
	t.Helper()
	dir := filepath.Join(staging, "unpacked", "volumes", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "new.txt"), []byte("new "+name), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func safetyEnv(staging, volumes string) func(string) string {
	return gapEnv(map[string]string{
		"ARCHIVE_COPY_VOLUMES": volumes,
		"ARCHIVE_STAGING_DIR":  staging,
		"ARCHIVE_COPY_SAFETY":  "true",
	})
}

func readCopyResult(t *testing.T, term string) copyResult {
	t.Helper()
	raw, err := os.ReadFile(term)
	if err != nil {
		t.Fatal(err)
	}
	var res copyResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("termination message is not JSON: %v", err)
	}
	return res
}

func readSafetyJournal(t *testing.T, staging string) journal {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(staging, "safety", "journal.json"))
	if err != nil {
		t.Fatal(err)
	}
	var j journal
	if err := json.Unmarshal(raw, &j); err != nil {
		t.Fatal(err)
	}
	return j
}

func writeSafetyJournal(t *testing.T, staging string, j journal) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(staging, "safety", "volumes"), 0o700); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(j)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staging, "safety", "journal.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSafeCopyReplacesEveryVolume(t *testing.T) {
	staging, targets := t.TempDir(), t.TempDir()
	for _, v := range []string{"primary", "mods"} {
		safetyTarget(t, targets, v)
		stageSafetyVolume(t, staging, v)
	}
	term := filepath.Join(t.TempDir(), "termination-log")
	var stderr bytes.Buffer
	if code := runCopy(Options{TerminationLog: term}, safetyEnv(staging, "primary,mods"), &stderr, targets); code != 0 {
		t.Fatalf("exit code = %d, stderr %q", code, stderr.String())
	}
	res := readCopyResult(t, term)
	if res.SafetyCopy != safetyRemoved || res.Error != "" || !slices.Equal(res.CopiedVolumes, []string{"primary", "mods"}) {
		t.Fatalf("termination = %+v", res)
	}
	for _, v := range []string{"primary", "mods"} {
		if b, err := os.ReadFile(filepath.Join(targets, v, "new.txt")); err != nil || string(b) != "new "+v {
			t.Errorf("%s/new.txt = %q, %v", v, b, err)
		}
		if _, err := os.Lstat(filepath.Join(targets, v, "old.txt")); !os.IsNotExist(err) {
			t.Errorf("%s/old.txt survived the copy: %v", v, err)
		}
	}
	if j := readSafetyJournal(t, staging); j.Run != runDone {
		t.Errorf("journal run = %q, want %q", j.Run, runDone)
	}
}

func TestSafeCopyPutsBackEveryVolumeWhenALaterOneFails(t *testing.T) {
	staging, targets := t.TempDir(), t.TempDir()
	for _, v := range []string{"primary", "mods"} {
		safetyTarget(t, targets, v)
	}
	stageSafetyVolume(t, staging, "primary")
	mods := stageSafetyVolume(t, staging, "mods")
	// A FIFO passes the size preflight but stops the copy of mods after its
	// target was cleared, with primary already replaced.
	if err := syscall.Mkfifo(filepath.Join(mods, "zz-pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	term := filepath.Join(t.TempDir(), "termination-log")
	var stderr bytes.Buffer
	if code := runCopy(Options{TerminationLog: term}, safetyEnv(staging, "primary,mods"), &stderr, targets); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	res := readCopyResult(t, term)
	if res.SafetyCopy != safetyRolledBack || !strings.Contains(res.Error, `volume "mods"`) || res.RollbackError != "" {
		t.Fatalf("termination = %+v", res)
	}
	if !slices.Equal(res.RestoredVolumes, []string{"primary", "mods"}) || !slices.Equal(res.CopiedVolumes, []string{"primary"}) {
		t.Fatalf("restored %v copied %v", res.RestoredVolumes, res.CopiedVolumes)
	}
	for _, v := range []string{"primary", "mods"} {
		requireOldTarget(t, filepath.Join(targets, v), v)
	}
	j := readSafetyJournal(t, staging)
	if j.Run != runRolledBack {
		t.Errorf("journal run = %q, want %q", j.Run, runRolledBack)
	}
	for _, v := range j.Volumes {
		if v.State != volRestored {
			t.Errorf("journal volume %s = %s, want %s", v.Name, v.State, volRestored)
		}
	}
}

// The archive's read-only directories on a replaced volume do not stop the
// roll-back from clearing it.
func TestSafeCopyRollsBackOverReadOnlyDirectories(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes entries of read-only directories anyway")
	}
	staging, targets := t.TempDir(), t.TempDir()
	for _, v := range []string{"primary", "mods"} {
		safetyTarget(t, targets, v)
	}
	primary := stageSafetyVolume(t, staging, "primary")
	locked := filepath.Join(primary, "locked")
	if err := os.Mkdir(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locked, "f"), []byte("f"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(locked, 0o755)
		_ = os.Chmod(filepath.Join(targets, "primary", "locked"), 0o755)
	})
	mods := stageSafetyVolume(t, staging, "mods")
	if err := syscall.Mkfifo(filepath.Join(mods, "zz-pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	term := filepath.Join(t.TempDir(), "termination-log")
	var stderr bytes.Buffer
	if code := runCopy(Options{TerminationLog: term}, safetyEnv(staging, "primary,mods"), &stderr, targets); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if res := readCopyResult(t, term); res.SafetyCopy != safetyRolledBack {
		t.Fatalf("termination = %+v", res)
	}
	requireOldTarget(t, filepath.Join(targets, "primary"), "primary")
}

func TestSafeCopyRefusesUnreadableTargetBeforeAnyChange(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	staging, targets := t.TempDir(), t.TempDir()
	for _, v := range []string{"primary", "mods"} {
		safetyTarget(t, targets, v)
		stageSafetyVolume(t, staging, v)
	}
	secret := filepath.Join(targets, "mods", "keep", "nested.txt")
	if err := os.Chmod(secret, 0o200); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(secret, 0o600) })
	term := filepath.Join(t.TempDir(), "termination-log")
	var stderr bytes.Buffer
	if code := runCopy(Options{TerminationLog: term}, safetyEnv(staging, "primary,mods"), &stderr, targets); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	res := readCopyResult(t, term)
	if res.SafetyCopy != safetyRemoved || !strings.Contains(res.Error, `volume "mods": safety copy`) || !strings.Contains(res.Error, "nested.txt") || len(res.CopiedVolumes) != 0 {
		t.Fatalf("termination = %+v", res)
	}
	if err := os.Chmod(secret, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"primary", "mods"} {
		requireOldTarget(t, filepath.Join(targets, v), v)
	}
	if _, err := os.Lstat(filepath.Join(staging, "safety")); !os.IsNotExist(err) {
		t.Errorf("an incomplete safety copy stayed on the staging volume: %v", err)
	}
}

func TestSafeCopyWithoutSafetyKeepsTodaysCopy(t *testing.T) {
	staging, targets := t.TempDir(), t.TempDir()
	safetyTarget(t, targets, "primary")
	stageSafetyVolume(t, staging, "primary")
	term := filepath.Join(t.TempDir(), "termination-log")
	var stderr bytes.Buffer
	code := runCopy(Options{TerminationLog: term}, gapEnv(map[string]string{
		"ARCHIVE_COPY_VOLUMES": "primary",
		"ARCHIVE_STAGING_DIR":  staging,
	}), &stderr, targets)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr %q", code, stderr.String())
	}
	if b, err := os.ReadFile(filepath.Join(targets, "primary", "new.txt")); err != nil || string(b) != "new primary" {
		t.Errorf("primary/new.txt = %q, %v", b, err)
	}
	if res := readCopyResult(t, term); res.SafetyCopy != "" {
		t.Errorf("safetyCopy = %q, want it left out", res.SafetyCopy)
	}
	if _, err := os.Lstat(filepath.Join(staging, "safety")); !os.IsNotExist(err) {
		t.Errorf("a copy without ARCHIVE_COPY_SAFETY wrote a safety folder: %v", err)
	}
}

func TestSafeCopyDropTopFolderRollsBack(t *testing.T) {
	staging := stagedTopFolder(t)
	targets, data := copyTargets(t)
	world := filepath.Join(staging, "unpacked", "volumes", "data", "world")
	if err := syscall.Mkfifo(filepath.Join(world, "zz-pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	term := filepath.Join(t.TempDir(), "termination-log")
	var stderr bytes.Buffer
	code := runCopy(Options{TerminationLog: term}, gapEnv(map[string]string{
		"ARCHIVE_COPY_VOLUMES":         "data",
		"ARCHIVE_STAGING_DIR":          staging,
		"ARCHIVE_COPY_DROP_TOP_FOLDER": "world",
		"ARCHIVE_COPY_SAFETY":          "true",
	}), &stderr, targets)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if res := readCopyResult(t, term); res.SafetyCopy != safetyRolledBack || !slices.Equal(res.RestoredVolumes, []string{"data"}) {
		t.Fatalf("termination = %+v", res)
	}
	entries, err := os.ReadDir(data)
	if err != nil || len(entries) != 1 || entries[0].Name() != "old.txt" {
		t.Fatalf("data holds %v, %v; want only old.txt", entries, err)
	}
}

// partialTarget is a target the earlier run left half replaced: its own
// lost+found and one new file.
func partialTarget(t *testing.T, targets, name, file string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(targets, name, "lost+found"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(targets, name, file), []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// savedVolume puts a safety copy of name (from safetyTarget) on staging.
func savedVolume(t *testing.T, staging, name string) {
	t.Helper()
	safetyTarget(t, filepath.Join(staging, "safety", "volumes"), name)
}

func TestSafeCopyResumeRollsBackTouchedVolumesOnly(t *testing.T) {
	staging, targets := t.TempDir(), t.TempDir()
	for _, v := range []string{"primary", "mods"} {
		stageSafetyVolume(t, staging, v)
		savedVolume(t, staging, v)
	}
	// primary was replaced when the earlier run stopped; mods was not touched.
	partialTarget(t, targets, "primary", "new.txt")
	if err := os.MkdirAll(filepath.Join(targets, "mods"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(targets, "mods", "untouched.txt"), []byte("mods"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeSafetyJournal(t, staging, journal{Version: journalVersion, Run: runCopying, Volumes: []journalVolume{
		{Name: "primary", State: volReplaced}, {Name: "mods", State: volSaved},
	}})
	term := filepath.Join(t.TempDir(), "termination-log")
	var stderr bytes.Buffer
	if code := runCopy(Options{TerminationLog: term}, safetyEnv(staging, "primary,mods"), &stderr, targets); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	res := readCopyResult(t, term)
	if res.SafetyCopy != safetyRolledBack || !slices.Equal(res.RestoredVolumes, []string{"primary"}) || !strings.Contains(res.Error, "stopped partway") {
		t.Fatalf("termination = %+v", res)
	}
	requireOldTarget(t, filepath.Join(targets, "primary"), "primary")
	if b, err := os.ReadFile(filepath.Join(targets, "mods", "untouched.txt")); err != nil || string(b) != "mods" {
		t.Errorf("mods was changed: %q, %v", b, err)
	}
}

func TestSafeCopyResumeAfterTakingStartsAgain(t *testing.T) {
	staging, targets := t.TempDir(), t.TempDir()
	safetyTarget(t, targets, "primary")
	stageSafetyVolume(t, staging, "primary")
	writeSafetyJournal(t, staging, journal{Version: journalVersion, Run: runTaking, Volumes: []journalVolume{{Name: "primary", State: volSaving}}})
	term := filepath.Join(t.TempDir(), "termination-log")
	var stderr bytes.Buffer
	if code := runCopy(Options{TerminationLog: term}, safetyEnv(staging, "primary"), &stderr, targets); code != 0 {
		t.Fatalf("exit code = %d, stderr %q", code, stderr.String())
	}
	if b, err := os.ReadFile(filepath.Join(targets, "primary", "new.txt")); err != nil || string(b) != "new primary" {
		t.Errorf("primary/new.txt = %q, %v", b, err)
	}
	if res := readCopyResult(t, term); res.SafetyCopy != safetyRemoved {
		t.Errorf("termination = %+v", res)
	}
	if j := readSafetyJournal(t, staging); j.Run != runDone {
		t.Errorf("journal run = %q", j.Run)
	}
	if b, err := os.ReadFile(filepath.Join(staging, "safety", "volumes", "primary", "old.txt")); err != nil || string(b) != "old primary" {
		t.Errorf("new safety copy = %q, %v", b, err)
	}
}

// A run that stopped after the safety copy but before any target changed
// starts again.
func TestSafeCopyResumeAfterSavedStartsAgain(t *testing.T) {
	staging, targets := t.TempDir(), t.TempDir()
	safetyTarget(t, targets, "primary")
	stageSafetyVolume(t, staging, "primary")
	savedVolume(t, staging, "primary")
	writeSafetyJournal(t, staging, journal{Version: journalVersion, Run: runCopying, Volumes: []journalVolume{{Name: "primary", State: volSaved}}})
	term := filepath.Join(t.TempDir(), "termination-log")
	var stderr bytes.Buffer
	if code := runCopy(Options{TerminationLog: term}, safetyEnv(staging, "primary"), &stderr, targets); code != 0 {
		t.Fatalf("exit code = %d, stderr %q", code, stderr.String())
	}
	if b, err := os.ReadFile(filepath.Join(targets, "primary", "new.txt")); err != nil || string(b) != "new primary" {
		t.Errorf("primary/new.txt = %q, %v", b, err)
	}
}

// A copy run that cannot read the journal keeps every target and the old data.
func TestSafeCopyCorruptJournalChangesNothing(t *testing.T) {
	staging, targets := t.TempDir(), t.TempDir()
	safetyTarget(t, targets, "primary")
	stageSafetyVolume(t, staging, "primary")
	if err := os.MkdirAll(filepath.Join(staging, "safety"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staging, "safety", "journal.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	term := filepath.Join(t.TempDir(), "termination-log")
	var stderr bytes.Buffer
	if code := runCopy(Options{TerminationLog: term}, safetyEnv(staging, "primary"), &stderr, targets); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if res := readCopyResult(t, term); res.SafetyCopy != safetyRollbackFailed || !strings.Contains(res.RollbackError, "safety journal") {
		t.Fatalf("termination = %+v", res)
	}
	requireOldTarget(t, filepath.Join(targets, "primary"), "primary")
}

func TestSafeCopyResumeAfterDoneChangesNothing(t *testing.T) {
	staging, targets := t.TempDir(), t.TempDir()
	safetyTarget(t, targets, "primary")
	stageSafetyVolume(t, staging, "primary")
	writeSafetyJournal(t, staging, journal{Version: journalVersion, Run: runDone, Volumes: []journalVolume{{Name: "primary", State: volReplaced}}})
	term := filepath.Join(t.TempDir(), "termination-log")
	var stderr bytes.Buffer
	if code := runCopy(Options{TerminationLog: term}, safetyEnv(staging, "primary"), &stderr, targets); code != 0 {
		t.Fatalf("exit code = %d, stderr %q", code, stderr.String())
	}
	if res := readCopyResult(t, term); res.SafetyCopy != safetyRemoved || !slices.Equal(res.CopiedVolumes, []string{"primary"}) {
		t.Fatalf("termination = %+v", res)
	}
	requireOldTarget(t, filepath.Join(targets, "primary"), "primary")
}

func TestRollbackModeRestoresEveryTouchedState(t *testing.T) {
	for _, state := range []string{volReplacing, volReplaced, volRestoring} {
		t.Run(state, func(t *testing.T) {
			staging, targets := t.TempDir(), t.TempDir()
			savedVolume(t, staging, "primary")
			partialTarget(t, targets, "primary", "partial.txt")
			writeSafetyJournal(t, staging, journal{Version: journalVersion, Run: runCopying, Volumes: []journalVolume{{Name: "primary", State: state}}})
			term := filepath.Join(t.TempDir(), "termination-log")
			var stderr bytes.Buffer
			if code := runRollback(Options{TerminationLog: term}, safetyEnv(staging, "primary"), &stderr, targets); code != 0 {
				t.Fatalf("exit code = %d, stderr %q", code, stderr.String())
			}
			if res := readCopyResult(t, term); res.SafetyCopy != safetyRolledBack || !slices.Equal(res.RestoredVolumes, []string{"primary"}) {
				t.Fatalf("termination = %+v", res)
			}
			requireOldTarget(t, filepath.Join(targets, "primary"), "primary")
			if j := readSafetyJournal(t, staging); j.Run != runRolledBack {
				t.Errorf("journal run = %q", j.Run)
			}
		})
	}
}

// A journal whose volumes were only saved touched nothing: the roll-back
// succeeds with no volume restored.
func TestRollbackModeWithNothingTouched(t *testing.T) {
	staging, targets := t.TempDir(), t.TempDir()
	safetyTarget(t, targets, "primary")
	savedVolume(t, staging, "primary")
	writeSafetyJournal(t, staging, journal{Version: journalVersion, Run: runCopying, Volumes: []journalVolume{{Name: "primary", State: volSaved}}})
	term := filepath.Join(t.TempDir(), "termination-log")
	var stderr bytes.Buffer
	if code := runRollback(Options{TerminationLog: term}, safetyEnv(staging, "primary"), &stderr, targets); code != 0 {
		t.Fatalf("exit code = %d, stderr %q", code, stderr.String())
	}
	if res := readCopyResult(t, term); res.SafetyCopy != safetyRolledBack || len(res.RestoredVolumes) != 0 {
		t.Fatalf("termination = %+v", res)
	}
	requireOldTarget(t, filepath.Join(targets, "primary"), "primary")
}

// A missing safety copy fails the roll-back, names the touched volume and
// leaves the journal for the next attempt.
func TestRollbackModeReportsFailure(t *testing.T) {
	staging, targets := t.TempDir(), t.TempDir()
	partialTarget(t, targets, "primary", "partial.txt")
	writeSafetyJournal(t, staging, journal{Version: journalVersion, Run: runCopying, Volumes: []journalVolume{{Name: "primary", State: volReplaced}}})
	term := filepath.Join(t.TempDir(), "termination-log")
	var stderr bytes.Buffer
	if code := runRollback(Options{TerminationLog: term}, safetyEnv(staging, "primary"), &stderr, targets); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	res := readCopyResult(t, term)
	if res.SafetyCopy != safetyRollbackFailed || !strings.Contains(res.RollbackError, "open safety copy") || !slices.Equal(res.TouchedVolumes, []string{"primary"}) {
		t.Fatalf("termination = %+v", res)
	}
	if j := readSafetyJournal(t, staging); j.Run != runRollingBack {
		t.Errorf("journal run = %q, want %q", j.Run, runRollingBack)
	}
}

func TestRollbackModeWithoutJournalChangesNothing(t *testing.T) {
	staging, targets := t.TempDir(), t.TempDir()
	safetyTarget(t, targets, "primary")
	term := filepath.Join(t.TempDir(), "termination-log")
	var stderr bytes.Buffer
	if code := runRollback(Options{TerminationLog: term}, safetyEnv(staging, "primary"), &stderr, targets); code != 0 {
		t.Fatalf("exit code = %d, stderr %q", code, stderr.String())
	}
	if res := readCopyResult(t, term); res.SafetyCopy != safetyRemoved || len(res.RestoredVolumes) != 0 {
		t.Fatalf("termination = %+v", res)
	}
	requireOldTarget(t, filepath.Join(targets, "primary"), "primary")
}

func TestRollbackModeRefusesUnknownJournal(t *testing.T) {
	cases := map[string]journal{
		"version": {Version: 2, Run: runCopying, Volumes: []journalVolume{{Name: "primary", State: volReplaced}}},
		"volume":  {Version: journalVersion, Run: runCopying, Volumes: []journalVolume{{Name: "other", State: volReplaced}}},
		"state":   {Version: journalVersion, Run: runCopying, Volumes: []journalVolume{{Name: "primary", State: "Gone"}}},
		"run":     {Version: journalVersion, Run: "paused", Volumes: []journalVolume{}},
	}
	for name, j := range cases {
		t.Run(name, func(t *testing.T) {
			staging, targets := t.TempDir(), t.TempDir()
			safetyTarget(t, targets, "primary")
			writeSafetyJournal(t, staging, j)
			term := filepath.Join(t.TempDir(), "termination-log")
			var stderr bytes.Buffer
			if code := runRollback(Options{TerminationLog: term}, safetyEnv(staging, "primary"), &stderr, targets); code != 1 {
				t.Fatalf("exit code = %d, want 1", code)
			}
			if res := readCopyResult(t, term); res.SafetyCopy != safetyRollbackFailed || !strings.Contains(res.RollbackError, "safety journal") {
				t.Fatalf("termination = %+v", res)
			}
			requireOldTarget(t, filepath.Join(targets, "primary"), "primary")
		})
	}
}

func TestRollbackModeIsAValidMode(t *testing.T) {
	opts, err := parseFlags("rollback", []string{"--uid", "u"})
	if err != nil || opts.Mode != "rollback" {
		t.Fatalf("parseFlags(rollback) = %+v, %v", opts, err)
	}
}
