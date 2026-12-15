package audit

import (
	"errors"
	"regexp"
	"time"
)

// time.Parse by itself accepts a one-digit hour, comma, out-of-range
// offsets and more than nine fractional digits (silently truncated).
var auditTimestamp = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,9})?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`)

func parseTimestamp(raw string) (time.Time, bool) {
	if !auditTimestamp.MatchString(raw) {
		return time.Time{}, false
	}
	stamp, err := time.Parse(time.RFC3339Nano, raw)
	return stamp, err == nil
}

// Both original audit_events schemas also have a UTC timestamp default in
// the form YYYY-MM-DD HH:MM:SS. Never rewrite the bytes used in a row hash.
func storedTimestamp(raw string) (time.Time, bool) {
	if len(raw) == len(time.DateTime) {
		stamp, err := time.Parse(time.DateTime, raw)
		return stamp, err == nil && stamp.Format(time.DateTime) == raw
	}
	return parseTimestamp(raw)
}

// ValidateTimeBounds checks the export range before a response is started.
func (f StreamFilter) ValidateTimeBounds() error {
	_, _, err := f.bounds()
	return err
}

func (f StreamFilter) bounds() (time.Time, time.Time, error) {
	since, start := parseTimestamp(f.Since)
	until, end := parseTimestamp(f.Until)
	if f.Since != "" && !start || f.Until != "" && !end {
		return time.Time{}, time.Time{}, errors.New("audit time filters require RFC3339 timestamps with at most nine fractional digits")
	}
	return since, until, nil
}
