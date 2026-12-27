package access

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
)

// Exercise the actual checkout used by this build, including each native
// console action that lacks a safe roster or moderation mapping for delegation.
func TestInstalledGameActions(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("..", "..", "..", "modules", "*", "template.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	native := map[string]string{}
	register := func(action, effects string, games ...string) {
		for _, game := range games {
			native[game+"/"+action] = effects
		}
	}
	register("kick-player", "players.kick players.roster",
		"ark-survival-ascended", "ark-survival-evolved", "conan-exiles", "dayz", "left-4-dead-2", "minecraft-bedrock",
		"project-zomboid", "squad", "terraria", "the-isle", "unturned", "vintage-story")
	register("ban-player", "players.ban players.bans players.roster",
		"ark-survival-ascended", "conan-exiles", "factorio", "project-zomboid", "terraria")
	register("unban-player", "players.unban players.bans", "factorio", "project-zomboid")
	register("list-players", "players.roster players.identityDetails", "conan-exiles", "minecraft-bedrock", "unturned", "vintage-story")
	register("list-bans", "players.bans players.banDetails", "conan-exiles")
	register("allow-player", "allowlist.add allowlist.view", "minecraft-bedrock")
	register("disallow-player", "allowlist.remove allowlist.view", "minecraft-bedrock")
	if len(native) != 26 {
		t.Fatalf("expected 26 native player and list actions, got %d", len(native))
	}
	// Keep every game-specific dependency represented even when another
	// module gains a new action with the same ID.
	checks := map[string]string{
		"factorio/kick-player":            "players.kick players.roster",
		"vintage-story/server-stats":      "players.count",
		"minecraft-java/announce-restart": "power.stop",
	}
	for _, key := range []string{"cs2/reload-config", "team-fortress-2/reload-config", "factorio/mute-player", "vintage-story/make-operator"} {
		checks[key] = "console.send logs.live"
	}
	for _, key := range []string{"palworld/announce-restart", "rust/announce-restart", "v-rising/announce-restart", "v-rising/cancel-shutdown"} {
		checks[key] = "power.restart"
	}
	requiredChoices := map[string]bool{"cs2/pause-match": true, "cs2/restart-round": true, "ark-survival-evolved/save-world": true}
	games, checked, reviewed := 0, 0, 0
	sawNonConsole := false
	for _, path := range paths {
		game := filepath.Base(filepath.Dir(path))
		srv := installedGameServer(t, path, game)
		ids := srv.CommandIDs()
		if len(ids) == 0 {
			continue
		}
		games++
		assignable := map[string]bool{}
		for _, d := range srv.Candidate.AllPermissions() {
			if d.Action == "actions.run" {
				if d.Definition == "" || srv.Target.Definitions[d.ID] != d.Definition || d.Meaning["classified"] != true {
					t.Errorf("%s: incomplete action proposal %q", game, d.ID)
				}
				if assignable[d.Selector.ActionID] && d.ID == sa.QuickActionID(d.Selector.ActionID) {
					t.Errorf("%s: extra suggestion for an already named command %q", game, d.Selector.ActionID)
				}
				if !assignable[d.Selector.ActionID] {
					reviewed++
				}
				checkShippedSelection(t, game, srv, d)
				assignable[d.Selector.ActionID] = true
			}
		}
		admin := Snapshot{Target: srv.Target, enabled: true, PrimaryAdmin: true, UserID: 1}
		console := Snapshot{Target: srv.Target, enabled: true, UserID: 2,
			allows: []assignment{{grants: []sa.Grant{{Action: "server.view"}, {Action: "logs.live"}, {Action: "console.send"}}}},
		}
		broad := Snapshot{Target: srv.Target, enabled: true, UserID: 3,
			fleet: []fleetGrant{{key: "servers:read"}, {key: "servers:write"}},
		}
		asAdmin := shippedActionChecks(t, srv, admin)
		asConsole := shippedActionChecks(t, srv, console)
		asBroad := shippedActionChecks(t, srv, broad)
		for _, id := range ids {
			key := game + "/" + id
			checked++
			if requiredChoices[key] && assignable[id] {
				delete(requiredChoices, key)
			}
			req := srv.Request("actions.run", sa.Selector{ActionID: id}, Projection("actions.run"))
			// Farming Simulator declares consoleMode none. Its installed save
			// remains classified for administrators without a console shortcut.
			shortcut := key != "farming-simulator-25/save-world"
			if !shortcut {
				sawNonConsole = true
			}
			effects := "server.view actions.run " + checks[key]
			if extra, ok := native[key]; ok {
				if assignable[id] {
					t.Errorf("%s: unverified native command offered for delegation", key)
				}
				asBroad(key, req, false, false, "")
				effects += " " + extra
				delete(native, key)
			}
			delete(checks, key)
			asAdmin(key, req, true, shortcut, effects)
			asConsole(key, req, shortcut, shortcut, effects+" console.send logs.live")
		}
	}
	if len(requiredChoices) > 0 {
		t.Errorf("missing individual controls: %v", requiredChoices)
	}
	// The current catalog has 90 delegable buttons. The other 34 are the
	// native exceptions above, four console controls and four restart
	// commands that cannot be declared as narrow actions.
	if reviewed < 90 {
		t.Errorf("only %d of %d installed actions offered for individual review", reviewed, checked)
	}
	if len(paths) < 35 || games < 26 || checked < 124 || !sawNonConsole || len(native) != 0 || len(checks) != 0 {
		t.Fatalf("found %d modules, checked %d games and %d actions, saw non-console save %v, missing native %v and required %v", len(paths), games, checked, sawNonConsole, native, checks)
	}
}

// Follow every individual choice through publication, qualification and
// dispatch. Supply its other required views, never a console or fleet grant.
func checkShippedSelection(t *testing.T, game string, srv Server, d sa.PermissionDefinition) {
	t.Helper()
	id := d.Selector.ActionID
	key := game + "/" + id
	change := PublicationChange{Operation: "publish-permission", ID: d.ID}
	policy, err := emptyPublication(srv.Target.Template).Propose(srv.Candidate, change, 1)
	if err != nil || len(policy.Permissions) != 1 {
		t.Fatalf("%s: could not publish only %s: %v", key, d.ID, err)
	}
	effect, supported := srv.NamedCommand(id)
	if !supported || effect == "console.send" {
		t.Fatalf("%s: offered a console-only command for delegation", key)
	}
	needed := []sa.Grant{{Action: "server.view"}}
	if effect != "" {
		needed = append(needed, sa.Grant{Action: effect})
		a, _ := sa.Lookup(effect)
		for _, dep := range a.Required {
			if dep != "server.view" {
				needed = append(needed, sa.Grant{Action: dep})
			}
		}
	}
	published := policy.Permissions[d.ID].Grant
	ref := sa.PermissionReference{Template: srv.Target.Template, ID: d.ID, Definition: d.Definition}
	published.TemplatePermission = &ref
	member := Snapshot{Target: srv.Target, enabled: true, UserID: 4, allows: []assignment{{grants: needed}}}
	member.applyTemplate(map[string]approved{d.ID: {definition: d.Definition, grant: published}}, nil)
	gates := srv.Gates(auth.WithUser(t.Context(), &auth.User{ID: member.UserID}))
	request := srv.Request(d.Action, d.Selector, Projection(d.Action))
	if member.Decide(request, gates).Status == Permitted {
		t.Fatalf("%s: publishing a permission granted access", key)
	}
	member.allows = append(member.allows, assignment{grants: []sa.Grant{{Action: d.Action, TemplatePermission: &ref}}})
	member.applyTemplate(member.approved, nil)
	decision := member.Decide(request, gates)
	if decision.Status != Permitted || decision.ConsoleShortcut || len(decision.Grants) != 1 || decision.Grants[0].Permission != d.ID {
		t.Fatalf("%s: exact selection did not authorize the named command: %+v", key, decision)
	}
	checkDirectHandoff(t, member, published, needed, gates)
	member.blocks = []block{{action: d.Action, selectors: published.Selectors}}
	if blocked := member.Decide(request, gates); blocked.Status != Denied || len(blocked.Blocks) != 1 {
		t.Fatalf("%s: exact selector Block did not hold: %+v", key, blocked)
	}
}

// Reuse a projection only within one server, actor and Block combination.
func shippedActionChecks(t *testing.T, srv Server, actor Snapshot) func(string, Request, bool, bool, string) {
	t.Helper()
	ctx := auth.WithUser(t.Context(), &auth.User{ID: actor.UserID})
	gates := srv.Gates(ctx)
	views := map[string]map[string]bool{}
	return func(key string, req Request, permitted, shortcut bool, effects string) {
		t.Helper()
		for _, denied := range append([]string{""}, strings.Fields(effects)...) {
			user := actor
			if denied != "" {
				user.blocks = []block{{action: denied}}
			}
			shown := views[denied]
			if shown == nil {
				shown = shippedActionShortcuts(t, key, srv.DisplayTemplate(ctx, user))
				views[denied] = shown
			}
			want, wantShortcut := permitted && denied == "", shortcut && denied == ""
			d := user.Decide(req, gates)
			displayedShortcut, visible := shown[req.Selector.ActionID]
			if (d.Status == Permitted) != want || d.ConsoleShortcut != wantShortcut || visible != want || displayedShortcut != wantShortcut {
				t.Errorf("%s user %d Block %q: status %s, shown %v, shortcut decision %v display %v, want permitted %v shortcut %v, missing %v",
					key, actor.UserID, denied, d.Status, visible, d.ConsoleShortcut, displayedShortcut, want, wantShortcut, d.Missing)
			}
		}
	}
}

func shippedActionShortcuts(t *testing.T, key string, template map[string]any) map[string]bool {
	t.Helper()
	display, _, err := unstructured.NestedSlice(template, "spec", "capabilities", "actions")
	if err != nil {
		t.Fatal(err)
	}
	shown := map[string]bool{}
	for _, raw := range display {
		row, _ := raw.(map[string]any)
		id, _ := row["id"].(string)
		if _, exists := shown[id]; exists || id == "" {
			t.Fatalf("%s: missing or repeated action ID %q", key, id)
		}
		_, single := row["command"]
		_, sequence := row["commands"]
		_, moderation := row["moderation"]
		shortcut := row["consoleShortcut"] == true
		if single || sequence || shortcut && moderation {
			t.Fatalf("%s: projected action %q exposed a command or shortcut moderation hint", key, id)
		}
		shown[id] = shortcut
	}
	return shown
}

func installedGameServer(t *testing.T, path, game string) Server {
	t.Helper()
	file, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data, err := yaml.YAMLToJSON(file)
	if err != nil {
		t.Fatal(err)
	}
	var tmpl unstructured.Unstructured
	if err := tmpl.UnmarshalJSON(data); err != nil {
		t.Fatal(err)
	}
	tmpl.SetUID("template-uid")
	control := true
	tmpl.SetOwnerReferences([]metav1.OwnerReference{{
		APIVersion: "gameplane.local/v1alpha1", Kind: "Module", Name: game, UID: "module-uid", Controller: &control,
	}})
	obj := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"name": "match", "namespace": "games", "uid": "server-uid"},
		"spec":     map[string]any{"templateRef": map[string]any{"name": game}, "image": "registry.example/game:current"},
	}}
	id := scope.WorkloadIdentity{Cluster: "local", RegistrationUID: "reg", Namespace: "games", NamespaceUID: "ns"}
	k := &kube.Client{}
	srv, complete := resolveWithTemplate(t.Context(), k, id, obj, &tmpl, kube.NewAccessTemplatePage(k, "system", id.RegistrationUID))
	if !complete || srv.moduleUID == "" {
		t.Fatalf("could not resolve installed module %s", game)
	}
	return srv
}

func TestDisplayListsRemainUnstructured(t *testing.T) {
	for _, key := range []string{"enum", "extensions"} {
		source := []any{"first", map[string]any{"secret": "hidden"}, "last"}
		fields := displayFields(map[string]any{key: source}, key)
		source[0] = "changed"
		items, found, err := unstructured.NestedStringSlice(fields, key)
		if err != nil || !found || len(items) != 2 || items[0] != "first" || items[1] != "last" {
			t.Fatalf("projected %s = %v, found=%v, error=%v", key, items, found, err)
		}
	}
}
