package audit

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

func TestSQLiteAuditExportWindow(t *testing.T) {
	checkExportWindow(t, newStore(t))
}

func checkExportWindow(t *testing.T, store *db.Store) {
	t.Helper()
	store.DB.SetMaxOpenConns(1)
	a := New(store)
	cutoff := time.Date(2026, 6, 2, 1, 2, 3, 0, time.UTC)
	e := Event{Actor: "A%_lex", Method: "GET", Status: 200}
	total := 2*exportPageSize + 2
	for i := 0; i < total; i++ {
		item := e
		item.TS = cutoff.Format(time.RFC3339)
		if i <= exportPageSize {
			item.TS = cutoff.Add(-time.Second).Format(time.RFC3339)
		}
		item.Path = fmt.Sprintf("/events/%d", i)
		if i > 0 && i < total-1 {
			item.Actor = "Abalex"
		}
		if err := a.insertChainedEvent(t.Context(), item); err != nil {
			t.Fatal(err)
		}
	}

	// The first callback must leave the only connection free to revalidate
	// the session or write a revocation, even between two sparse matches.
	ctx, stop := context.WithTimeout(t.Context(), 15*time.Second)
	defer stop()
	var paths []string
	filter := StreamFilter{Actor: "a%_L", Method: "GET", StatusMin: 200, StatusMax: 299}
	err := a.Stream(ctx, filter, func(row Event) error {
		paths = append(paths, row.Path)
		if len(paths) == 1 {
			e.TS = cutoff.Format(time.RFC3339)
			e.Path = "/later"
			return a.insertChainedEvent(ctx, e)
		}
		return nil
	})
	want := []string{"/events/0", fmt.Sprintf("/events/%d", total-1)}
	if err != nil || !slices.Equal(paths, want) {
		t.Fatalf("sparse export returned %v, want %v: %v", paths, want, err)
	}

	paths = nil
	err = a.Stream(ctx, StreamFilter{}, func(row Event) error {
		paths = append(paths, row.Path)
		return nil
	})
	if err != nil || len(paths) != total+1 || paths[total] != "/later" {
		t.Fatalf("next export did not include the new row exactly once: %v, %v", paths, err)
	}
	for i, path := range paths[:total] {
		if path != fmt.Sprintf("/events/%d", i) {
			t.Fatalf("row %d is %q", i, path)
		}
	}

	transfer, cancel := context.WithCancel(ctx)
	defer cancel()
	count := 0
	err = a.Stream(transfer, StreamFilter{}, func(Event) error {
		count++
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) || count != 1 {
		t.Fatalf("canceled after first row, emitted %d: %v", count, err)
	}

	// Prune through the unread cursor during the first write. Returning a
	// successful export with a missing middle row would be misleading.
	var pruned int64
	err = a.Stream(ctx, StreamFilter{}, func(Event) error {
		if pruned != 0 {
			return nil
		}
		var pruneErr error
		pruned, pruneErr = a.Prune(ctx, cutoff)
		return pruneErr
	})
	if pruned != exportPageSize+1 || !errors.Is(err, errExportPruned) {
		t.Fatalf("export crossed a gap after pruning %d rows: %v", pruned, err)
	}
}
