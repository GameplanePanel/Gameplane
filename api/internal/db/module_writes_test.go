package db

import (
	"context"
	"errors"
	"testing"
)

func TestModuleWriteSerialization(t *testing.T) {
	s, err := Open(t.Context(), "sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if release, err := s.LockModuleWrites(cancelled); !errors.Is(err, context.Canceled) || release != nil {
		t.Fatalf("cancelled request acquired the guard: %v", err)
	}

	release, err := s.LockModuleWrites(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if s.moduleWrites.TryLock() {
		t.Fatal("concurrent writer admitted")
	}
	// The guard cannot monopolize SQLite's only connection. Publication
	// has to read current permissions while holding it.
	if err := s.DB.PingContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	release()
	if !s.moduleWrites.TryLock() {
		t.Fatal("next writer remained blocked")
	}
	s.moduleWrites.Unlock()
}
