package audit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5/middleware"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/strictjson"
)

// ---- tamper-evidence (hash chain) ----
//
// Every row inserted after migration 005 carries prev_hash (the previous
// row's hash) and hash = SHA-256(prev_hash || canonical(row)). A DB-level
// UPDATE changes a row's content without recomputing hash, and a DELETE
// removes a link entirely — both break the chain, which Verify detects by
// re-walking it and recomputing each hash. Rows written before migration 005
// have NULL prev_hash/hash; the chain simply starts fresh at the first row
// inserted afterward (see previousHash).
//
// Walking the surviving chain alone has a blind spot: deleting the newest
// row(s) (`DELETE FROM audit_events WHERE id > N`) leaves every remaining
// row's prev_hash/hash link intact, since nothing downstream of the deleted
// rows exists to notice they're gone. audit.head (see below) closes that
// case by anchoring the chain's far end the same way audit.checkpoint
// anchors its near end.
//
// Neither anchor defeats an attacker with DB write access who also
// recomputes and rewrites them — see the threat-model note in
// docs/security.md. This mechanism is aimed at naive in-DB tampering
// (UPDATE/DELETE that doesn't also patch the config table) and accidental
// corruption, not a knowledgeable adversary.

// chainConfigKey is the config-table key Prune writes a checkpoint under
// before deleting rows, so Verify can resume the chain across a retention
// sweep instead of needing every historical row kept forever.
const chainConfigKey = "audit.checkpoint"

// chainCheckpoint is the JSON value stored under chainConfigKey: the id and
// hash of the newest row a retention sweep is about to delete. Verify starts
// just after ID, trusting Hash as the prev_hash of the first surviving row —
// it doesn't reappear in the table, but its hash needs to be remembered for
// the link into what does survive to still check out.
type chainCheckpoint struct {
	ID   int64  `json:"id"`
	Hash string `json:"hash"`
}

// headConfigKey is the config-table key insertChained upserts, in the same
// transaction as every row insert, recording the newest row's id + hash.
//
// It exists to catch tail truncation: a DELETE that removes only the newest
// row(s) leaves every surviving row's prev_hash link intact, so walking the
// chain from audit.checkpoint alone reports no break. The head anchors the
// chain's *new* boundary the same way audit.checkpoint anchors the *old* one
// (see Prune) — together they bound the surviving rows on both ends. Prune
// only ever deletes rows older than its cutoff and writes chainConfigKey,
// never headConfigKey, so the two coexist without either clobbering the
// other.
const headConfigKey = "audit.head"

// chainHead is the JSON value stored under headConfigKey: the id and hash of
// the newest row as of the most recent insert.
type chainHead struct {
	LastID int64  `json:"lastID"`
	Hash   string `json:"hash"`
}

// writeConfigTx upserts value under key inside tx, using the same
// insert-or-update-on-conflict shape as every other config-table write.
func writeConfigTx(ctx context.Context, tx *sql.Tx, key, value string) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO config(key, value, updated_at)
		 VALUES (?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET
		     value      = excluded.value,
		     updated_at = excluded.updated_at`,
		key, value, db.NowTimestamp(),
	)
	return err
}

// canonicalize serializes the chained fields of an event into an
// unambiguous byte string. Each field is prefixed with its own length so
// that no delimiter embedded in attacker-influenced content (path, actor,
// ip, ...) can make two different rows canonicalize to the same bytes.
//
// The Reason field is included in the hash only when non-empty. This maintains
// backward compatibility with pre-migration rows (which have NULL/empty Reason):
// their hash was computed without Reason, and Verify must reproduce that
// bit-for-bit. A non-empty Reason changes the hash, so two rows differing
// only in Reason will hash differently (after the migration 007_audit_reason.sql
// lands). This preserves both the integrity of pre-migration rows and the
// security of post-migration ones.
func canonicalize(e Event) []byte {
	var buf bytes.Buffer
	field := func(s string) {
		fmt.Fprintf(&buf, "%d:", len(s))
		buf.WriteString(s)
	}
	field(e.TS)
	field(e.Actor)
	field(e.Method)
	field(e.Path)
	field(e.Target)
	field(strconv.Itoa(e.Status))
	field(e.IP)
	// Only include Reason in the canonical form if it is non-empty.
	// Empty Reason must serialize identically to pre-migration rows (no Reason field at all).
	// Source (spec 040) is appended after the Reason slot. When Source is set the Reason
	// slot is always written, even if empty ("0:"), so Reason="sftp" and Source="sftp" can
	// never canonicalize to the same bytes. Rows without Source are unchanged.
	if e.Reason != "" || e.Source != "" {
		field(e.Reason)
	}
	if e.Source != "" {
		field(e.Source)
	}
	return buf.Bytes()
}

// computeHash chains prevHash into the SHA-256 of the canonicalized row, so
// altering any field of the row, or splicing in a different predecessor,
// changes the result.
func computeHash(prevHash string, e Event) string {
	h := sha256.New()
	h.Write([]byte(prevHash))
	h.Write(canonicalize(e))
	return hex.EncodeToString(h.Sum(nil))
}

// insertChainedEvent appends one row to audit_events, chaining it to the
// previous row's hash so a later DB-level UPDATE or DELETE against
// audit_events is detectable via Verify. It also upserts audit.head (see
// headConfigKey) in the same transaction, so the newest-row anchor Verify
// checks against is never out of sync with what was actually committed.
//
// chainTransaction bounds local waiters and serializes PostgreSQL writers across API replicas.
func (a *Auditor) insertChainedEvent(ctx context.Context, e Event) error {
	return a.chainTransaction(ctx, "insert", insertBudget, func(ctx context.Context, tx *sql.Tx) error {
		return a.appendEvent(ctx, tx, e)
	})
}

// CommitChange appends one policy event and commits it with the change.
// The external sinks and the HTTP middleware see it only after commit.
func (a *Auditor) CommitChange(ctx context.Context, tx *sql.Tx, e Event) error {
	e.IP = middleware.GetClientIP(ctx)
	if err := a.commitEvent(ctx, tx, e); err != nil {
		return err
	}
	MarkRecorded(ctx)
	return nil
}

// CommitReceipt emits a previously journaled Kubernetes decision with its
// original actor, network origin and target. A recovery request may have its
// own outcome, so recording the receipt leaves its middleware flag alone.
func (a *Auditor) CommitReceipt(ctx context.Context, tx *sql.Tx, e Event, target Attribution) error {
	ctx = withAttribution(ctx)
	attribute(ctx, target)
	return a.commitEvent(ctx, tx, e)
}

func (a *Auditor) commitEvent(ctx context.Context, tx *sql.Tx, e Event) error {
	if a.db.Driver == "postgres" {
		if _, err := tx.ExecContext(ctx, "LOCK TABLE audit_events IN SHARE ROW EXCLUSIVE MODE"); err != nil {
			return fmt.Errorf("lock audit chain: %w", err)
		}
	}
	e.TS = time.Now().UTC().Format(time.RFC3339Nano)
	if err := a.appendEvent(ctx, tx, e); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit audit event: %w", err)
	}
	a.deliverCommitted(e)
	return nil
}

// nullIfEmpty binds an empty string as SQL NULL, so dashboard rows keep source NULL.
func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (a *Auditor) appendEvent(ctx context.Context, tx *sql.Tx, e Event) error {
	prevHash, err := a.previousHash(ctx, tx)
	if err != nil {
		return fmt.Errorf("read previous audit hash: %w", err)
	}

	hash := computeHash(prevHash, e)

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO audit_events(ts, actor, method, path, target, status, ip, reason, source, prev_hash, hash)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.TS, e.Actor, e.Method, e.Path, e.Target, e.Status, e.IP, e.Reason, nullIfEmpty(e.Source), prevHash, hash,
	); err != nil {
		return fmt.Errorf("insert audit event: %w", err)
	}

	// Read back the id of the row just inserted rather than relying on
	// driver-specific LastInsertId support (pgx's stdlib driver doesn't
	// implement it): this SELECT runs inside the same tx, guarded by
	// the chain gate, so it sees the row this call just inserted.
	var newID int64
	if err := tx.QueryRowContext(ctx,
		`SELECT id FROM audit_events ORDER BY id DESC LIMIT 1`,
	).Scan(&newID); err != nil {
		return fmt.Errorf("read new audit row id: %w", err)
	}

	if a := currentAttribution(ctx); a.Scope.Verified() {
		if _, err := tx.ExecContext(ctx, "INSERT INTO audit_scope_targets(event_id,registration_uid,namespace_uid,operation,subject,server_uid) VALUES(?,?,?,?,?,?)", newID, a.Scope.RegistrationUID, a.Scope.NamespaceUID, a.Operation, a.Subject, a.ServerUID); err != nil {
			return fmt.Errorf("index scoped audit event: %w", err)
		}
	}
	head, err := json.Marshal(chainHead{LastID: newID, Hash: hash})
	if err != nil {
		return fmt.Errorf("encode audit head: %w", err)
	}
	if err := writeConfigTx(ctx, tx, headConfigKey, string(head)); err != nil {
		return fmt.Errorf("write audit head: %w", err)
	}
	if a.webhook.durable() && a.webhook.active() {
		if err := webhookPosition.ensureTx(ctx, tx, newID); err != nil {
			return err
		}
	}
	if a.s3.durable() {
		if err := s3Position.ensureTx(ctx, tx, newID); err != nil {
			return err
		}
	}

	return nil
}

// previousHash returns the hash to chain the next insert from: the current
// latest row's hash, the latest retention checkpoint's hash if the table has
// been pruned to empty (or the latest row predates this feature and carries
// no hash), or "" (genesis) if neither exists yet.
func (a *Auditor) previousHash(ctx context.Context, tx *sql.Tx) (string, error) {
	var hash sql.NullString
	err := tx.QueryRowContext(ctx,
		`SELECT hash FROM audit_events ORDER BY id DESC LIMIT 1`,
	).Scan(&hash)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// Empty table: fresh install, or every row was just pruned. Either
		// way, fall through to the checkpoint below.
	case err != nil:
		return "", err
	default:
		if hash.Valid && hash.String != "" {
			return hash.String, nil
		}
		// The latest row predates this feature (migrated in with a NULL
		// hash): the chain restarts here at genesis.
		return "", nil
	}

	cp, err := loadChainCheckpoint(ctx, tx)
	if err != nil {
		return "", fmt.Errorf("read previous audit position: %w", err)
	}
	return cp.Hash, nil
}

func loadChainCheckpoint(ctx context.Context, tx *sql.Tx) (chainCheckpoint, error) {
	var cp chainCheckpoint
	raw, ok, err := db.ConfigValueTx(ctx, tx, chainConfigKey)
	if err != nil {
		return cp, fmt.Errorf("load audit checkpoint: %w", err)
	}
	if ok && (!strictjson.Decode([]byte(raw), &cp) || cp.ID <= 0 || !validChainHash(cp.Hash)) {
		return chainCheckpoint{}, errors.New("invalid audit retention checkpoint")
	}
	return cp, nil
}

func validChainHash(hash string) bool {
	if len(hash) != 2*sha256.Size {
		return false
	}
	_, err := hex.DecodeString(hash)
	return err == nil
}

// VerifyResult is the outcome of walking the audit_events hash chain.
type VerifyResult struct {
	OK         bool   `json:"ok"`
	FirstBadID int64  `json:"firstBadId,omitempty"`
	Checked    int64  `json:"checked"`
	Message    string `json:"message"`
}

// Verify walks the audit_events hash chain from the latest retention
// checkpoint (or genesis, if the table has never been pruned), recomputing
// each row's hash. It checks both that a row's stored hash matches its
// current content (an UPDATE would change the content without updating the
// hash) and that its prev_hash matches the previous row's hash (a DELETE, or
// an inserted/reordered row, breaks that link). It stops and reports at the
// first break; rows written before migration 005 (NULL hash) are treated as
// pre-chain history, not breaks.
//
// Walking the chain can't see a truncated tail on its own (nothing survives
// to complain about a missing successor), so after the walk it separately
// checks audit.head — see verifyHead.
func (a *Auditor) Verify(ctx context.Context) (VerifyResult, error) {
	// Read the checkpoint, rows and head from the same point in time even
	// when another replica is writing or pruning the chain.
	var opts *sql.TxOptions
	if a.db.Driver == "postgres" {
		opts = &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
	}
	tx, err := a.db.DB.BeginTx(ctx, opts)
	if err != nil {
		return VerifyResult{}, fmt.Errorf("begin audit verification: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	return VerifySnapshot(ctx, tx)
}

// VerifySnapshot checks the retained audit chain inside the caller's stable
// transaction so recovery and the policy digest see exactly the same events.
func VerifySnapshot(ctx context.Context, tx *sql.Tx) (VerifyResult, error) {
	cp, err := loadChainCheckpoint(ctx, tx)
	if err != nil {
		return VerifyResult{}, fmt.Errorf("read verification boundary: %w", err)
	}
	expectedPrev := cp.Hash

	rows, err := tx.QueryContext(ctx,
		`SELECT id, ts, actor, method, path, COALESCE(target,''), status, COALESCE(ip,''), COALESCE(reason,''), COALESCE(source,''), COALESCE(prev_hash,''), COALESCE(hash,'')
		 FROM audit_events ORDER BY id ASC`,
	)
	if err != nil {
		return VerifyResult{}, fmt.Errorf("query audit chain: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var checked int64
	for rows.Next() {
		var e Event
		var prevHash, hash string
		if err := rows.Scan(&e.ID, &e.TS, &e.Actor, &e.Method, &e.Path, &e.Target, &e.Status, &e.IP, &e.Reason, &e.Source, &prevHash, &hash); err != nil {
			return VerifyResult{}, fmt.Errorf("scan audit row: %w", err)
		}
		if e.ID <= cp.ID {
			return VerifyResult{FirstBadID: e.ID, Checked: checked, Message: "retained event overlaps the audit checkpoint"}, nil
		}
		if hash == "" && prevHash == "" && expectedPrev == "" {
			continue // Only a leading pre-chain prefix may lack hashes.
		}
		checked++
		if prevHash != expectedPrev {
			return VerifyResult{
				OK: false, FirstBadID: e.ID, Checked: checked,
				Message: fmt.Sprintf("row %d: prev_hash does not match the previous row's hash (a row was inserted, deleted, or reordered)", e.ID),
			}, nil
		}
		if want := computeHash(prevHash, e); want != hash {
			return VerifyResult{
				OK: false, FirstBadID: e.ID, Checked: checked,
				Message: fmt.Sprintf("row %d: stored hash does not match its recomputed content (the row was modified)", e.ID),
			}, nil
		}
		expectedPrev = hash
	}
	if err := rows.Err(); err != nil {
		return VerifyResult{}, fmt.Errorf("iterate audit chain: %w", err)
	}
	// Finish reading before the next query on this transaction.
	if err := rows.Close(); err != nil {
		return VerifyResult{}, fmt.Errorf("close audit chain rows: %w", err)
	}

	if brk, err := verifyHead(ctx, tx, cp, checked); err != nil {
		return VerifyResult{}, err
	} else if brk != nil {
		return *brk, nil
	}

	return VerifyResult{OK: true, Checked: checked, Message: "audit chain intact"}, nil
}

// verifyHead checks the audit.head anchor written by insertChained, closing
// the gap the chain walk above can't see: DELETE FROM audit_events WHERE
// id > N removes only the newest row(s), so every surviving row's prev_hash
// link still checks out and the walk reports no break. The head remembers
// what the newest row was as of the last insert; if that row is now gone,
// or its content no longer matches, the tail was truncated (or otherwise
// altered) after the fact.
//
// After a full prune the exact checkpoint must agree with the head.
func verifyHead(ctx context.Context, tx *sql.Tx, cp chainCheckpoint, checked int64) (*VerifyResult, error) {
	raw, ok, err := db.ConfigValueTx(ctx, tx, headConfigKey)
	if err != nil {
		return nil, fmt.Errorf("load audit head: %w", err)
	}
	if !ok {
		var hashed bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM audit_events WHERE hash IS NOT NULL AND hash<>'')").Scan(&hashed); err != nil {
			return nil, fmt.Errorf("inspect unanchored history: %w", err)
		}
		if hashed || cp.ID > 0 {
			return &VerifyResult{Checked: checked, Message: "missing audit head"}, nil
		}
		return nil, nil // Fresh or entirely pre-chain.
	}
	var head chainHead
	if !strictjson.Decode([]byte(raw), &head) || head.LastID <= 0 || !validChainHash(head.Hash) {
		return nil, errors.New("invalid audit head")
	}

	var id int64
	var hash string
	err = tx.QueryRowContext(ctx,
		"SELECT id,COALESCE(hash,'') FROM audit_events ORDER BY id DESC LIMIT 1",
	).Scan(&id, &hash)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if cp.ID == head.LastID && cp.Hash == head.Hash {
			return nil, nil
		}
	case err != nil:
		return nil, fmt.Errorf("read audit head row: %w", err)
	}
	if id < head.LastID {
		return &VerifyResult{
			OK: false, FirstBadID: head.LastID, Checked: checked,
			Message: fmt.Sprintf("row %d: recorded as the chain's newest row but is now missing (the tail was truncated)", head.LastID),
		}, nil
	}
	if id != head.LastID || hash != head.Hash {
		return &VerifyResult{
			OK: false, FirstBadID: head.LastID, Checked: checked,
			Message: fmt.Sprintf("row %d: recorded as the chain's newest row but its hash no longer matches (the row was modified)", head.LastID),
		}, nil
	}
	return nil, nil
}
