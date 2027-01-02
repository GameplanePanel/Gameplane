package main

import "testing"

// Only the add-on's own in-cluster Service in the API's namespace counts, and
// only over https.
func TestBundledServiceURL(t *testing.T) {
	const svc, ns = "gameplane-audit-syslog-bridge", "gameplane-system"
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{"https://gameplane-audit-syslog-bridge.gameplane-system.svc:8515/", true},
		{" https://gameplane-audit-syslog-bridge.gameplane-system.svc:8515/ ", true},
		{"https://siem.example.com/audit", false},
		{"https://gameplane-audit-syslog-bridge.other-ns.svc:8515/", false},
		{"https://gameplane-audit-syslog-bridge.gameplane-system.svc.evil.example/", false},
		{"https://user:pass@gameplane-audit-syslog-bridge.gameplane-system.svc:8515/", false},
		{"http://gameplane-audit-syslog-bridge.gameplane-system.svc:8514/", false},
		{"://bad", false},
	} {
		if got := bundledServiceURL(tc.raw, svc, ns); got != tc.want {
			t.Errorf("bundledServiceURL(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
	if bundledServiceURL("https://gameplane-audit-syslog-bridge..svc/", svc, "") {
		t.Error("an empty namespace must never match")
	}
}
