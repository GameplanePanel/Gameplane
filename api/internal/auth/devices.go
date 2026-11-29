package auth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

// DeviceTokenPrefix starts every per-device app token (spec 047), so the bearer
// path can tell a device token from any other credential without a lookup.
const DeviceTokenPrefix = "gpdev_"

// DeviceAuditSource is the audit_events.source value of every request, and of every
// device sign-in, sign-out, rename and revoke, authenticated by a device token.
const DeviceAuditSource = "app"

// The two platforms a device can report.
const (
	DevicePlatformAndroid = "android"
	DevicePlatformIOS     = "ios"
)

const (
	deviceTokenRandomBytes = 32
	deviceTokenBodyLen     = 43 // base64 raw URL encoding of 32 bytes
	deviceTokenShownLen    = 8  // characters after the prefix kept for lists
	maxDeviceNameLen       = 64
	maxActiveDevices       = 10
	deviceRevokedKeep      = 30 * 24 * time.Hour
	deviceAlertKeep        = 7 * 24 * time.Hour
)

// Device is the listed view of a signed-in device. The token is never part of it.
type Device struct {
	ID          int64      `json:"id"`
	Name        string     `json:"name"`
	Platform    string     `json:"platform"`
	TokenPrefix string     `json:"tokenPrefix"`
	CreatedAt   time.Time  `json:"createdAt"`
	LastUsedAt  *time.Time `json:"lastUsedAt"`
	Alerts      bool       `json:"alerts"`
	Current     bool       `json:"current"`
}

// Errors returned by the device store. Handlers map them to responses.
var (
	ErrDeviceName      = errors.New("device: name must be 1 to 64 characters without control characters")
	ErrDevicePlatform  = errors.New("device: platform must be android or ios")
	ErrDeviceDuplicate = errors.New("device: name already in use")
	ErrDeviceLimit     = errors.New("device: too many active devices")
	ErrDeviceNotFound  = errors.New("device: not found")
)

// DeviceCaller identifies the device that authenticated a request.
type DeviceCaller struct {
	ID     int64
	UserID int64
	Name   string
}

type deviceCallerKey struct{}

// WithDevice returns a context carrying the device that authenticated the request.
func WithDevice(ctx context.Context, c DeviceCaller) context.Context {
	return context.WithValue(ctx, deviceCallerKey{}, c)
}

// DeviceFromContext returns the device that authenticated the request, if any.
func DeviceFromContext(ctx context.Context) (DeviceCaller, bool) {
	c, ok := ctx.Value(deviceCallerKey{}).(DeviceCaller)
	return c, ok
}

// deviceLastTouch records the last last_used_at write per device ID.
var deviceLastTouch sync.Map

// validDeviceName trims name and checks its length (1 to 64 characters) and that it
// holds no control character, so the name is safe in an audit reason and a log line.
func validDeviceName(name string) (string, error) {
	name = strings.TrimSpace(name)
	n := utf8.RuneCountInString(name)
	if n < 1 || n > maxDeviceNameLen || !utf8.ValidString(name) {
		return "", ErrDeviceName
	}
	for _, r := range name {
		// Format characters (bidi overrides, zero-width joiners) can make an audit line or
		// the device list show a different name than the one stored, so they are refused too.
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return "", ErrDeviceName
		}
	}
	return name, nil
}

func validDevicePlatform(p string) bool {
	return p == DevicePlatformAndroid || p == DevicePlatformIOS
}

// validDeviceToken reports whether raw has the prefix and the fixed length of a
// generated token. It runs before any query, so malformed bearer values never reach
// the database.
func validDeviceToken(raw string) bool {
	return strings.HasPrefix(raw, DeviceTokenPrefix) && len(raw) == len(DeviceTokenPrefix)+deviceTokenBodyLen
}

// uniqueDeviceName returns name, or name with " (2)", " (3)", ... appended (kept within
// 64 characters) when an active device of the same user already has it (compared
// without regard to case). taken holds the user's active device names; with at most 10
// of them a free candidate always exists.
func uniqueDeviceName(name string, taken []string) string {
	used := make(map[string]struct{}, len(taken))
	for _, n := range taken {
		used[strings.ToLower(n)] = struct{}{}
	}
	if _, clash := used[strings.ToLower(name)]; !clash {
		return name
	}
	for i := 2; ; i++ {
		suffix := fmt.Sprintf(" (%d)", i)
		base := []rune(name)
		if keep := maxDeviceNameLen - utf8.RuneCountInString(suffix); len(base) > keep {
			base = base[:keep]
		}
		cand := string(base) + suffix
		if _, clash := used[strings.ToLower(cand)]; !clash {
			return cand
		}
	}
}

// activeDeviceNames returns the names of userID's active devices: not revoked, and
// holding the account's current session epoch.
func activeDeviceNames(ctx context.Context, q db.Reader, userID int64) ([]string, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT d.name FROM mobile_devices d JOIN users u ON u.id = d.user_id
		WHERE d.user_id = ? AND d.revoked_at IS NULL AND d.session_epoch = u.session_epoch`, userID)
	if err != nil {
		return nil, fmt.Errorf("list device names: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, fmt.Errorf("scan device name: %w", err)
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate device names: %w", err)
	}
	return out, nil
}

// CreateDevice registers a device for userID and returns it with its token, which is
// shown once and never stored (only its SHA-256 digest is). epoch is the account's
// users.session_epoch as read with the credential check, so a reset that lands while
// the sign-in runs leaves the new token dead. A name another active device of the
// user already has gets a numeric suffix. At 10 active devices it returns ErrDeviceLimit.
func (s *SessionStore) CreateDevice(ctx context.Context, userID int64, name, platform string, epoch int64) (Device, string, error) {
	name, err := validDeviceName(name)
	if err != nil {
		return Device{}, "", err
	}
	if !validDevicePlatform(platform) {
		return Device{}, "", ErrDevicePlatform
	}

	raw := make([]byte, deviceTokenRandomBytes)
	if _, err := rand.Read(raw); err != nil {
		panic("crypto/rand: " + err.Error())
	}
	token := DeviceTokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
	now := time.Now().UTC().Truncate(time.Second)
	d := Device{
		ID:          newRandomID(),
		Platform:    platform,
		TokenPrefix: token[len(DeviceTokenPrefix) : len(DeviceTokenPrefix)+deviceTokenShownLen],
		CreatedAt:   now,
		Current:     true,
	}

	tx, err := s.db.DB.BeginTx(ctx, nil)
	if err != nil {
		return Device{}, "", fmt.Errorf("begin device tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Serialise sign-ins per account before the limit check: a no-op row write takes
	// the row lock on PostgreSQL and the write lock on SQLite, so two concurrent
	// sign-ins cannot both count 9 active devices and insert.
	res, err := tx.ExecContext(ctx, `UPDATE users SET session_epoch = session_epoch WHERE id = ?`, userID)
	if err != nil {
		return Device{}, "", fmt.Errorf("lock device owner: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return Device{}, "", fmt.Errorf("lock device owner: %w", err)
	} else if n == 0 {
		return Device{}, "", fmt.Errorf("device owner: %w", sql.ErrNoRows)
	}

	taken, err := activeDeviceNames(ctx, tx, userID)
	if err != nil {
		return Device{}, "", err
	}
	if len(taken) >= maxActiveDevices {
		return Device{}, "", ErrDeviceLimit
	}
	d.Name = uniqueDeviceName(name, taken)

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO mobile_devices(id, user_id, name, platform, token_digest, token_prefix, session_epoch, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		d.ID, userID, d.Name, platform, sessionDigest(token), d.TokenPrefix, epoch, now.Format(time.RFC3339),
	); err != nil {
		return Device{}, "", fmt.Errorf("insert device: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return Device{}, "", fmt.Errorf("commit device: %w", err)
	}
	return d, token, nil
}

// deviceSelect selects userID's active devices (not revoked, current session epoch)
// with their alerts flag; callers append a filter and an order.
const deviceSelect = `
	SELECT d.id, d.name, d.platform, d.token_prefix, d.created_at, d.last_used_at, COALESCE(p.enabled, 0)
	FROM mobile_devices d
	JOIN users u ON u.id = d.user_id AND u.session_epoch = d.session_epoch
	LEFT JOIN mobile_alert_prefs p ON p.device_id = d.id
	WHERE d.user_id = ? AND d.revoked_at IS NULL`

func scanDevices(rows *sql.Rows, currentID int64) ([]Device, error) {
	out := []Device{}
	for rows.Next() {
		var (
			d        Device
			created  string
			lastUsed sql.NullString
			alerts   int
			err      error
		)
		if err = rows.Scan(&d.ID, &d.Name, &d.Platform, &d.TokenPrefix, &created, &lastUsed, &alerts); err != nil {
			return nil, fmt.Errorf("scan device: %w", err)
		}
		if d.CreatedAt, err = time.Parse(time.RFC3339, created); err != nil {
			return nil, fmt.Errorf("parse device created_at: %w", err)
		}
		if d.LastUsedAt, err = parseOptionalTime(lastUsed); err != nil {
			return nil, err
		}
		d.Alerts = alerts != 0
		d.Current = currentID != 0 && d.ID == currentID
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate devices: %w", err)
	}
	return out, nil
}

// ListDevices returns userID's active devices, newest first. currentID (0 for none)
// marks the calling device.
func (s *SessionStore) ListDevices(ctx context.Context, userID, currentID int64) ([]Device, error) {
	rows, err := s.db.DB.QueryContext(ctx, deviceSelect+` ORDER BY d.created_at DESC, d.id DESC`, userID)
	if err != nil {
		return nil, fmt.Errorf("list devices: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanDevices(rows, currentID)
}

// getDevice returns one active device of userID, or ErrDeviceNotFound.
func getDevice(ctx context.Context, q db.Reader, userID, id int64) (Device, error) {
	rows, err := q.QueryContext(ctx, deviceSelect+` AND d.id = ?`, userID, id)
	if err != nil {
		return Device{}, fmt.Errorf("get device: %w", err)
	}
	defer func() { _ = rows.Close() }()
	list, err := scanDevices(rows, 0)
	if err != nil {
		return Device{}, err
	}
	if len(list) == 0 {
		return Device{}, ErrDeviceNotFound
	}
	return list[0], nil
}

// RenameDevice renames an active device of userID and returns it with its previous
// name. The name must be 1 to 64 characters and not used by another active device of
// the user (ErrDeviceDuplicate).
func (s *SessionStore) RenameDevice(ctx context.Context, userID, id int64, name string) (Device, string, error) {
	name, err := validDeviceName(name)
	if err != nil {
		return Device{}, "", err
	}
	tx, err := s.db.DB.BeginTx(ctx, nil)
	if err != nil {
		return Device{}, "", fmt.Errorf("begin device tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	cur, err := getDevice(ctx, tx, userID, id)
	if err != nil {
		return Device{}, "", err
	}
	taken, err := activeDeviceNames(ctx, tx, userID)
	if err != nil {
		return Device{}, "", err
	}
	for _, n := range taken {
		if strings.EqualFold(n, name) && !strings.EqualFold(n, cur.Name) {
			return Device{}, "", ErrDeviceDuplicate
		}
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE mobile_devices SET name = ? WHERE id = ? AND user_id = ? AND revoked_at IS NULL`,
		name, id, userID); err != nil {
		return Device{}, "", fmt.Errorf("rename device: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return Device{}, "", fmt.Errorf("commit device rename: %w", err)
	}
	previous := cur.Name
	cur.Name = name
	return cur, previous, nil
}

// RevokeDevice revokes an active device of userID, drops its alert preferences, and
// returns its name for the audit reason. It returns ErrDeviceNotFound for an unknown,
// foreign or already revoked device.
func (s *SessionStore) RevokeDevice(ctx context.Context, userID, id int64) (string, error) {
	tx, err := s.db.DB.BeginTx(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("begin device tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var name string
	err = tx.QueryRowContext(ctx,
		`SELECT name FROM mobile_devices WHERE id = ? AND user_id = ? AND revoked_at IS NULL`, id, userID,
	).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrDeviceNotFound
	}
	if err != nil {
		return "", fmt.Errorf("find device: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE mobile_devices SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, sftpNow(), id); err != nil {
		return "", fmt.Errorf("revoke device: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM mobile_alert_prefs WHERE device_id = ?`, id); err != nil {
		return "", fmt.Errorf("delete device alert prefs: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("commit device revoke: %w", err)
	}
	return name, nil
}

// RevokeAllDevices revokes every active device of userID through ex, so a caller can
// do it inside its own transaction, and drops their alert preferences.
func (s *SessionStore) RevokeAllDevices(ctx context.Context, ex db.Execer, userID int64) error {
	if _, err := ex.ExecContext(ctx,
		`UPDATE mobile_devices SET revoked_at = ? WHERE user_id = ? AND revoked_at IS NULL`, sftpNow(), userID); err != nil {
		return fmt.Errorf("revoke devices: %w", err)
	}
	if _, err := ex.ExecContext(ctx,
		`DELETE FROM mobile_alert_prefs WHERE device_id IN (SELECT id FROM mobile_devices WHERE user_id = ?)`, userID); err != nil {
		return fmt.Errorf("delete devices alert prefs: %w", err)
	}
	return nil
}

// lookupDevice resolves a raw bearer token to its owner and device. It returns
// sql.ErrNoRows for a malformed, unknown, revoked or epoch-mismatched token. It is
// read-only: stale rows are marked revoked by the hourly device GC.
func (s *SessionStore) lookupDevice(ctx context.Context, raw string) (*User, DeviceCaller, error) {
	if !validDeviceToken(raw) {
		return nil, DeviceCaller{}, sql.ErrNoRows
	}
	digest := sessionDigest(raw)
	var (
		u User
		c DeviceCaller
	)
	err := s.db.DB.QueryRowContext(ctx, `
		SELECT d.id, d.name, u.id, u.username, u.display_name, u.email, u.role
		FROM mobile_devices d JOIN users u ON u.id = d.user_id
		WHERE d.token_digest = ? AND d.revoked_at IS NULL AND d.session_epoch = u.session_epoch`,
		digest,
	).Scan(&c.ID, &c.Name, &u.ID, &u.Username, &u.DisplayName, &u.Email, &u.Role)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, DeviceCaller{}, sql.ErrNoRows
	}
	if err != nil {
		return nil, DeviceCaller{}, fmt.Errorf("lookup device: %w", err)
	}
	c.UserID = u.ID
	perms, err := s.LoadPerms(ctx, u.ID)
	if err != nil {
		return nil, DeviceCaller{}, fmt.Errorf("lookup device: %w", err)
	}
	u.Perms = perms
	return &u, c, nil
}

// touchDevice writes last_used_at for deviceID at most once per lastUsedInterval.
// Errors are logged and ignored: a failed touch must not fail the request.
func (s *SessionStore) touchDevice(ctx context.Context, deviceID int64) {
	now := time.Now()
	if v, ok := deviceLastTouch.Load(deviceID); ok {
		if last, isTime := v.(time.Time); isTime && now.Sub(last) < lastUsedInterval {
			return
		}
	}
	deviceLastTouch.Store(deviceID, now)
	if _, err := s.db.DB.ExecContext(ctx,
		`UPDATE mobile_devices SET last_used_at = ? WHERE id = ?`, now.UTC().Format(time.RFC3339), deviceID,
	); err != nil {
		slog.Debug("device last_used_at", "err", err)
	}
}

// gcDevices is the device part of the session GC sweep: it marks devices whose epoch no
// longer matches the account's as revoked, deletes the alert preferences and inbox rows
// of revoked devices, deletes inbox rows older than 7 days, deletes devices revoked more
// than 30 days ago, and deletes expired single sign-on codes.
func (s *SessionStore) gcDevices(ctx context.Context, now time.Time) {
	nowStr := now.Format(time.RFC3339)
	revokedCutoff := now.Add(-deviceRevokedKeep).Format(time.RFC3339)
	alertCutoff := now.Add(-deviceAlertKeep).Format(time.RFC3339)
	for _, st := range []struct {
		name  string
		query string
		args  []any
	}{
		{"mark stale", `UPDATE mobile_devices SET revoked_at = ? WHERE revoked_at IS NULL
			AND session_epoch <> (SELECT u.session_epoch FROM users u WHERE u.id = mobile_devices.user_id)`, []any{nowStr}},
		{"alert prefs", `DELETE FROM mobile_alert_prefs WHERE device_id IN (SELECT id FROM mobile_devices WHERE revoked_at IS NOT NULL)`, nil},
		{"alerts", `DELETE FROM mobile_alerts WHERE created_at < ?
			OR device_id IN (SELECT id FROM mobile_devices WHERE revoked_at IS NOT NULL)`, []any{alertCutoff}},
		{"devices", `DELETE FROM mobile_devices WHERE revoked_at < ?`, []any{revokedCutoff}},
		{"signin codes", `DELETE FROM mobile_signin_codes WHERE expires_at < ?`, []any{nowStr}},
	} {
		if _, err := s.db.DB.ExecContext(ctx, st.query, st.args...); err != nil {
			slog.Warn("device gc", "step", st.name, "err", err)
		}
	}
}
