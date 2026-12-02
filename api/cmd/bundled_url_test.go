package main

import "testing"

// A GAMEPLANE_*_BUNDLED marker exempts only the chart's own in-cluster
// Service in the API's namespace, so it is never a plain-http opt-in for
// another receiver.
func TestBundledServiceURL(t *testing.T) {
	const svc, ns = "gameplane-audit-syslog-bridge", "gameplane-system"
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{"http://gameplane-audit-syslog-bridge.gameplane-system.svc:8514/", true},
		{" http://gameplane-audit-syslog-bridge.gameplane-system.svc:8514/ ", true},
		{"http://siem.example.com/audit", false},
		{"http://gameplane-audit-syslog-bridge.other-ns.svc:8514/", false},
		{"http://gameplane-audit-syslog-bridge.gameplane-system.svc.evil.example/", false},
		{"http://user:pass@gameplane-audit-syslog-bridge.gameplane-system.svc:8514/", false},
		{"https://gameplane-audit-syslog-bridge.gameplane-system.svc:8514/", false},
		{"://bad", false},
	} {
		if got := bundledServiceURL(tc.raw, svc, ns); got != tc.want {
			t.Errorf("bundledServiceURL(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
	if bundledServiceURL("http://gameplane-audit-syslog-bridge..svc/", svc, "") {
		t.Error("an empty namespace must never match")
	}
}
