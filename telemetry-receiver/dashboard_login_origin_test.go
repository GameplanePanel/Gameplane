package main

import (
	"net/http"
	"testing"
)

// A login form posted from another site is refused before it is counted, so
// it cannot spend the attempts of the visitor's address and lock them out.
func TestDashboardCrossOriginLoginDoesNotSpendAttempts(t *testing.T) {
	s, h := newDash(t, config{})
	const remote = "192.0.2.1:1000"
	for i := range 20 {
		rec := doDash(t, h, dashReq{
			method: http.MethodPost, path: "/login", remote: remote,
			header: map[string]string{"Origin": "https://attacker.example"}, body: loginForm("wrong"),
		})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("cross-origin attempt %d: status = %d, want 403", i+1, rec.Code)
		}
	}
	right := doDash(t, h, dashReq{method: http.MethodPost, path: "/login", header: sameOriginHeader(), body: loginForm(dashToken), remote: remote})
	if right.Code != http.StatusSeeOther {
		t.Fatalf("same-origin login after cross-origin posts: %d, want 303", right.Code)
	}
	if got := counterValue(t, s, "gameplane_telemetry_rate_limited_total", "route", "login"); got != 0 {
		t.Fatalf("rate_limited_total{route=login} = %v, want 0", got)
	}
}
