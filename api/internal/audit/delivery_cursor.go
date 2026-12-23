package audit

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

// Delivery positions.
//
// A durable sink (webhook, S3) uses the audit table as its outbox: it keeps the
// id of the last row it is done with in the config table and ships the rows
// past it in id order. The same value carries the lease that lets one API
// replica at a time deliver for that sink. Every change is a compare-and-swap
// on the stored value, so a replica that lost the lease cannot move it.

// deliveryPosition names one sink's position: its config-table key and the
// sink's name in error texts.
type deliveryPosition struct {
	key, name string
}

// deliveryCursor is the JSON value stored under a position's key. LastID is
// the newest row the sink is done with. Holder and LeaseUntil name the replica
// that currently delivers, so several API replicas do not all send every event.
type deliveryCursor struct {
	LastID     int64  `json:"lastID"`
	Holder     string `json:"holder,omitempty"`
	LeaseUntil string `json:"leaseUntil,omitempty"`
}

// encode returns the stored JSON form. It cannot fail: the cursor holds only
// an integer and strings.
func (c deliveryCursor) encode() string {
	raw, _ := json.Marshal(c)
	return string(raw)
}

// newDeliveryHolder names this replica in a delivery lease. crypto/rand
// cannot fail since Go 1.24, so there is no fallback.
func newDeliveryHolder() string { return rand.Text() }

// decode turns a config-table read into a cursor. ok=false means that no
// position exists yet.
func (p deliveryPosition) decode(raw string, ok bool, err error) (deliveryCursor, bool, error) {
	var cur deliveryCursor
	if err != nil {
		return cur, false, fmt.Errorf("read audit %s position: %w", p.name, err)
	}
	if !ok {
		return cur, false, nil
	}
	if err := json.Unmarshal([]byte(raw), &cur); err != nil {
		return cur, false, fmt.Errorf("decode audit %s position: %w", p.name, err)
	}
	return cur, true, nil
}

// ensureTx creates the delivery position, inside the transaction that appends
// row newID, when none exists yet. Delivery then starts with that row: turning
// the sink on must not replay the whole stored history.
func (p deliveryPosition) ensureTx(ctx context.Context, tx *sql.Tx, newID int64) error {
	_, ok, err := db.ConfigValueTx(ctx, tx, p.key)
	if err != nil {
		return fmt.Errorf("read audit %s position: %w", p.name, err)
	}
	if ok {
		return nil
	}
	if err := writeConfigTx(ctx, tx, p.key, deliveryCursor{LastID: newID - 1}.encode()); err != nil {
		return fmt.Errorf("write audit %s position: %w", p.name, err)
	}
	return nil
}

// undeliveredBeforeTx returns how many rows older than cutoffStr the sink has
// not delivered, and the id of the last row it is done with. Without a
// position nothing is waiting: the count is 0 and the id math.MaxInt64.
func (p deliveryPosition) undeliveredBeforeTx(ctx context.Context, tx *sql.Tx, cutoffStr string) (count, lastID int64, err error) {
	raw, found, err := db.ConfigValueTx(ctx, tx, p.key)
	cur, ok, err := p.decode(raw, found, err)
	if err != nil {
		return 0, 0, err
	}
	if !ok {
		return 0, math.MaxInt64, nil
	}
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM audit_events WHERE ts < ? AND id > ?`, cutoffStr, cur.LastID,
	).Scan(&count); err != nil {
		return 0, 0, fmt.Errorf("count undelivered audit events: %w", err)
	}
	return count, cur.LastID, nil
}

// deliveryLease is one replica's access to a position.
type deliveryLease struct {
	deliveryPosition
	store  *db.Store
	holder string
	ttl    time.Duration
}

// heldPosition is the position during one delivery pass.
type heldPosition struct {
	lease deliveryLease
	raw   string // stored cursor value, for the compare-and-swap
	cur   deliveryCursor
	moved bool // the position moved
}

// errLeaseLost ends a pass quietly: another replica changed the position.
var errLeaseLost = errors.New("audit delivery taken over")

func (l deliveryLease) load(ctx context.Context) (string, deliveryCursor, bool, error) {
	raw, found, err := l.store.ConfigValue(ctx, l.key)
	cur, ok, err := l.decode(raw, found, err)
	return raw, cur, ok, err
}

// begin loads the position for one pass. ok=false means there is nothing to do
// here: no row was appended since the sink was enabled, or another replica
// delivers. It does not write: the first save takes the lease.
func (l deliveryLease) begin(ctx context.Context) (*heldPosition, bool, error) {
	raw, cur, ok, err := l.load(ctx)
	if err != nil || !ok {
		return nil, false, err
	}
	if cur.Holder != "" && cur.Holder != l.holder {
		if until, perr := time.Parse(time.RFC3339, cur.LeaseUntil); perr == nil && until.After(time.Now().UTC()) {
			return nil, false, nil
		}
	}
	return &heldPosition{lease: l, raw: raw, cur: cur}, true, nil
}

// save stores the position and takes or renews the lease, only when the stored
// value is unchanged since the last load or save. It returns errLeaseLost when
// another replica changed it meanwhile.
func (h *heldPosition) save(ctx context.Context, lastID int64) error {
	next := deliveryCursor{
		LastID: lastID, Holder: h.lease.holder,
		LeaseUntil: time.Now().UTC().Add(h.lease.ttl).Format(time.RFC3339),
	}
	ok, err := h.lease.swap(ctx, h.raw, next)
	if err != nil {
		return err
	}
	if !ok {
		return errLeaseLost
	}
	h.moved = h.moved || lastID != h.cur.LastID
	h.raw, h.cur = next.encode(), next
	return nil
}

// swap writes next only when the stored value is still prev.
func (l deliveryLease) swap(ctx context.Context, prev string, next deliveryCursor) (bool, error) {
	// The position must survive a cancelled worker context: a delivered row
	// whose position is not saved is sent again after restart.
	// A deadline is kept, so the last pass at shutdown stays in its budget.
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if deadline, ok := ctx.Deadline(); ok {
		var stop context.CancelFunc
		writeCtx, stop = context.WithDeadline(writeCtx, deadline)
		defer stop()
	}
	var n int64
	res, err := l.store.DB.ExecContext(writeCtx,
		`UPDATE config SET value = ?, updated_at = ? WHERE key = ? AND value = ?`,
		next.encode(), db.NowTimestamp(), l.key, prev)
	if err == nil {
		n, err = res.RowsAffected()
	}
	if err != nil {
		return false, fmt.Errorf("write audit %s position: %w", l.name, err)
	}
	return n == 1, nil
}

// release gives up delivery on shutdown so the next process does not wait for
// the lease to run out.
func (l deliveryLease) release(parent context.Context) {
	// The worker's context is already cancelled here; keep its values only.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 2*time.Second)
	defer cancel()
	raw, cur, ok, err := l.load(ctx)
	if err != nil || !ok || cur.Holder != l.holder {
		return
	}
	_, _ = l.swap(ctx, raw, deliveryCursor{LastID: cur.LastID})
}

// storedRow is a stored audit row with the chain hash that identifies it.
type storedRow struct {
	Event
	hash string
}

const storedRowColumns = `id, ts, actor, method, path, target, status, ip, reason, source, hash`

// pendingRows returns up to limit rows past the position, in id order.
func pendingRows(ctx context.Context, store *db.Store, after int64, limit int) ([]storedRow, error) {
	return readEvents(ctx, store,
		`SELECT `+storedRowColumns+` FROM audit_events WHERE id > ? ORDER BY id LIMIT ?`, after, limit)
}

// readEvents runs a query that selects storedRowColumns.
func readEvents(ctx context.Context, store *db.Store, query string, args ...any) ([]storedRow, error) {
	rows, err := store.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("read undelivered audit events: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []storedRow
	for rows.Next() {
		var e storedRow
		var target, ip, reason, source, hash sql.NullString
		if err := rows.Scan(&e.ID, &e.TS, &e.Actor, &e.Method, &e.Path, &target, &e.Status, &ip, &reason, &source, &hash); err != nil {
			return nil, fmt.Errorf("scan undelivered audit event: %w", err)
		}
		e.Target, e.IP, e.Reason, e.Source, e.hash = target.String, ip.String, reason.String, source.String, hash.String
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read undelivered audit events: %w", err)
	}
	return out, nil
}
