package access

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestScopedMetricPreviewMatchesDispatchAndHidesUnavailableDefinitions(t *testing.T) {
	ctx := auth.WithUser(t.Context(), &auth.User{ID: 1})
	readout := func(id, cmd string) map[string]any {
		return map[string]any{"id": id, "displayName": id + " label", "command": cmd, "regex": "(?P<value>[0-9]+)"}
	}
	rows := []any{
		readout("seed", "seed"),
		readout("held", "difficulty"),
		readout("alias", "stats; #kick Alex"),
		readout("setter", "difficulty hard"),
		readout("names", "list"),
		map[string]any{"id": "count", "command": "list", "regex": `There are (?P<value>\d+) of a max`},
		readout("duplicate", "seed"),
		readout("duplicate", "difficulty"),
		map[string]any{"id": "invalid", "command": "difficulty", "regex": "(?P<value>["},
		map[string]any{"id": "malformed", "command": "difficulty", "regex": "(?P<value>.)", "raw": "private"},
	}
	srv := Server{Target: target("game"), image: "image", dataRoot: "/data",
		Object: &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"templateRef": map[string]any{"name": "installed"}}}},
		templateSpec: map[string]any{"game": "minecraft-java", "rcon": map[string]any{"protocol": "source"},
			"capabilities": map[string]any{"status": map[string]any{"metrics": rows}}}}
	srv.Target.Template = "origin"
	snap := Snapshot{enabled: true, PrimaryAdmin: true, UserID: 1, Target: srv.Target}
	held := srv.Request("metrics.view", sa.Selector{Field: "held"}, Projection("metrics.view"))
	snap.blocks = []block{{id: "hold", action: "metrics.view", selectors: []sa.Selector{held.Selector}}, {id: "count", action: "players.count"}}
	gates := srv.Gates(ctx)
	for id, want := range map[string]string{
		"seed": Permitted, "held": Denied, "count": Denied,
		"alias": Unavailable, "setter": Unavailable, "names": Unavailable, "duplicate": Unavailable,
		"invalid": Unavailable, "malformed": Unavailable, "missing": Unavailable,
	} {
		r := srv.Request("metrics.view", sa.Selector{Field: id}, Projection("metrics.view"))
		d := Preview(snap, snap, []Request{r}, gates)[0]
		if d.After.Status != want || snap.Decide(r, gates).Status != want {
			t.Fatalf("%s status %s, want %s", id, d.After.Status, want)
		}
	}
	display := srv.DisplayTemplate(ctx, snap)
	metrics, _, err := unstructured.NestedSlice(display, "spec", "capabilities", "status", "metrics")
	raw, encodeErr := json.Marshal(metrics)
	if err != nil || encodeErr != nil || len(metrics) != 1 || !strings.Contains(string(raw), `"id":"seed"`) || strings.Contains(string(raw), "command") || strings.Contains(string(raw), "regex") {
		t.Fatalf("unexpected metric projection %s: %v %v", raw, err, encodeErr)
	}
}
