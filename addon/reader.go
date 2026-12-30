package addon

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// DefaultDir is where the main chart mounts the presence records: one folder
// per add-on, named after it, with one file per key. Each folder is an
// optional ConfigMap volume, so the reader needs no access to Kubernetes and
// a record that appears, changes or disappears shows up when the kubelet
// syncs the volume (within about 90 seconds).
const DefaultDir = "/etc/gameplane/addons"

// DefaultInterval is how often a Reader looks at the mounted records.
const DefaultInterval = 30 * time.Second

// maxValueBytes bounds one value of a record. A ConfigMap holds at most
// 1 MiB in total; no key of a presence record comes near this.
const maxValueBytes = 4096

// Status is what a reader knows about one add-on.
type Status struct {
	Name Name
	// Installed is true while the add-on's record is mounted.
	Installed bool
	// State compares the add-on's version with the reader's own. It is
	// StateUnreadable for a record this build cannot decode, and empty when
	// the add-on is not installed.
	State VersionState
	// Record is the decoded record; it is the zero value unless State is ok,
	// behind or ahead.
	Record Record
}

// Usable reports whether the add-on is installed and its record was decoded.
// A feature that depends on an add-on is on exactly when this is true: an
// add-on at another version still runs.
func (s Status) Usable() bool {
	return s.Installed && s.State != StateUnreadable
}

// Reader keeps the state of a set of add-ons from their mounted records.
// A read that fails keeps the last known state: it never turns a feature off.
type Reader struct {
	dir      string
	version  string
	names    []Name
	interval time.Duration
	logger   *slog.Logger

	mu     sync.RWMutex
	states map[Name]Status
	subs   []chan struct{}
}

// NewReader returns a reader of the given add-ons below dir. ownVersion is
// the version of the part that reads; names defaults to all seven.
func NewReader(dir, ownVersion string, logger *slog.Logger, names ...Name) *Reader {
	if dir == "" {
		dir = DefaultDir
	}
	if len(names) == 0 {
		names = Names()
	}
	if logger == nil {
		logger = slog.Default()
	}
	r := &Reader{
		dir: dir, version: ownVersion, names: names, interval: DefaultInterval, logger: logger,
		states: make(map[Name]Status, len(names)),
	}
	for _, n := range names {
		r.states[n] = Status{Name: n}
	}
	return r
}

// SetInterval changes how often Run looks at the records. Call it before Run.
func (r *Reader) SetInterval(d time.Duration) {
	if d > 0 {
		r.interval = d
	}
}

// Run reads the records now and then at every interval until ctx ends.
func (r *Reader) Run(ctx context.Context) {
	r.Refresh()
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.Refresh()
		}
	}
}

// Refresh reads every record once and reports whether anything changed.
func (r *Reader) Refresh() bool {
	next := make(map[Name]Status, len(r.names))
	for _, n := range r.names {
		status, err := r.read(n)
		if err != nil {
			r.logger.Warn("add-on record not read, keeping the last known state", "addon", string(n), "err", err)
			continue
		}
		next[n] = status
	}

	r.mu.Lock()
	changed := false
	for n, status := range next {
		if !sameStatus(r.states[n], status) {
			r.logger.Info("add-on state changed", "addon", string(n), "installed", status.Installed, "state", string(status.State), "version", status.Record.Version)
			r.states[n] = status
			changed = true
		}
	}
	subs := append([]chan struct{}(nil), r.subs...)
	r.mu.Unlock()

	if changed {
		for _, ch := range subs {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	}
	return changed
}

// Get returns the state of one add-on. An add-on the reader does not follow
// is reported as not installed.
func (r *Reader) Get(n Name) Status {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if status, ok := r.states[n]; ok {
		return status
	}
	return Status{Name: n}
}

// Snapshot returns the state of every add-on the reader follows, in the
// order of Names.
func (r *Reader) Snapshot() []Status {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Status, 0, len(r.names))
	for _, n := range r.names {
		out = append(out, r.states[n])
	}
	return out
}

// Subscribe returns a channel that receives a value after a Refresh that
// changed something. Changes that happen while the receiver is busy are
// merged into one value.
func (r *Reader) Subscribe() <-chan struct{} {
	ch := make(chan struct{}, 1)
	r.mu.Lock()
	r.subs = append(r.subs, ch)
	r.mu.Unlock()
	return ch
}

// read returns the state of one add-on from its folder. A missing or empty
// folder means the add-on is not installed; an error means the folder could
// not be read and says nothing about the add-on.
func (r *Reader) read(n Name) (Status, error) {
	folder := filepath.Join(r.dir, string(n))
	data, err := settled(func() (map[string]string, error) { return readKeys(folder, Keys(n)) })
	if err != nil {
		return Status{}, err
	}
	if len(data) == 0 {
		return Status{Name: n}, nil
	}
	record, err := Decode(n, data)
	if err != nil {
		// The record is there, but not in a form this build reads.
		r.logger.Debug("add-on record not decoded", "addon", string(n), "err", err)
		return Status{Name: n, Installed: true, State: StateUnreadable}, nil
	}
	state := State(record.Version, r.version)
	if state == StateUnreadable {
		return Status{Name: n, Installed: true, State: StateUnreadable}, nil
	}
	return Status{Name: n, Installed: true, State: state, Record: record}, nil
}

// settleReads bounds how often settled reads a record that keeps changing.
const settleReads = 5

// settled calls read until two reads in a row agree. The kubelet replaces a
// mounted record in one step, but its keys are read one after the other, so a
// single read can mix the keys of two versions, or miss some of them. A record
// that never settles is an error: it says nothing about the add-on.
func settled(read func() (map[string]string, error)) (map[string]string, error) {
	last, err := read()
	if err != nil {
		return nil, err
	}
	for range settleReads - 1 {
		next, err := read()
		if err != nil {
			return nil, err
		}
		if maps.Equal(last, next) {
			return next, nil
		}
		last = next
	}
	return nil, fmt.Errorf("record still changing after %d reads", settleReads)
}

// readKeys reads the keys of a mounted record that exist.
func readKeys(folder string, keys []string) (map[string]string, error) {
	data := make(map[string]string, len(keys))
	for _, key := range keys {
		value, err := readValue(folder, key)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		data[key] = value
	}
	return data, nil
}

// readValue reads one key of a mounted record. The folder is opened as a
// file system of its own, so a key can never name a file outside it.
func readValue(folder, key string) (string, error) {
	raw, err := fs.ReadFile(os.DirFS(folder), key)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", key, err)
	}
	if len(raw) > maxValueBytes {
		return "", fmt.Errorf("value of %s is longer than %d bytes", key, maxValueBytes)
	}
	return strings.TrimRight(string(raw), "\n"), nil
}

func sameStatus(a, b Status) bool {
	return a.Name == b.Name && a.Installed == b.Installed && a.State == b.State &&
		a.Record.Name == b.Record.Name && a.Record.Version == b.Record.Version &&
		samePart(a.Record.SFTP, b.Record.SFTP) && samePart(a.Record.Bridge, b.Record.Bridge) &&
		samePart(a.Record.Telemetry, b.Record.Telemetry) && samePart(a.Record.Diagnostics, b.Record.Diagnostics)
}

func samePart[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
