package addon

import (
	"errors"
	"slices"
	"testing"
)

func TestNames(t *testing.T) {
	want := []Name{"dns", "sftp", "mcp-server", "audit-syslog-bridge", "telemetry-receiver", "monitoring", "node-diagnostics"}
	if got := Names(); !slices.Equal(got, want) {
		t.Fatalf("Names() = %v, want %v", got, want)
	}
	for _, n := range want {
		if !Known(n) {
			t.Errorf("Known(%q) = false", n)
		}
		if got, want := RecordName(n), "gameplane-addon-"+string(n); got != want {
			t.Errorf("RecordName(%q) = %q, want %q", n, got, want)
		}
		if got, want := ChartName(n), "gameplane-"+string(n); got != want {
			t.Errorf("ChartName(%q) = %q, want %q", n, got, want)
		}
	}
	for _, n := range []Name{"", "DNS", "gateway", "gameplane-dns"} {
		if Known(n) {
			t.Errorf("Known(%q) = true", n)
		}
	}
}

func TestNamesReturnsACopy(t *testing.T) {
	got := Names()
	got[0] = "changed"
	if Names()[0] != DNS {
		t.Fatal("changing the result of Names changed the list")
	}
}

func TestKeys(t *testing.T) {
	cases := map[Name][]string{
		DNS:               {"version", "schema"},
		MCPServer:         {"version", "schema"},
		Monitoring:        {"version", "schema"},
		SFTP:              {"version", "schema", "publicAddress", "port", "hostKeySecret", "serviceTokenSecret", "local", "nodePortService"},
		AuditSyslogBridge: {"version", "schema", "webhookURL"},
		TelemetryReceiver: {"version", "schema", "ingestURL"},
		NodeDiagnostics:   {"version", "schema", "namespace", "storageClass"},
	}
	if len(cases) != len(Names()) {
		t.Fatalf("test covers %d add-ons, package has %d", len(cases), len(Names()))
	}
	for n, want := range cases {
		if got := Keys(n); !slices.Equal(got, want) {
			t.Errorf("Keys(%q) = %v, want %v", n, got, want)
		}
	}
}

func TestDecode(t *testing.T) {
	base := func(extra map[string]string) map[string]string {
		data := map[string]string{"version": "0.7.0", "schema": "1"}
		for k, v := range extra {
			data[k] = v
		}
		return data
	}

	for _, n := range []Name{DNS, MCPServer, Monitoring} {
		rec, err := Decode(n, base(nil))
		if err != nil {
			t.Fatalf("Decode(%q): %v", n, err)
		}
		if rec.Name != n || rec.Version != "0.7.0" {
			t.Errorf("Decode(%q) = %+v", n, rec)
		}
		if rec.SFTP != nil || rec.Bridge != nil || rec.Telemetry != nil || rec.Diagnostics != nil {
			t.Errorf("Decode(%q) set a part that belongs to another add-on: %+v", n, rec)
		}
	}

	rec, err := Decode(SFTP, base(map[string]string{
		"publicAddress": "sftp.example.org", "port": "2222", "hostKeySecret": "gameplane-sftp-host-key",
		"serviceTokenSecret": "gameplane-sftp-service-token", "local": "true", "nodePortService": "gameplane-sftp",
	}))
	if err != nil {
		t.Fatalf("Decode(sftp): %v", err)
	}
	if got, want := *rec.SFTP, (SFTPRecord{PublicAddress: "sftp.example.org", Port: 2222, HostKeySecret: "gameplane-sftp-host-key", ServiceTokenSecret: "gameplane-sftp-service-token", Local: true, NodePortService: "gameplane-sftp"}); got != want {
		t.Errorf("sftp record = %+v, want %+v", got, want)
	}

	rec, err = Decode(SFTP, base(map[string]string{"local": "false"}))
	if err != nil {
		t.Fatalf("Decode(sftp without port): %v", err)
	}
	if rec.SFTP.Port != 0 || rec.SFTP.Local {
		t.Errorf("sftp record without port = %+v", *rec.SFTP)
	}

	rec, err = Decode(AuditSyslogBridge, base(map[string]string{"webhookURL": "http://gameplane-audit-syslog-bridge:8080/"}))
	if err != nil {
		t.Fatalf("Decode(bridge): %v", err)
	}
	if rec.Bridge.WebhookURL != "http://gameplane-audit-syslog-bridge:8080/" {
		t.Errorf("bridge record = %+v", *rec.Bridge)
	}

	rec, err = Decode(TelemetryReceiver, base(map[string]string{"ingestURL": "http://gameplane-telemetry-receiver:8080/v1/report"}))
	if err != nil {
		t.Fatalf("Decode(telemetry): %v", err)
	}
	if rec.Telemetry.IngestURL != "http://gameplane-telemetry-receiver:8080/v1/report" {
		t.Errorf("telemetry record = %+v", *rec.Telemetry)
	}

	rec, err = Decode(NodeDiagnostics, base(map[string]string{"namespace": "gameplane-diagnostics", "storageClass": "fast"}))
	if err != nil {
		t.Fatalf("Decode(diagnostics): %v", err)
	}
	if got, want := *rec.Diagnostics, (DiagnosticsRecord{Namespace: "gameplane-diagnostics", StorageClass: "fast"}); got != want {
		t.Errorf("diagnostics record = %+v, want %+v", got, want)
	}
}

func TestDecodeTrimsVersion(t *testing.T) {
	rec, err := Decode(DNS, map[string]string{"version": " 0.7.0\n", "schema": "1"})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Version != "0.7.0" {
		t.Errorf("Version = %q", rec.Version)
	}
}

func TestDecodeErrors(t *testing.T) {
	cases := []struct {
		name string
		n    Name
		data map[string]string
		want error
	}{
		{"unknown name", "gateway", map[string]string{"version": "0.7.0", "schema": "1"}, ErrUnknownName},
		{"empty data", DNS, map[string]string{}, ErrUnknownSchema},
		{"nil data", DNS, nil, ErrUnknownSchema},
		{"newer schema", DNS, map[string]string{"version": "0.9.0", "schema": "2"}, ErrUnknownSchema},
		{"no version", SFTP, map[string]string{"schema": "1"}, ErrNoVersion},
		{"blank version", SFTP, map[string]string{"schema": "1", "version": "  "}, ErrNoVersion},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec, err := Decode(c.n, c.data)
			if !errors.Is(err, c.want) {
				t.Fatalf("Decode error = %v, want %v", err, c.want)
			}
			if rec != (Record{}) {
				t.Errorf("Decode returned %+v with an error", rec)
			}
		})
	}
}

func TestDecodeRejectsBadPort(t *testing.T) {
	for _, port := range []string{"ssh", "0", "-1", "65536", "22.5"} {
		_, err := Decode(SFTP, map[string]string{"version": "0.7.0", "schema": "1", "port": port})
		if err == nil {
			t.Errorf("Decode accepted port %q", port)
		}
	}
}

func TestState(t *testing.T) {
	cases := []struct {
		record, own string
		want        VersionState
	}{
		{"0.7.0", "0.7.0", StateOK},
		{"v0.7.0", "0.7.0", StateOK},
		{"0.7.0", " v0.7.0 ", StateOK},
		{"0.7.0+build.5", "0.7.0", StateOK},
		{"0.6.4", "0.7.0", StateBehind},
		{"0.7.0", "0.7.1", StateBehind},
		{"0.7.9", "0.7.10", StateBehind},
		{"0.8.0", "0.7.3", StateAhead},
		{"1.0.0", "0.9.9", StateAhead},
		{"0.7.0-beta.2", "0.7.0", StateBehind},
		{"0.7.0", "0.7.0-beta.2", StateAhead},
		{"0.7.0-beta.1", "0.7.0-beta.2", StateBehind},
		{"0.7.0-beta.10", "0.7.0-beta.2", StateAhead},
		{"0.7.0-beta", "0.7.0-beta.1", StateBehind},
		{"0.7.0-beta.1", "0.7.0-beta", StateAhead},
		{"0.7.0-alpha.1", "0.7.0-beta.1", StateBehind},
		{"0.7.0-rc.1", "0.7.0-beta.1", StateAhead},
		{"0.7.0-1", "0.7.0-beta", StateBehind},
		{"0.7.0-beta", "0.7.0-1", StateAhead},
		{"0.7.0-beta.1", "0.7.0-beta.1", StateOK},
		{"edge", "edge", StateOK},
		{"edge", "0.7.0", StateUnreadable},
		{"0.7.0", "edge", StateOK},
		{"0.7.0", "dev", StateOK},
		{"0.7", "dev", StateUnreadable},
		{"", "dev", StateUnreadable},
		{"", "", StateUnreadable},
		{"", "0.7.0", StateUnreadable},
		{"0.7", "0.7.0", StateUnreadable},
		{"0.7.x", "0.7.0", StateUnreadable},
		{"0.-7.0", "0.7.0", StateUnreadable},
		{"0.7.0-", "0.7.0", StateUnreadable},
		{"0.7.0-beta..1", "0.7.0", StateUnreadable},
	}
	for _, c := range cases {
		if got := State(c.record, c.own); got != c.want {
			t.Errorf("State(%q, %q) = %q, want %q", c.record, c.own, got, c.want)
		}
	}
}
