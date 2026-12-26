package addon

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// mount puts a record in place the way a ConfigMap volume does: one file per
// key, and the whole folder at once, so a reader never sees half a record.
func mount(t *testing.T, dir string, n Name, data map[string]string) {
	t.Helper()
	staged := filepath.Join(t.TempDir(), string(n))
	if err := os.Mkdir(staged, 0o750); err != nil {
		t.Fatal(err)
	}
	for key, value := range data {
		if err := os.WriteFile(filepath.Join(staged, key), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	folder := filepath.Join(dir, string(n))
	if err := os.RemoveAll(folder); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(staged, folder); err != nil {
		t.Fatal(err)
	}
}

func TestReaderStartsWithNothingInstalled(t *testing.T) {
	r := NewReader(t.TempDir(), "0.7.0", quiet())
	if r.Refresh() {
		t.Error("Refresh reported a change on an empty folder")
	}
	snapshot := r.Snapshot()
	if len(snapshot) != len(Names()) {
		t.Fatalf("Snapshot has %d entries, want %d", len(snapshot), len(Names()))
	}
	for i, status := range snapshot {
		if status.Name != Names()[i] || status.Installed || status.State != "" || status.Usable() {
			t.Errorf("entry %d = %+v", i, status)
		}
	}
}

func TestReaderFollowsARecord(t *testing.T) {
	dir := t.TempDir()
	r := NewReader(dir, "0.7.0", quiet())
	changes := r.Subscribe()

	// An empty folder is what an optional volume shows before the add-on is installed.
	mount(t, dir, SFTP, nil)
	if r.Refresh() {
		t.Fatal("an empty folder counted as a change")
	}

	mount(t, dir, SFTP, map[string]string{"version": "0.7.0\n", "schema": "1", "port": "2222", "publicAddress": "sftp.example.org", "local": "true"})
	if !r.Refresh() {
		t.Fatal("the new record was not noticed")
	}
	select {
	case <-changes:
	default:
		t.Fatal("no value on the subscription after a change")
	}
	got := r.Get(SFTP)
	if !got.Installed || got.State != StateOK || !got.Usable() || got.Record.SFTP == nil {
		t.Fatalf("after install: %+v", got)
	}
	if want := (SFTPRecord{PublicAddress: "sftp.example.org", Port: 2222, Local: true}); *got.Record.SFTP != want {
		t.Errorf("sftp part = %+v, want %+v", *got.Record.SFTP, want)
	}
	if r.Get(DNS).Installed {
		t.Error("dns reported as installed")
	}

	if r.Refresh() {
		t.Error("an unchanged record counted as a change")
	}
	select {
	case <-changes:
		t.Error("a value on the subscription without a change")
	default:
	}

	mount(t, dir, SFTP, map[string]string{"version": "0.7.0", "schema": "1", "port": "2022", "local": "true"})
	if !r.Refresh() || r.Get(SFTP).Record.SFTP.Port != 2022 {
		t.Fatalf("changed port not noticed: %+v", r.Get(SFTP))
	}

	mount(t, dir, SFTP, map[string]string{"version": "0.6.9", "schema": "1"})
	if !r.Refresh() || r.Get(SFTP).State != StateBehind || !r.Get(SFTP).Usable() {
		t.Fatalf("older add-on: %+v", r.Get(SFTP))
	}
	mount(t, dir, SFTP, map[string]string{"version": "0.8.0", "schema": "1"})
	if !r.Refresh() || r.Get(SFTP).State != StateAhead {
		t.Fatalf("newer add-on: %+v", r.Get(SFTP))
	}

	if err := os.RemoveAll(filepath.Join(dir, "sftp")); err != nil {
		t.Fatal(err)
	}
	if !r.Refresh() {
		t.Fatal("the removed record was not noticed")
	}
	if got := r.Get(SFTP); got.Installed || got.Usable() || got.Record.SFTP != nil {
		t.Errorf("after uninstall: %+v", got)
	}
}

func TestReaderUnreadableRecord(t *testing.T) {
	dir := t.TempDir()
	r := NewReader(dir, "0.7.0", quiet())
	cases := map[string]map[string]string{
		"newer schema":      {"version": "0.9.0", "schema": "2"},
		"no version":        {"schema": "1"},
		"version not known": {"version": "edge", "schema": "1"},
	}
	for name, data := range cases {
		mount(t, dir, DNS, data)
		r.Refresh()
		got := r.Get(DNS)
		if !got.Installed || got.State != StateUnreadable || got.Usable() || got.Record != (Record{}) {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestReaderKeepsStateOnAFailedRead(t *testing.T) {
	dir := t.TempDir()
	r := NewReader(dir, "0.7.0", quiet())
	mount(t, dir, AuditSyslogBridge, map[string]string{"version": "0.7.0", "schema": "1", "webhookURL": "http://bridge:8080/"})
	r.Refresh()

	// A key that is a folder cannot be read; that is not the same as absent.
	if err := os.Remove(filepath.Join(dir, "audit-syslog-bridge", "webhookURL")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "audit-syslog-bridge", "webhookURL"), 0o750); err != nil {
		t.Fatal(err)
	}
	if r.Refresh() {
		t.Error("a failed read counted as a change")
	}
	got := r.Get(AuditSyslogBridge)
	if !got.Usable() || got.Record.Bridge == nil || got.Record.Bridge.WebhookURL != "http://bridge:8080/" {
		t.Errorf("state after a failed read: %+v", got)
	}

	// A value far too long for a record is a failed read too.
	mount(t, dir, AuditSyslogBridge, map[string]string{"version": "0.7.0", "schema": "1", "webhookURL": strings.Repeat("a", maxValueBytes+1)})
	if r.Refresh() || r.Get(AuditSyslogBridge).Record.Bridge.WebhookURL != "http://bridge:8080/" {
		t.Errorf("state after an oversized value: %+v", r.Get(AuditSyslogBridge))
	}
}

func TestReaderFollowsOnlyItsNames(t *testing.T) {
	dir := t.TempDir()
	mount(t, dir, SFTP, map[string]string{"version": "0.7.0", "schema": "1"})
	mount(t, dir, DNS, map[string]string{"version": "0.7.0", "schema": "1"})
	mount(t, dir, NodeDiagnostics, map[string]string{"version": "0.7.0", "schema": "1", "namespace": "gameplane-diagnostics", "storageClass": "fast"})
	r := NewReader(dir, "0.7.0", nil, DNS, NodeDiagnostics)
	r.Refresh()
	if snapshot := r.Snapshot(); len(snapshot) != 2 || snapshot[0].Name != DNS || snapshot[1].Name != NodeDiagnostics {
		t.Fatalf("Snapshot = %+v", snapshot)
	}
	if !r.Get(DNS).Usable() {
		t.Error("dns not usable")
	}
	if got := r.Get(NodeDiagnostics).Record.Diagnostics; got == nil || *got != (DiagnosticsRecord{Namespace: "gameplane-diagnostics", StorageClass: "fast"}) {
		t.Errorf("diagnostics part = %+v", got)
	}
	if got := r.Get(SFTP); got.Installed || got.Name != SFTP {
		t.Errorf("an add-on the reader does not follow: %+v", got)
	}
}

func TestReaderEveryKind(t *testing.T) {
	dir := t.TempDir()
	mount(t, dir, TelemetryReceiver, map[string]string{"version": "0.7.0", "schema": "1", "ingestURL": "http://receiver:8080/v1/report"})
	mount(t, dir, Monitoring, map[string]string{"version": "0.7.0", "schema": "1"})
	mount(t, dir, MCPServer, map[string]string{"version": "0.7.0", "schema": "1"})
	r := NewReader(dir, "0.7.0", quiet())
	r.Refresh()
	if got := r.Get(TelemetryReceiver).Record.Telemetry; got == nil || got.IngestURL != "http://receiver:8080/v1/report" {
		t.Errorf("telemetry part = %+v", got)
	}
	mount(t, dir, TelemetryReceiver, map[string]string{"version": "0.7.0", "schema": "1", "ingestURL": "http://other:8080/v1/report"})
	if !r.Refresh() {
		t.Error("changed ingest URL not noticed")
	}
	for _, n := range []Name{Monitoring, MCPServer} {
		if !r.Get(n).Usable() {
			t.Errorf("%s not usable", n)
		}
	}
}

func TestReaderDefaults(t *testing.T) {
	r := NewReader("", "0.7.0", nil)
	if r.dir != DefaultDir || r.interval != DefaultInterval || len(r.names) != len(Names()) {
		t.Errorf("defaults: dir %q interval %v names %d", r.dir, r.interval, len(r.names))
	}
	r.SetInterval(0)
	if r.interval != DefaultInterval {
		t.Error("SetInterval accepted zero")
	}
	r.SetInterval(time.Second)
	if r.interval != time.Second {
		t.Error("SetInterval ignored a valid value")
	}
}

func TestReaderRun(t *testing.T) {
	dir := t.TempDir()
	r := NewReader(dir, "0.7.0", quiet(), DNS)
	r.SetInterval(5 * time.Millisecond)
	changes := r.Subscribe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()

	mount(t, dir, DNS, map[string]string{"version": "0.7.0", "schema": "1"})
	select {
	case <-changes:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not notice the record")
	}
	if !r.Get(DNS).Usable() {
		t.Error("dns not usable after Run noticed it")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not stop when its context ended")
	}
}

// A record that is replaced while its keys are read must not be taken for a
// broken one: the reader reads again until two reads agree.
func TestSettled(t *testing.T) {
	before := map[string]string{}
	torn := map[string]string{"schema": "1"}
	after := map[string]string{"version": "0.7.0", "schema": "1"}
	failed := errors.New("read failed")
	sequence := func(steps ...any) func() (map[string]string, error) {
		i := 0
		return func() (map[string]string, error) {
			step := steps[min(i, len(steps)-1)]
			i++
			if err, ok := step.(error); ok {
				return nil, err
			}
			return step.(map[string]string), nil
		}
	}
	for name, tc := range map[string]struct {
		read func() (map[string]string, error)
		want map[string]string
		err  error
	}{
		"steady":           {read: sequence(after), want: after},
		"absent":           {read: sequence(before), want: before},
		"appears mid-read": {read: sequence(torn, after), want: after},
		"goes mid-read":    {read: sequence(torn, before), want: before},
		"first read fails": {read: sequence(failed), err: failed},
		"later read fails": {read: sequence(torn, failed), err: failed},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := settled(tc.read)
			if !errors.Is(err, tc.err) || !maps.Equal(got, tc.want) {
				t.Errorf("settled = %v, %v; want %v, %v", got, err, tc.want, tc.err)
			}
		})
	}
	if _, err := settled(sequence(torn, after, torn, after, torn, after)); err == nil {
		t.Error("a record that never settles was accepted")
	}
}
