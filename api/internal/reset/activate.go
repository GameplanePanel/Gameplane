package reset

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/db"
)

// Fence binds an operator's maintenance record to the inspected inputs and
// an independently stored, verified SQL backup and audit position.
type Fence struct {
	Window            string `json:"window"`
	OldReadersDrained bool   `json:"oldReadersDrained"`
	WritersIsolated   bool   `json:"writersIsolated"`
	Digest            string `json:"digest"`
	BackupSHA256      string `json:"backupSha256"`
	AuditID           int64  `json:"auditId"`
	AuditHash         string `json:"auditHash"`
	// Missing logical bindings may be reconstructed only for the existing
	// primary role of explicitly named accounts. Other local grants retire.
	ConfirmPrimary []int64 `json:"confirmPrimary,omitempty"`
}

func (f Fence) valid(backupHash string) bool {
	return f.Window != "" && f.WritersIsolated && f.OldReadersDrained && len(f.Digest) == 64 && len(backupHash) == 64 && backupHash == f.BackupSHA256
}

// VerifySQLiteBackup opens a distinct recovery copy without creating files
// or applying migrations. An interrupted migration or a successful retry can
// have a newer live schema, so compare the original audit fence in either case.
func VerifySQLiteBackup(ctx context.Context, live *db.Store, path string, fence Fence, scopes []Scope) error {
	backup, err := db.OpenInspection(ctx, "sqlite", path)
	if err != nil {
		return fmt.Errorf("open recovery database: %w", err)
	}
	defer func() { _ = backup.Close() }()
	var health, backupVersion string
	if err := backup.DB.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&health); err != nil {
		return fmt.Errorf("check recovery database integrity: %w", err)
	}
	if health != "ok" {
		return errors.New("SQLite recovery database failed integrity check")
	}
	const latest = "SELECT version FROM schema_migrations ORDER BY version DESC LIMIT 1"
	if err := backup.DB.QueryRowContext(ctx, latest).Scan(&backupVersion); err != nil {
		return fmt.Errorf("read backup migration: %w", err)
	}
	_, migrated, err := live.ResetSchema(ctx, live.DB)
	if err != nil {
		return fmt.Errorf("inspect live schema: %w", err)
	}
	var active int
	if migrated {
		if err := live.DB.QueryRowContext(ctx, "SELECT active FROM access_reset_state WHERE id=1").Scan(&active); err != nil {
			return fmt.Errorf("read live cutover state: %w", err)
		}
	} else {
		var version string
		if err := live.DB.QueryRowContext(ctx, latest).Scan(&version); err != nil {
			return fmt.Errorf("read live migration: %w", err)
		}
		if backupVersion != version {
			return errors.New("backup schema differs from the live database")
		}
	}
	_, upgraded, err := backup.ResetSchema(ctx, backup.DB)
	if err != nil {
		return fmt.Errorf("inspect backup schema: %w", err)
	}
	report, err := build(ctx, backup.DB, upgraded, scopes)
	if err != nil {
		return fmt.Errorf("read backed-up access policy: %w", err)
	}
	if report.AuditID != fence.AuditID || report.AuditHash != fence.AuditHash || (active != 1 && report.Digest != fence.Digest) {
		return errors.New("backup access policy or audit position differs from the fenced report")
	}
	if err := verifyAuditAnchor(ctx, backup.DB, fence.AuditID, fence.AuditHash); err != nil {
		return fmt.Errorf("verify backup audit evidence: %w", err)
	}
	if active != 1 {
		if _, err := fence.VerifySnapshot(ctx, live.DB, migrated, scopes); err != nil {
			return fmt.Errorf("verify live SQLite policy: %w", err)
		}
	}
	return nil
}

// Activate commits migrations, the boundary, review evidence, retired rows
// and the audit event together. An interrupted upgrade leaves serving closed.
func Activate(ctx context.Context, store *db.Store, credential Credential, scopes []Scope, f Fence, backupHash string) (bool, error) {
	if !f.valid(backupHash) {
		return false, errors.New("a verified backup, fenced writers, drained readers and a fenced dry run are required")
	}
	_, migrated, err := store.ResetSchema(ctx, store.DB)
	if err != nil {
		return false, fmt.Errorf("check schema before activation: %w", err)
	}
	if _, err := credential.Admin(ctx, store.DB, migrated); err != nil {
		return false, fmt.Errorf("verify administrator before activation: %w", err)
	}
	if !migrated {
		report, err := Inspect(ctx, store, credential, scopes)
		if err != nil {
			return false, fmt.Errorf("inspect policy before migration: %w", err)
		}
		if err := checkReport(report, f); err != nil {
			return false, fmt.Errorf("check pre-migration fence: %w", err)
		}
	}
	tx, err := store.BeginAccessReset(ctx)
	if err != nil {
		return false, fmt.Errorf("begin access reset transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	id, err := credential.Admin(ctx, tx, true)
	if err != nil {
		return false, fmt.Errorf("verify administrator during activation: %w", err)
	}
	if done, err := f.AlreadyActivated(ctx, tx); err != nil {
		return false, fmt.Errorf("check access reset recovery point: %w", err)
	} else if done {
		return false, nil
	}
	if err := verifyInactivePolicy(ctx, tx); err != nil {
		return false, fmt.Errorf("verify access state before activation: %w", err)
	}
	report, err := f.VerifySnapshot(ctx, tx, true, scopes)
	if err != nil {
		return false, fmt.Errorf("check activation fence: %w", err)
	}
	if err := verifyRetainedAudit(ctx, tx); err != nil {
		return false, fmt.Errorf("check activation audit evidence: %w", err)
	}
	for _, p := range report.People {
		if p.Bound {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace,binding_kind) SELECT ?,name,'local','*','primary' FROM roles WHERE name=?`, p.ID, p.Role); err != nil {
			return false, fmt.Errorf("restore primary role binding: %w", err)
		}
		var verified int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM user_role_bindings WHERE binding_kind='primary' AND user_id=? AND role_name=?", p.ID, p.Role).Scan(&verified); err != nil {
			return false, fmt.Errorf("verify primary role binding for account %d: %w", p.ID, err)
		}
		if verified != 1 {
			return false, fmt.Errorf("primary role could not be preserved for account %d", p.ID)
		}
	}
	if err := enqueue(ctx, tx, report); err != nil {
		return false, fmt.Errorf("prepare access reassignment review: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM user_role_bindings WHERE binding_kind='legacy'"); err != nil {
		return false, fmt.Errorf("retire legacy role bindings: %w", err)
	}
	raw, err := json.Marshal(f)
	if err != nil {
		return false, fmt.Errorf("encode access reset fence: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "UPDATE access_reset_state SET active=1,activated_at=?,recovery_point=?,revision=revision+1 WHERE id=1 AND active=0", report.Observed, string(raw)); err != nil {
		return false, fmt.Errorf("activate access reset state: %w", err)
	}
	var name string
	if err := tx.QueryRowContext(ctx, "SELECT username FROM users WHERE id=?", id).Scan(&name); err != nil {
		return false, fmt.Errorf("read access reset actor: %w", err)
	}
	change, err := json.Marshal(map[string]any{"actorId": id, "operationId": f.Digest, "fence": f, "reviewItems": report.Items, "retainedPrimary": report.People})
	if err != nil {
		return false, fmt.Errorf("encode access reset audit event: %w", err)
	}
	if err := audit.New(store).CommitChange(ctx, tx, audit.Event{Actor: name, Method: "ACTIVATE", Path: "/access/reset", Target: f.Window, Reason: string(change), Status: 200}); err != nil {
		return false, fmt.Errorf("commit access reset audit event: %w", err)
	}
	return true, nil
}

// AlreadyActivated permits an idempotent retry only with the original fenced
// inputs. Later grants legitimately differ from the verified pre-reset backup.
func (f Fence) AlreadyActivated(ctx context.Context, q db.Reader) (bool, error) {
	var active int
	var point string
	if err := q.QueryRowContext(ctx, "SELECT active,recovery_point FROM access_reset_state WHERE id=1").Scan(&active, &point); err != nil {
		return false, fmt.Errorf("read access reset recovery point: %w", err)
	}
	if active == 0 {
		return false, nil
	}
	var prior Fence
	if err := json.Unmarshal([]byte(point), &prior); err != nil || prior.Window != f.Window ||
		prior.Digest != f.Digest || prior.BackupSHA256 != f.BackupSHA256 ||
		prior.AuditID != f.AuditID || prior.AuditHash != f.AuditHash ||
		prior.OldReadersDrained != f.OldReadersDrained || prior.WritersIsolated != f.WritersIsolated ||
		!slices.Equal(prior.ConfirmPrimary, f.ConfirmPrimary) {
		return false, errors.New("installation already active at a different recovery point")
	}
	return true, nil
}

// VerifySnapshot checks an already authenticated SQL snapshot against the dry
// run. The caller must read the policy rows it acts on in the same transaction.
func (f Fence) VerifySnapshot(ctx context.Context, q db.Reader, migrated bool, scopes []Scope) (Report, error) {
	r, err := build(ctx, q, migrated, scopes)
	if err != nil {
		return Report{}, fmt.Errorf("inspect fenced access policy: %w", err)
	}
	if err := checkReport(r, f); err != nil {
		return Report{}, fmt.Errorf("verify access policy: %w", err)
	}
	// Direct fresh-install callers may have no events. The activation CLI
	// separately requires a retained audit event before inspecting a backup.
	if r.AuditID != 0 || r.AuditHash != "" {
		if err := verifyAuditAnchor(ctx, q, r.AuditID, r.AuditHash); err != nil {
			return Report{}, fmt.Errorf("verify fenced audit evidence: %w", err)
		}
	}
	return r, nil
}

func checkReport(r Report, f Fence) error {
	if f.Digest != r.Digest || r.AuditID != f.AuditID || r.AuditHash != f.AuditHash {
		return errors.New("fenced inventory or independent audit position changed; rerun dry run")
	}
	for _, p := range r.People {
		if !p.Bound && !slices.Contains(f.ConfirmPrimary, p.ID) {
			return fmt.Errorf("confirm the missing logical primary binding for account %d before activation", p.ID)
		}
	}
	return nil
}

func enqueue(ctx context.Context, tx *sql.Tx, r Report) error {
	for _, it := range r.Items {
		raw, err := json.Marshal(it)
		if err != nil {
			return fmt.Errorf("encode access reset review evidence: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO access_reset_review(id,source,subject_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,prior_role,evidence,observed_at)
			VALUES (?,?,NULLIF(?,0),?,?,?,?,?,?,?,?,?) ON CONFLICT (id) DO NOTHING`,
			it.ID, it.Source, it.Subject, it.Cluster, it.Namespace, it.Server, it.Registration, it.NamespaceUID, it.UID, it.PriorRole, string(raw), r.Observed); err != nil {
			return fmt.Errorf("insert access reset review item: %w", err)
		}
	}
	return nil
}
