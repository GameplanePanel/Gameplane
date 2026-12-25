package handlers

import (
	"net/http"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func serverBodyWithProbes(name string, probes any) map[string]any {
	spec := map[string]any{"templateRef": map[string]any{"name": "minecraft"}}
	if probes != nil {
		spec["probes"] = probes
	}
	return map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameServer",
		"metadata":   map[string]any{"name": name, "namespace": "gameplane-games"},
		"spec":       spec,
	}
}

func execProbe(command string) map[string]any {
	return map[string]any{"exec": map[string]any{"command": []any{command}}}
}

func tcpProbe() map[string]any {
	return map[string]any{"tcpSocket": map[string]any{"port": int64(25565)}}
}

func templateWithProbes(probes map[string]any) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameTemplate",
		"metadata":   map[string]any{"name": "minecraft"},
		"spec":       map[string]any{"probes": probes},
	}}
}

// A user who is not an admin cannot make a probe run a command in the game
// container, on an existing server or on a new one.
func TestResources_Security_ProbeCommandsNeedAdmin(t *testing.T) {
	createOnly := userWithPerms(map[string]map[string]map[string]struct{}{
		scope.DefaultCluster: {"gameplane-games": {"servers:create": {}}},
	})
	for _, probe := range []string{"readiness", "liveness", "startup"} {
		t.Run(probe, func(t *testing.T) {
			r := mountResourcesRouter(fakeKubeClient(newServerObj("gameplane-games", "alpha")))
			evil := map[string]any{probe: execProbe("id")}

			rr := doWithUser(t, r, "PUT", "/servers/alpha", serverBodyWithProbes("alpha", evil), testOperatorUser())
			if rr.Code != http.StatusForbidden {
				t.Fatalf("operator PUT: got %d %s, want 403", rr.Code, rr.Body)
			}
			rr = doWithUser(t, r, "POST", "/servers/", serverBodyWithProbes("delta", evil), createOnly)
			if rr.Code != http.StatusForbidden {
				t.Fatalf("create-only POST: got %d %s, want 403", rr.Code, rr.Body)
			}
			rr = doWithUser(t, r, "PUT", "/servers/alpha", serverBodyWithProbes("alpha", evil), testAdminUser())
			if rr.Code != http.StatusOK {
				t.Fatalf("admin PUT: got %d %s, want 200", rr.Code, rr.Body)
			}
			rr = doWithUser(t, r, "POST", "/servers/", serverBodyWithProbes("delta", evil), testAdminUser())
			if rr.Code != http.StatusCreated {
				t.Fatalf("admin POST: got %d %s, want 201", rr.Code, rr.Body)
			}
		})
	}
}

// Probes that run no command stay open to every user who can edit a server.
func TestResources_Security_NetworkProbesStayOpen(t *testing.T) {
	r := mountResourcesRouter(fakeKubeClient(newServerObj("gameplane-games", "alpha")))
	body := serverBodyWithProbes("alpha", map[string]any{"readiness": tcpProbe()})
	rr := doWithUser(t, r, "PUT", "/servers/alpha", body, testOperatorUser())
	if rr.Code != http.StatusOK {
		t.Fatalf("operator PUT with a tcpSocket probe: got %d %s, want 200", rr.Code, rr.Body)
	}
}

// A clone copies the source's probes, so it is refused like a create.
func TestLifecycle_CloneWithProbeCommandNeedsAdmin(t *testing.T) {
	src := &unstructured.Unstructured{Object: serverBodyWithProbes("alpha", map[string]any{"readiness": execProbe("check")})}
	r := mountLifecycleRouter(fakeKubeClient(src))

	rr := doWithUser(t, r, "POST", "/servers/alpha:clone", map[string]any{"newName": "beta"}, testOperatorUser())
	if rr.Code != http.StatusForbidden {
		t.Fatalf("operator clone: got %d %s, want 403", rr.Code, rr.Body)
	}
	rr = doWithUser(t, r, "POST", "/servers/alpha:clone", map[string]any{"newName": "beta"}, testAdminUser())
	if rr.Code != http.StatusOK {
		t.Fatalf("admin clone: got %d %s, want 200", rr.Code, rr.Body)
	}
}

// The command an admin set stays when another user edits the server.
func TestProtectProbeCommands(t *testing.T) {
	slower := execProbe("check")
	slower["periodSeconds"] = int64(30)
	both := execProbe("check")
	both["tcpSocket"] = tcpProbe()["tcpSocket"]

	cases := []struct {
		name    string
		live    any
		desired any
		refused bool
		kept    bool // the result carries the admin's command
	}{
		{name: "unchanged", live: map[string]any{"startup": execProbe("check")}, desired: map[string]any{"startup": execProbe("check")}, kept: true},
		{name: "only the timing changed", live: map[string]any{"startup": execProbe("check")}, desired: map[string]any{"startup": slower}, kept: true},
		{name: "probes left out", live: map[string]any{"startup": execProbe("check")}, kept: true},
		{name: "one probe left out", live: map[string]any{"startup": execProbe("check")}, desired: map[string]any{"readiness": tcpProbe()}, kept: true},
		{name: "one probe null", live: map[string]any{"startup": execProbe("check")}, desired: map[string]any{"startup": nil}, kept: true},
		{name: "command changed", live: map[string]any{"startup": execProbe("check")}, desired: map[string]any{"startup": execProbe("id")}, refused: true},
		{name: "command replaced by a port", live: map[string]any{"startup": execProbe("check")}, desired: map[string]any{"startup": tcpProbe()}, refused: true},
		{name: "command moved to another probe", live: map[string]any{"startup": execProbe("check")}, desired: map[string]any{"liveness": execProbe("check")}, refused: true},
		{name: "port replaced by a command", live: map[string]any{"startup": tcpProbe()}, desired: map[string]any{"startup": execProbe("id")}, refused: true},
		{name: "command added next to a port", live: map[string]any{"startup": tcpProbe()}, desired: map[string]any{"startup": both}, refused: true},
		{name: "template command added", desired: map[string]any{"startup": execProbe("from-template")}},
		{name: "template command over a port", live: map[string]any{"startup": tcpProbe()}, desired: map[string]any{"startup": execProbe("from-template")}},
		{name: "template command reset", live: map[string]any{"startup": execProbe("from-template")}},
		{name: "template command changed", live: map[string]any{"startup": execProbe("from-template")}, desired: map[string]any{"startup": execProbe("id")}, refused: true},
		{name: "template command on another probe", desired: map[string]any{"liveness": execProbe("from-template")}, refused: true},
		{name: "template command over an admin's", live: map[string]any{"startup": execProbe("check")}, desired: map[string]any{"startup": execProbe("from-template")}, refused: true},
		{name: "network probe removed", live: map[string]any{"startup": tcpProbe()}},
		{name: "probes not an object", desired: "x", refused: true},
		{name: "probe not an object", desired: map[string]any{"startup": "x"}, refused: true},
		{name: "live probe unreadable", live: map[string]any{"startup": "x"}, refused: true},
	}
	k := fakeKubeClient(templateWithProbes(map[string]any{"startup": execProbe("from-template")}))
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			live := &unstructured.Unstructured{Object: serverBodyWithProbes("alpha", tc.live)}
			desired := &unstructured.Unstructured{Object: serverBodyWithProbes("alpha", tc.desired)}
			err := protectProbeCommands(t.Context(), k, desired, live)
			if (err != nil) != tc.refused {
				t.Fatalf("err = %v, want refused = %v", err, tc.refused)
			}
			if tc.refused {
				return
			}
			got, _, _ := unstructured.NestedStringSlice(desired.Object, "spec", "probes", "startup", "exec", "command")
			if (len(got) == 1 && got[0] == "check") != tc.kept {
				t.Fatalf("command = %v, want kept = %v", got, tc.kept)
			}
		})
	}
}

// An explicit null for the whole probes block is the same as leaving it out.
func TestProtectProbeCommandsNullProbes(t *testing.T) {
	k := fakeKubeClient()
	live := &unstructured.Unstructured{Object: serverBodyWithProbes("alpha", map[string]any{"startup": execProbe("check")})}
	desired := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"probes": nil}}}
	if err := protectProbeCommands(t.Context(), k, desired, live); err != nil {
		t.Fatalf("null probes refused: %v", err)
	}
	got, _, _ := unstructured.NestedStringSlice(desired.Object, "spec", "probes", "startup", "exec", "command")
	if len(got) != 1 || got[0] != "check" {
		t.Fatalf("null probes removed the live command: %v", got)
	}
}

// The dashboard copies the template's probe into the server when a user edits
// its timing, and drops it again on reset. Neither needs an admin.
func TestResources_Security_TemplateProbeTimingStaysOpen(t *testing.T) {
	tmpl := templateWithProbes(map[string]any{"startup": execProbe("mc-health")})
	r := mountResourcesRouter(fakeKubeClient(newServerObj("gameplane-games", "alpha"), tmpl))
	slower := execProbe("mc-health")
	slower["periodSeconds"] = int64(30)

	rr := doWithUser(t, r, "PUT", "/servers/alpha", serverBodyWithProbes("alpha", map[string]any{"startup": slower}), testOperatorUser())
	if rr.Code != http.StatusOK {
		t.Fatalf("operator PUT with the template's command: got %d %s, want 200", rr.Code, rr.Body)
	}
	rr = doWithUser(t, r, "PUT", "/servers/alpha", serverBodyWithProbes("alpha", nil), testOperatorUser())
	if rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), "mc-health") {
		t.Fatalf("operator reset to the template: got %d %s, want 200 without the override", rr.Code, rr.Body)
	}
}

// A changed command is not accepted when the template cannot be read.
func TestResources_Security_ProbeCommandTemplateUnavailable(t *testing.T) {
	live := newServerObj("gameplane-games", "alpha")
	live.SetAnnotations(map[string]string{kube.EffectiveTemplateRevisionAnnotation: "not-a-revision"})
	r := mountResourcesRouter(fakeKubeClient(live))

	body := serverBodyWithProbes("alpha", map[string]any{"startup": execProbe("id")})
	rr := doWithUser(t, r, "PUT", "/servers/alpha", body, testOperatorUser())
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("operator PUT: got %d %s, want 503", rr.Code, rr.Body)
	}
}
