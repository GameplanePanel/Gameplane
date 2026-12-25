//go:build envtest

package handlers

import (
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/telemetry"
)

// The notice names the destination in effect when it is asked for, so a
// telemetry receiver add-on installed or removed while the API runs shows
// without a restart (spec 058).
func TestTelemetryNotice_DestinationFollowsTheAddon(t *testing.T) {
	base := telemetry.Destination{Kind: telemetry.KindDefault, URL: "https://telemetry.example.org/ingest", Host: "telemetry.example.org"}
	dest := base
	r, _ := newTelemetryRouterFor(t, TelemetrySettings{
		Dest: base, Current: func() telemetry.Destination { return dest }, Interval: time.Hour,
	})
	want := func(step, kind, host string) {
		t.Helper()
		got, _ := getNotice(t, r, telemetryAdmin(1))["destination"].(map[string]any)
		if got["kind"] != kind || got["host"] != host {
			t.Fatalf("%s: destination = %v, want kind %s host %s", step, got, kind, host)
		}
	}
	want("before the add-on", telemetry.KindDefault, "telemetry.example.org")
	dest = telemetryBundledDest
	want("add-on installed", telemetry.KindBundled, "receiver.test:8080")
	dest = base
	want("add-on removed", telemetry.KindDefault, "telemetry.example.org")
}
