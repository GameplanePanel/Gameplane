package telemetry

import (
	"context"
	"testing"
	"time"
)

const (
	followNamespace = "gameplane-system"
	receiverURL     = "https://gameplane-telemetry-receiver.gameplane-system.svc:8443/ingest"
)

var followDefault = Destination{Kind: KindDefault, URL: "https://telemetry.example.org/ingest", Host: "telemetry.example.org"}

func TestFollow_RecordWinsOnlyOverTheDefault(t *testing.T) {
	bundled := Destination{Kind: KindBundled, URL: receiverURL, Host: "gameplane-telemetry-receiver.gameplane-system.svc:8443"}
	custom := Destination{Kind: KindCustom, URL: "https://collector.example/in", Host: "collector.example"}
	cases := []struct {
		name   string
		base   Destination
		record string
		want   Destination
	}{
		{name: "no add-on keeps the default", base: followDefault, want: followDefault},
		{name: "the add-on replaces the default", base: followDefault, record: receiverURL, want: bundled},
		{name: "the record is trimmed", base: followDefault, record: " " + receiverURL + "\n", want: bundled},
		{name: "the add-on gives a destination where there was none", base: Destination{Kind: KindNone}, record: receiverURL, want: bundled},
		{name: "an endpoint set by the operator wins", base: custom, record: receiverURL, want: custom},
		{name: "disabled stays disabled", base: Destination{Kind: KindDisabled}, record: receiverURL, want: Destination{Kind: KindDisabled}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Follow(tc.base, followNamespace, func() string { return tc.record })()
			if got != tc.want {
				t.Fatalf("destination = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// The record is a ConfigMap anyone with write access to the namespace can
// edit: only the receiver's own Service may be named, and only over https.
// Reports wait then: the project default is no stand-in for a receiver that
// the admin installed.
func TestFollow_SendsNothingForARecordThatIsNotTheReceiverService(t *testing.T) {
	for _, record := range []string{
		"http://collector.lan:9000/ingest",
		"https://collector.example/ingest",
		"https://gameplane-telemetry-receiver.other-namespace.svc:8443/ingest",
		"https://gameplane-telemetry-receiver.gameplane-system.svc.evil.example:8443/ingest",
		"https://user:secret@gameplane-telemetry-receiver.gameplane-system.svc:8443/ingest",
		"https://gameplane-api.gameplane-system.svc:8443/ingest",
		"http://gameplane-telemetry-receiver.gameplane-system.svc:8080/ingest",
		"://bad",
		"unreadable",
	} {
		if got := Follow(followDefault, followNamespace, func() string { return record })(); got != (Destination{Kind: KindNone}) {
			t.Errorf("record %q: destination = %+v, want none", record, got)
		}
	}
	// Without a namespace of its own the API cannot tell which Service is its receiver.
	if got := Follow(followDefault, "", func() string { return receiverURL })(); got != (Destination{Kind: KindNone}) {
		t.Errorf("empty namespace: destination = %+v, want none", got)
	}
}

func TestFollow_AsksOnEveryCall(t *testing.T) {
	record := ""
	current := Follow(followDefault, followNamespace, func() string { return record })
	if got := current(); got.Kind != KindDefault {
		t.Fatalf("before the add-on: kind = %s, want default", got.Kind)
	}
	record = receiverURL
	if got := current(); got.Kind != KindBundled || got.URL != receiverURL {
		t.Fatalf("add-on installed: destination = %+v, want the receiver", got)
	}
	record = ""
	if got := current(); got != followDefault {
		t.Fatalf("add-on removed: destination = %+v, want the default again", got)
	}
}

// followReporter is testReporter with a destination that can change.
func followReporter(t *testing.T, clk *fakeClock, current func() Destination) *Reporter {
	t.Helper()
	return New(Config{
		Current:  current,
		Interval: 24 * time.Hour,
		Deps:     Deps{Kube: telKube(), Store: telStore(t, true), Version: "v1.2.3"},
		Now:      clk.Now,
		Rand:     func(int64) int64 { return 0 },
	})
}

func TestReporter_NextReportGoesToTheDestinationInEffect(t *testing.T) {
	first, gotFirst := newSink(t)
	second, gotSecond := newSink(t)
	clk := newFakeClock()
	dest := Destination{Kind: KindCustom, URL: first.URL, Host: "first"}
	r := followReporter(t, clk, func() Destination { return dest })

	if err := sendNow(t, r); err != nil {
		t.Fatalf("first report: %v", err)
	}
	if gotFirst.count() != 1 || gotSecond.count() != 0 {
		t.Fatalf("posts = %d and %d, want 1 and 0", gotFirst.count(), gotSecond.count())
	}

	// The receiver add-on appears: no restart, and the schedule is kept.
	dest = Destination{Kind: KindBundled, URL: second.URL, Host: "second"}
	if err := r.Tick(t.Context()); err != nil {
		t.Fatalf("tick before the next slot: %v", err)
	}
	if gotSecond.count() != 0 {
		t.Fatal("a changed destination must not send before the next slot is due")
	}
	clk.Advance(25 * time.Hour)
	if err := r.Tick(t.Context()); err != nil {
		t.Fatalf("second report: %v", err)
	}
	if gotFirst.count() != 1 || gotSecond.count() != 1 {
		t.Fatalf("posts = %d and %d, want 1 and 1", gotFirst.count(), gotSecond.count())
	}

	// The add-on goes away: the report after that is back at the first one.
	dest = Destination{Kind: KindCustom, URL: first.URL, Host: "first"}
	clk.Advance(25 * time.Hour)
	if err := r.Tick(t.Context()); err != nil {
		t.Fatalf("third report: %v", err)
	}
	if gotFirst.count() != 2 || gotSecond.count() != 1 {
		t.Fatalf("posts = %d and %d, want 2 and 1", gotFirst.count(), gotSecond.count())
	}
}

func TestReporter_RunWaitsForADestinationThatCanAppear(t *testing.T) {
	r := followReporter(t, newFakeClock(), func() Destination { return Destination{Kind: KindNone} })
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		r.Run(ctx)
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("Run returned although a destination may still appear")
	case <-time.After(100 * time.Millisecond):
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after its context was cancelled")
	}

	// Disabled is the operator's hard off: nothing can turn it back on.
	off := followReporter(t, newFakeClock(), func() Destination { return Destination{Kind: KindDisabled} })
	off.Run(t.Context())
}
