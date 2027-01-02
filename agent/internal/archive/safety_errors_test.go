package archive

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// runSafeCopy runs a copy with ARCHIVE_COPY_SAFETY and returns its exit code
// and termination message.
func runSafeCopy(t *testing.T, env func(string) string, targets string) (int, copyResult) {
	t.Helper()
	term := filepath.Join(t.TempDir(), "termination-log")
	var stderr bytes.Buffer
	code := runCopy(Options{TerminationLog: term}, env, &stderr, targets)
	return code, readCopyResult(t, term)
}

// runSafetyRollback runs the rollback mode and returns its exit code and
// termination message.
func runSafetyRollback(t *testing.T, env func(string) string, targets string) (int, copyResult) {
	t.Helper()
	term := filepath.Join(t.TempDir(), "termination-log")
	var stderr bytes.Buffer
	code := runRollback(Options{TerminationLog: term}, env, &stderr, targets)
	return code, readCopyResult(t, term)
}

// requireNoSafetyFolder fails when a safety folder was left on staging.
func requireNoSafetyFolder(t *testing.T, staging string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(staging, "safety")); !os.IsNotExist(err) {
		t.Errorf("a safety folder stayed on the staging volume: %v", err)
	}
}

// A copy that cannot open the staging volume changes nothing, but cannot tell
// whether an earlier run did: it reports rollback-failed, so the old data is
// kept.
func TestSafeCopyMissingStagingChangesNothing(t *testing.T) {
	targets := t.TempDir()
	safetyTarget(t, targets, "primary")
	staging := filepath.Join(t.TempDir(), "gone")
	code, res := runSafeCopy(t, safetyEnv(staging, "primary"), targets)
	if code != 1 || res.SafetyCopy != safetyRollbackFailed || !strings.Contains(res.Error, "staging volume") || !strings.Contains(res.RollbackError, "staging volume") {
		t.Fatalf("exit code %d, termination = %+v", code, res)
	}
	requireOldTarget(t, filepath.Join(targets, "primary"), "primary")
}

// A staging mount that is not a folder is refused before anything changes.
func TestSafeCopyStagingNotAFolderChangesNothing(t *testing.T) {
	targets := t.TempDir()
	safetyTarget(t, targets, "primary")
	staging := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(staging, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, res := runSafeCopy(t, safetyEnv(staging, "primary"), targets)
	if code != 1 || res.SafetyCopy != safetyRollbackFailed || !strings.Contains(res.Error, "staging volume") || !strings.Contains(res.RollbackError, "staging volume") {
		t.Fatalf("exit code %d, termination = %+v", code, res)
	}
	requireOldTarget(t, filepath.Join(targets, "primary"), "primary")
}

// A journal the worker cannot read keeps every target: whether one changed is
// unknown.
func TestSafeCopyUnreadableJournalChangesNothing(t *testing.T) {
	staging, targets := t.TempDir(), t.TempDir()
	safetyTarget(t, targets, "primary")
	stageSafetyVolume(t, staging, "primary")
	if err := os.MkdirAll(filepath.Join(staging, "safety", "journal.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	code, res := runSafeCopy(t, safetyEnv(staging, "primary"), targets)
	if code != 1 || res.SafetyCopy != safetyRollbackFailed || !strings.Contains(res.RollbackError, "read safety journal") {
		t.Fatalf("exit code %d, termination = %+v", code, res)
	}
	requireOldTarget(t, filepath.Join(targets, "primary"), "primary")
}

// A missing top folder fails the copy before the safety copy is taken.
func TestSafeCopyMissingTopFolderChangesNothing(t *testing.T) {
	staging, targets := t.TempDir(), t.TempDir()
	safetyTarget(t, targets, "primary")
	stageSafetyVolume(t, staging, "primary")
	code, res := runSafeCopy(t, gapEnv(map[string]string{
		"ARCHIVE_COPY_VOLUMES":         "primary",
		"ARCHIVE_STAGING_DIR":          staging,
		"ARCHIVE_COPY_DROP_TOP_FOLDER": "world",
		"ARCHIVE_COPY_SAFETY":          "true",
	}), targets)
	if code != 1 || res.SafetyCopy != safetyRemoved || !strings.Contains(res.Error, `volume "primary"`) {
		t.Fatalf("exit code %d, termination = %+v", code, res)
	}
	requireOldTarget(t, filepath.Join(targets, "primary"), "primary")
	requireNoSafetyFolder(t, staging)
}

// A target that is not mounted fails the copy before any target changes.
func TestSafeCopyMissingTargetChangesNothing(t *testing.T) {
	staging, targets := t.TempDir(), t.TempDir()
	safetyTarget(t, targets, "primary")
	for _, v := range []string{"primary", "mods"} {
		stageSafetyVolume(t, staging, v)
	}
	code, res := runSafeCopy(t, safetyEnv(staging, "primary,mods"), targets)
	if code != 1 || res.SafetyCopy != safetyRemoved || !strings.Contains(res.Error, `volume "mods"`) || len(res.CopiedVolumes) != 0 {
		t.Fatalf("exit code %d, termination = %+v", code, res)
	}
	requireOldTarget(t, filepath.Join(targets, "primary"), "primary")
	requireNoSafetyFolder(t, staging)
}

// A staging volume the worker cannot write to fails the copy before any
// target changes.
func TestSafeCopyUnwritableStagingChangesNothing(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes every folder")
	}
	staging, targets := t.TempDir(), t.TempDir()
	safetyTarget(t, targets, "primary")
	stageSafetyVolume(t, staging, "primary")
	if err := os.Chmod(staging, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(staging, 0o700) })
	code, res := runSafeCopy(t, safetyEnv(staging, "primary"), targets)
	if code != 1 || res.SafetyCopy != safetyRemoved || !strings.Contains(res.Error, "create safety folder") {
		t.Fatalf("exit code %d, termination = %+v", code, res)
	}
	requireOldTarget(t, filepath.Join(targets, "primary"), "primary")
}

// A resumed run whose roll-back cannot reach a touched target reports the
// roll-back failure and names the target.
func TestSafeCopyResumeRollbackFailureNamesTouchedVolume(t *testing.T) {
	staging, targets := t.TempDir(), t.TempDir()
	stageSafetyVolume(t, staging, "primary")
	savedVolume(t, staging, "primary")
	writeSafetyJournal(t, staging, journal{Version: journalVersion, Run: runCopying, Volumes: []journalVolume{{Name: "primary", State: volReplaced}}})
	code, res := runSafeCopy(t, safetyEnv(staging, "primary"), targets)
	if code != 1 || res.SafetyCopy != safetyRollbackFailed || !strings.Contains(res.RollbackError, "target mount") ||
		!strings.Contains(res.Error, "stopped partway") || !slices.Equal(res.TouchedVolumes, []string{"primary"}) {
		t.Fatalf("exit code %d, termination = %+v", code, res)
	}
}

// A resumed run that cannot update the journal reports the roll-back failure
// and changes no target.
func TestSafeCopyResumeUnwritableJournalChangesNothing(t *testing.T) {
	staging, targets := t.TempDir(), t.TempDir()
	stageSafetyVolume(t, staging, "primary")
	savedVolume(t, staging, "primary")
	partialTarget(t, targets, "primary", "partial.txt")
	writeSafetyJournal(t, staging, journal{Version: journalVersion, Run: runCopying, Volumes: []journalVolume{{Name: "primary", State: volReplaced}}})
	if err := os.Mkdir(filepath.Join(staging, "safety", "journal.json.tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	code, res := runSafeCopy(t, safetyEnv(staging, "primary"), targets)
	if code != 1 || res.SafetyCopy != safetyRollbackFailed || !strings.Contains(res.RollbackError, "write safety journal") {
		t.Fatalf("exit code %d, termination = %+v", code, res)
	}
	if b, err := os.ReadFile(filepath.Join(targets, "primary", "partial.txt")); err != nil || string(b) != "half" {
		t.Errorf("primary was changed: %q, %v", b, err)
	}
}

// A volume the journal already records as restored is not copied again, and
// still counts as back.
func TestRollbackModeSkipsRestoredVolumes(t *testing.T) {
	staging, targets := t.TempDir(), t.TempDir()
	safetyTarget(t, targets, "primary")
	savedVolume(t, staging, "mods")
	partialTarget(t, targets, "mods", "partial.txt")
	marker := filepath.Join(targets, "primary", "marker.txt")
	if err := os.WriteFile(marker, []byte("left alone"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeSafetyJournal(t, staging, journal{Version: journalVersion, Run: runRollingBack, Volumes: []journalVolume{
		{Name: "primary", State: volRestored}, {Name: "mods", State: volReplaced},
	}})
	code, res := runSafetyRollback(t, safetyEnv(staging, "primary,mods"), targets)
	if code != 0 || res.SafetyCopy != safetyRolledBack || !slices.Equal(res.RestoredVolumes, []string{"primary", "mods"}) {
		t.Fatalf("exit code %d, termination = %+v", code, res)
	}
	if b, err := os.ReadFile(marker); err != nil || string(b) != "left alone" {
		t.Errorf("primary was copied again: %q, %v", b, err)
	}
	requireOldTarget(t, filepath.Join(targets, "mods"), "mods")
}

// A safety copy holding an entry the copy refuses fails the roll-back.
func TestRollbackModeReportsUncopyableSafetyCopy(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	staging, targets := t.TempDir(), t.TempDir()
	savedVolume(t, staging, "primary")
	// Named pipes are copied since the CodeRabbit fixes; an unreadable file
	// still cannot be.
	unreadable := filepath.Join(staging, "safety", "volumes", "primary", "zz-locked")
	if err := os.WriteFile(unreadable, []byte("x"), 0o000); err != nil {
		t.Fatal(err)
	}
	partialTarget(t, targets, "primary", "partial.txt")
	writeSafetyJournal(t, staging, journal{Version: journalVersion, Run: runCopying, Volumes: []journalVolume{{Name: "primary", State: volReplaced}}})
	code, res := runSafetyRollback(t, safetyEnv(staging, "primary"), targets)
	if code != 1 || res.SafetyCopy != safetyRollbackFailed || !slices.Equal(res.TouchedVolumes, []string{"primary"}) {
		t.Fatalf("exit code %d, termination = %+v", code, res)
	}
}

// A roll-back that cannot open the staging volume reports the failure.
func TestRollbackModeMissingStaging(t *testing.T) {
	targets := t.TempDir()
	safetyTarget(t, targets, "primary")
	code, res := runSafetyRollback(t, safetyEnv(filepath.Join(t.TempDir(), "gone"), "primary"), targets)
	if code != 1 || res.SafetyCopy != safetyRollbackFailed || !strings.Contains(res.RollbackError, "staging volume") {
		t.Fatalf("exit code %d, termination = %+v", code, res)
	}
	requireOldTarget(t, filepath.Join(targets, "primary"), "primary")
}

// openTestSafetyStore opens a safety store on a new staging folder.
func openTestSafetyStore(t *testing.T) (*safetyStore, string) {
	t.Helper()
	staging := t.TempDir()
	s, err := openSafetyStore(staging)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.close)
	return s, staging
}

// The journal is never replaced by something that is not a file.
func TestWriteJournalReportsRenameFailure(t *testing.T) {
	s, staging := openTestSafetyStore(t)
	if err := os.MkdirAll(filepath.Join(staging, "safety", "journal.json", "child"), 0o700); err != nil {
		t.Fatal(err)
	}
	err := s.writeJournal(&journal{Version: journalVersion, Run: runTaking, Volumes: []journalVolume{}})
	if err == nil || !strings.Contains(err.Error(), "write safety journal") {
		t.Fatalf("writeJournal = %v, want a write error", err)
	}
}

// Saving and restoring stop before any data moves when the journal cannot be
// written.
func TestSaveAndRestoreNeedTheJournal(t *testing.T) {
	s, _ := openTestSafetyStore(t)
	targets := t.TempDir()
	safetyTarget(t, targets, "primary")
	j := &journal{Version: journalVersion, Run: runCopying, Volumes: []journalVolume{}}
	if err := s.restore("primary", targets, j); err == nil || !strings.Contains(err.Error(), "write safety journal") {
		t.Errorf("restore = %v, want a journal error", err)
	}
	src := stageSafetyVolume(t, t.TempDir(), "primary")
	vols, err := openVolumes([]volumeSource{{name: "primary", src: src}}, targets)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeVolumes(vols) })
	if err := s.save(vols[0], j); err == nil || !strings.Contains(err.Error(), "write safety journal") {
		t.Errorf("save = %v, want a journal error", err)
	}
	requireOldTarget(t, filepath.Join(targets, "primary"), "primary")
}

func TestSyncOpenedReportsAMissingEntry(t *testing.T) {
	s, _ := openTestSafetyStore(t)
	err := syncOpened(s.root, "missing", func(*os.File) error { return nil }, "sync test")
	if err == nil || !strings.HasPrefix(err.Error(), "sync test: ") {
		t.Fatalf("syncOpened = %v, want a wrapped open error", err)
	}
}
