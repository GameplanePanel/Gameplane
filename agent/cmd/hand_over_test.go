package main

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
)

func TestHandOverFiles(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := handOverFiles(logger, t.TempDir(), 0, 0, "", true); err != nil {
		t.Fatalf("no game uid: %v", err)
	}
	// A missing data root fails, so --hand-over-only exits non-zero and the
	// init container holds the game back.
	if err := handOverFiles(logger, filepath.Join(t.TempDir(), "missing"), 1000, 1000, "2000, bad,", true); err == nil {
		t.Fatal("missing data root: want an error")
	}
	// Nothing to move: the test user is the target and no entry matches.
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "f"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := handOverFiles(logger, root, os.Getuid(), -1, "4242", false); err != nil {
		t.Fatalf("nothing to move: %v", err)
	}
}
