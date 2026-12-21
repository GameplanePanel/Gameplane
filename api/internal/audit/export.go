package audit

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
)

// StreamFilter narrows an export. The zero value streams everything.
//
// The dashboard filters the loaded pages. The same filters on an
// export apply to the full trail.
type StreamFilter struct {
	Since  string // RFC3339 lower bound, inclusive; "" = unbounded
	Until  string // RFC3339 upper bound, inclusive; "" = unbounded
	Actor  string // case-insensitive substring; "" = any
	Method string // exact HTTP method; "" = any
	// StatusMin/StatusMax bound the HTTP status inclusively. StatusMax == 0 means no status filter.
	StatusMin int
	StatusMax int
}

// likeEscape neutralizes the LIKE wildcards so an actor containing "%" or
// "_" matches literally instead of broadening the export.
func likeEscape(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// Bound database work even for sparse filters. A slow client must never
// hold SQLite's only connection while the session recheck waits for it.
const exportPageSize = 128

var errExportPruned = errors.New("audit export interrupted by retention")

type exportRow struct {
	Event
	matches bool
}

// Stream delivers matches oldest first. Pin the last ID at the first
// read so concurrent inserts cannot extend the export. Keep one unread
// row as a cursor. Retention only removes a prefix, so losing that row
// means the export can no longer finish without a gap.
func (a *Auditor) Stream(ctx context.Context, f StreamFilter, fn func(Event) error) error {
	since, until, err := f.bounds()
	if err != nil {
		return err
	}
	first, last := int64(math.MinInt64), int64(math.MaxInt64)
	for {
		page, high, err := a.exportPage(ctx, f, first, last)
		if err != nil {
			return err
		}
		if first == math.MinInt64 {
			last = high
		} else if len(page) == 0 || page[0].ID != first {
			return errExportPruned
		}
		more := len(page) > exportPageSize
		if more {
			first = page[exportPageSize].ID
			page = page[:exportPageSize]
		}
		for _, row := range page {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !row.matches {
				continue
			}
			if f.Since != "" || f.Until != "" {
				at, known := storedTimestamp(row.TS)
				if !known || f.Since != "" && at.Before(since) || f.Until != "" && at.After(until) {
					continue
				}
			}
			if err := fn(row.Event); err != nil {
				return err
			}
		}
		if !more {
			return ctx.Err()
		}
	}
}

// Project the predicate instead of filtering out rows before LIMIT.
// The cursor must also advance across pages with no matching event.
func (a *Auditor) exportPage(ctx context.Context, f StreamFilter, first, last int64) ([]exportRow, int64, error) {
	actorPattern := "%" + likeEscape(strings.ToLower(f.Actor)) + "%"
	rows, err := a.db.DB.QueryContext(ctx,
		`SELECT id, ts, actor, method, path, COALESCE(target,''), status,
		        COALESCE(ip,''), COALESCE(reason,''), COALESCE(source,''),
		        (? = '' OR LOWER(actor) LIKE ? ESCAPE '\')
		        AND (? = '' OR method = ?)
		        AND (? = 0 OR (status >= ? AND status <= ?)),
		        (SELECT MAX(id) FROM audit_events)
		   FROM audit_events
		  WHERE id BETWEEN ? AND ?
		  ORDER BY id ASC LIMIT ?`,
		f.Actor, actorPattern, f.Method, f.Method, f.StatusMax, f.StatusMin, f.StatusMax,
		first, last, exportPageSize+1,
	)
	if err != nil {
		return nil, 0, fmt.Errorf("query audit export: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var high int64
	page := make([]exportRow, 0, exportPageSize+1)
	for rows.Next() {
		var r exportRow
		if err := rows.Scan(&r.ID, &r.TS, &r.Actor, &r.Method, &r.Path, &r.Target, &r.Status, &r.IP, &r.Reason, &r.Source, &r.matches, &high); err != nil {
			return nil, 0, fmt.Errorf("read audit export: %w", err)
		}
		page = append(page, r)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("iterate audit export: %w", err)
	}
	return page, high, nil
}
