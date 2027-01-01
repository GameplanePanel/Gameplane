package main

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/GameplanePanel/gameplane/i18n/pack"
)

// manifestRow is one language in the --manifest JSON.
type manifestRow struct {
	Tag          string `json:"tag"`
	NativeName   string `json:"nativeName"`
	EnglishName  string `json:"englishName"`
	Direction    string `json:"direction"`
	Completeness int    `json:"completeness"`
	Listed       bool   `json:"listed"`
}

func newRow(tag string, m pack.Meta, completeness float64, listed bool) manifestRow {
	return manifestRow{
		Tag:          tag,
		NativeName:   m.NativeName,
		EnglishName:  m.EnglishName,
		Direction:    m.Direction,
		Completeness: int(math.Floor(completeness)),
		Listed:       listed,
	}
}

// manifestRows lists the reference first, then the translations with valid
// metadata in tag order.
func manifestRows(reference string, refMeta pack.Meta, ref map[string]pack.Entry, trs []translation) []manifestRow {
	rows := []manifestRow{newRow(reference, refMeta, 100, true)}
	for _, tr := range trs {
		if !tr.metaOK {
			continue
		}
		c := pack.Completeness(ref, tr.entries)
		rows = append(rows, newRow(tr.tag, tr.meta, c, pack.Listed(tr.tag, tr.meta, c)))
	}
	return rows
}

func writeManifest(path string, rows []manifestRow) error {
	data, err := json.MarshalIndent(rows, "", "  ")
	if err != nil {
		return fmt.Errorf("encode manifest: %w", err)
	}
	// The manifest lands in a generated directory (web/src/generated/i18n,
	// or /out in the image build) that may not exist yet.
	if err := os.MkdirAll(filepath.Dir(filepath.Clean(path)), 0o750); err != nil {
		return fmt.Errorf("create manifest directory: %w", err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("write manifest: %w", err)
	}
	return nil
}

// summaryRow is one translation row of the markdown summary.
type summaryRow struct {
	tag          string
	completeness string
	listed       bool
}

// summaryRows renders completeness as "old → new" when --base is given and the
// tag exists there, "—" → new when it does not, and plain "new" otherwise.
func summaryRows(o options, rows []manifestRow) []summaryRow {
	var out []summaryRow
	for _, r := range rows {
		if r.Tag == o.reference {
			continue
		}
		cur := fmt.Sprintf("%d%%", r.Completeness)
		if o.base != "" {
			prev := "—"
			if c, ok := baseCompleteness(o.base, o.reference, r.Tag); ok {
				prev = fmt.Sprintf("%d%%", int(math.Floor(c)))
			}
			cur = prev + " → " + cur
		}
		out = append(out, summaryRow{tag: r.Tag, completeness: cur, listed: r.Listed})
	}
	return out
}

// baseCompleteness returns the completeness of tag's pack in the base
// directory, measured against the base reference.
func baseCompleteness(base, reference, tag string) (float64, bool) {
	ref, err := readEntriesFile(filepath.Join(base, reference, "app.json"))
	if err != nil {
		return 0, false
	}
	tr, err := readEntriesFile(filepath.Join(base, tag, "app.json"))
	if err != nil {
		return 0, false
	}
	return pack.Completeness(ref, tr), true
}

func readEntriesFile(path string) (map[string]pack.Entry, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	entries, err := pack.ParseEntries(data)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return entries, nil
}

// writeSummary appends a markdown section to path: a heading, the error and
// notice counts, an optional language table, and the findings in a code block.
func writeSummary(path string, findings []pack.Finding, rows []summaryRow) error {
	errs, notices := countSeverities(findings)
	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "### i18n-check\n\n%d error(s), %d notice(s)\n\n", errs, notices)
	if len(rows) > 0 {
		b.WriteString("| Language | Completeness | Listed |\n| --- | --- | --- |\n")
		for _, r := range rows {
			listed := "no"
			if r.listed {
				listed = "yes"
			}
			_, _ = fmt.Fprintf(&b, "| %s | %s | %s |\n", r.tag, r.completeness, listed)
		}
		b.WriteString("\n")
	}
	if len(findings) > 0 {
		b.WriteString("```text\n")
		for _, f := range findings {
			b.WriteString(f.String() + "\n")
		}
		b.WriteString("```\n")
	}
	out, err := os.OpenFile(filepath.Clean(path), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open summary: %w", err)
	}
	if _, err := out.WriteString(b.String()); err != nil {
		_ = out.Close()
		return fmt.Errorf("write summary: %w", err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("close summary: %w", err)
	}
	return nil
}

// report prints the findings sorted and returns the exit status.
func report(stdout io.Writer, findings []pack.Finding) int {
	pack.SortFindings(findings)
	code := exitOK
	for _, f := range findings {
		say(stdout, "%s\n", f.String())
		if f.Severity == pack.SeverityError {
			code = exitFinding
		}
	}
	return code
}

func errFinding(code, file, id, msg string) pack.Finding {
	return pack.Finding{Code: code, Severity: pack.SeverityError, File: file, ID: id, Message: msg}
}

func hasErrors(findings []pack.Finding) bool {
	errs, _ := countSeverities(findings)
	return errs > 0
}

func countSeverities(findings []pack.Finding) (errs, notices int) {
	for _, f := range findings {
		if f.Severity == pack.SeverityError {
			errs++
		} else {
			notices++
		}
	}
	return errs, notices
}

func fail(stderr io.Writer, err error) int {
	say(stderr, "i18n-check: %v\n", err)
	return exitUsage
}

func say(w io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(w, format, args...)
}
