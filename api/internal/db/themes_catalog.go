package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// ThemeCatalogEntry is the cached latest version of one theme in one source
// (data-model.md theme_catalog_entries). CSS and previews are nil unless the
// read method documents otherwise; ListThemeCatalog never loads them.
type ThemeCatalogEntry struct {
	ID         int64
	SourceID   int64
	SourceName string // filled by reads that join theme_sources
	Name       string
	Version    string
	Versions   string // JSON array, semver descending
	Digest     string
	Metadata   string // JSON
	Tokens     string // JSON {light?, dark?}
	CSS        *string
	// PreviewLight and PreviewDark hold PNG or WebP bytes; nil when absent.
	PreviewLight []byte
	PreviewDark  []byte
	Status       string // "valid" | "invalid" | "unverified"
	Problems     string // JSON list of {rule, detail, line?}
	LowContrast  bool
	IndexedAt    string // RFC 3339 UTC
}

// ThemeCatalogFilter narrows ListThemeCatalog. Source matches a source name
// exactly when set; Query is a case-insensitive substring of the theme name.
type ThemeCatalogFilter struct {
	Source string
	Query  string
}

// UpsertThemeCatalogEntry inserts or replaces the entry for (SourceID, Name).
// The stored id survives re-indexing, so a theme keeps its catalog id (FR-013).
// Empty previews are stored as NULL.
func (s *Store) UpsertThemeCatalogEntry(ctx context.Context, e ThemeCatalogEntry) error {
	if e.ID == 0 {
		id, err := newThemeID()
		if err != nil {
			return err
		}
		e.ID = id
	}
	lowContrast := 0
	if e.LowContrast {
		lowContrast = 1
	}
	if _, err := s.DB.ExecContext(ctx,
		`INSERT INTO theme_catalog_entries
		    (id, source_id, name, version, versions, digest, metadata, tokens, css, preview_light, preview_dark, status, problems, low_contrast, indexed_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (source_id, name) DO UPDATE SET
		    version = excluded.version,
		    versions = excluded.versions,
		    digest = excluded.digest,
		    metadata = excluded.metadata,
		    tokens = excluded.tokens,
		    css = excluded.css,
		    preview_light = excluded.preview_light,
		    preview_dark = excluded.preview_dark,
		    status = excluded.status,
		    problems = excluded.problems,
		    low_contrast = excluded.low_contrast,
		    indexed_at = excluded.indexed_at`,
		e.ID, e.SourceID, e.Name, e.Version, e.Versions, e.Digest, e.Metadata, e.Tokens, nullableString(e.CSS),
		nullableBytes(e.PreviewLight), nullableBytes(e.PreviewDark), e.Status, e.Problems, lowContrast, e.IndexedAt); err != nil {
		return fmt.Errorf("upsert theme catalog entry: %w", err)
	}
	return nil
}

// likeEscaper escapes LIKE wildcards in user input; the query uses ESCAPE '!'.
var likeEscaper = strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")

// ListThemeCatalog returns catalog entries of enabled sources, ordered by
// source name then theme name. It reads the list columns and the small tokens
// JSON (the list shows the modes a theme offers); css and previews are never
// loaded here (SC-006); use GetThemeCatalogEntry and GetThemeCatalogPreview.
func (s *Store) ListThemeCatalog(ctx context.Context, filter ThemeCatalogFilter) ([]ThemeCatalogEntry, error) {
	q := `SELECT e.id, e.source_id, src.name, e.name, e.version, e.versions, e.digest, e.metadata, e.tokens,
	             e.status, e.problems, e.low_contrast, e.indexed_at
	        FROM theme_catalog_entries e
	        JOIN theme_sources src ON src.id = e.source_id
	       WHERE src.enabled = 1`
	var args []any
	if filter.Source != "" {
		q += ` AND src.name = ?`
		args = append(args, filter.Source)
	}
	if filter.Query != "" {
		q += ` AND LOWER(e.name) LIKE ? ESCAPE '!'`
		args = append(args, "%"+likeEscaper.Replace(strings.ToLower(filter.Query))+"%")
	}
	q += ` ORDER BY src.name, e.name`
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list theme catalog: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []ThemeCatalogEntry
	for rows.Next() {
		var e ThemeCatalogEntry
		var lowContrast int
		if err := rows.Scan(&e.ID, &e.SourceID, &e.SourceName, &e.Name, &e.Version, &e.Versions, &e.Digest,
			&e.Metadata, &e.Tokens, &e.Status, &e.Problems, &lowContrast, &e.IndexedAt); err != nil {
			return nil, fmt.Errorf("scan theme catalog entry: %w", err)
		}
		e.LowContrast = lowContrast != 0
		e.IndexedAt = NormalizeTimestamp(e.IndexedAt)
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list theme catalog: %w", err)
	}
	return out, nil
}

// GetThemeCatalogEntry loads one entry with its tokens and CSS, without the
// preview bytes (use GetThemeCatalogPreview), or ErrThemeNotFound. The entry
// is returned whatever its source's enabled state; callers decide visibility.
func (s *Store) GetThemeCatalogEntry(ctx context.Context, id int64) (ThemeCatalogEntry, error) {
	var e ThemeCatalogEntry
	var css sql.NullString
	var lowContrast int
	err := s.DB.QueryRowContext(ctx,
		`SELECT e.id, e.source_id, src.name, e.name, e.version, e.versions, e.digest, e.metadata, e.tokens, e.css,
		        e.status, e.problems, e.low_contrast, e.indexed_at
		   FROM theme_catalog_entries e
		   JOIN theme_sources src ON src.id = e.source_id
		  WHERE e.id = ?`, id).
		Scan(&e.ID, &e.SourceID, &e.SourceName, &e.Name, &e.Version, &e.Versions, &e.Digest, &e.Metadata,
			&e.Tokens, &css, &e.Status, &e.Problems, &lowContrast, &e.IndexedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ThemeCatalogEntry{}, ErrThemeNotFound
	}
	if err != nil {
		return ThemeCatalogEntry{}, fmt.Errorf("get theme catalog entry: %w", err)
	}
	if css.Valid {
		e.CSS = &css.String
	}
	e.LowContrast = lowContrast != 0
	e.IndexedAt = NormalizeTimestamp(e.IndexedAt)
	return e, nil
}

// GetThemeCatalogPreview returns the stored preview bytes for mode "light" or
// "dark". It returns ErrThemeNotFound for an unknown mode, an unknown entry,
// or an entry without that preview.
func (s *Store) GetThemeCatalogPreview(ctx context.Context, id int64, mode string) ([]byte, error) {
	// Each mode has its own constant query, so no SQL is built from a variable.
	var query string
	switch mode {
	case "light":
		query = `SELECT preview_light FROM theme_catalog_entries WHERE id = ?`
	case "dark":
		query = `SELECT preview_dark FROM theme_catalog_entries WHERE id = ?`
	default:
		return nil, ErrThemeNotFound
	}
	var data []byte
	err := s.DB.QueryRowContext(ctx, query, id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && len(data) == 0) {
		return nil, ErrThemeNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get theme catalog preview: %w", err)
	}
	return data, nil
}

// MarkThemeCatalogUnverified sets every valid entry of a source to unverified.
// A changed verify policy calls it before the re-check, so no entry stays
// valid under a policy that never checked it: the next refresh that reaches
// the registry re-verifies each entry, however long that takes.
func (s *Store) MarkThemeCatalogUnverified(ctx context.Context, sourceID int64) error {
	if _, err := s.DB.ExecContext(ctx,
		`UPDATE theme_catalog_entries SET status = 'unverified' WHERE source_id = ? AND status = 'valid'`,
		sourceID); err != nil {
		return fmt.Errorf("mark theme catalog unverified: %w", err)
	}
	return nil
}

// DeleteThemeCatalogEntriesNotIn removes the source's entries whose names are
// not in names, after a re-index. An empty names list removes every entry of
// the source.
func (s *Store) DeleteThemeCatalogEntriesNotIn(ctx context.Context, sourceID int64, names []string) error {
	keep := make(map[string]bool, len(names))
	for _, n := range names {
		keep[n] = true
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("delete theme catalog entries: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, `SELECT name FROM theme_catalog_entries WHERE source_id = ?`, sourceID)
	if err != nil {
		return fmt.Errorf("delete theme catalog entries: list: %w", err)
	}
	var stale []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			_ = rows.Close()
			return fmt.Errorf("delete theme catalog entries: scan: %w", err)
		}
		if !keep[n] {
			stale = append(stale, n)
		}
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("delete theme catalog entries: close: %w", err)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("delete theme catalog entries: rows: %w", err)
	}
	for _, n := range stale {
		if _, err := tx.ExecContext(ctx, `DELETE FROM theme_catalog_entries WHERE source_id = ? AND name = ?`, sourceID, n); err != nil {
			return fmt.Errorf("delete theme catalog entries: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("delete theme catalog entries: commit: %w", err)
	}
	return nil
}
