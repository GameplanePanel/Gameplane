package access

import (
	"slices"
	"testing"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func TestProjectionOperationsFollowEntireCatalog(t *testing.T) {
	resourceReads := map[string]string{
		"server.view":    "GET /servers/{name}",
		"backups.view":   "GET /backups/{name}",
		"restores.view":  "GET /restores/{name}",
		"schedules.view": "GET /schedules/{name}",
	}
	for _, action := range sa.Catalog() {
		op := Projection(action.ID)
		if !slices.Contains(action.Operations, op) {
			t.Fatalf("%s projected an unknown route: %+v", action.ID, op)
		}
		want := action.Operations[0]
		if name := resourceReads[action.ID]; name != "" {
			want = sa.Operation{Transport: "HTTP", Name: name}
		}
		action.Operations[0] = sa.Operation{}
		if op != want || Projection(action.ID) != want || projections[action.ID].selected != (action.SelectorKind != sa.NoSelector) {
			t.Errorf("%s projected %v, want %v with selector kind %q", action.ID, op, want, action.SelectorKind)
		}
	}
	if Projection("servers.unknown") != (sa.Operation{}) {
		t.Error("unknown action projected a usable operation")
	}
}

func TestProjectionStillChecksCredentialAndFieldBlock(t *testing.T) {
	s := Snapshot{Target: target("arena"), UserID: 8, enabled: true, PrimaryAdmin: true}
	r := field("settings.networking.edit", "tunnel.provider")
	g := supported()
	if d := s.Decide(r, g); d.Status != Permitted {
		t.Fatalf("expected edit with its required view: %+v", d)
	}
	g.Credential = func(req Request) bool { return req.Action != "server.view" }
	if d := s.Decide(r, g); d.Status != Denied || !slices.Contains(d.Missing, "server.view") {
		t.Fatalf("a prior decision outlived the credential: %+v", d)
	}
	s.blocks = []block{{id: "hold", action: "settings.networking.view", selectors: []sa.Selector{r.Selector}}}
	if d := s.Decide(r, supported()); d.Status != Denied || !slices.Contains(d.Missing, "settings.networking.view") {
		t.Fatalf("blocked prerequisite field allowed an edit: %+v", d)
	}
	other := field(r.Action, "hostname")
	if d := s.Decide(other, supported()); d.Status != Permitted {
		t.Fatalf("the Block spread to a different field: %+v", d)
	}
}
