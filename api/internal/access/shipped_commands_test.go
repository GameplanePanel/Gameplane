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

// Exercise the actual checkout used by this build. Keep the list of withheld
// controls explicit so an unavailable game command cannot disappear silently.
func TestInstalledGameActions(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("..", "..", "..", "modules", "*", "template.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	withheld := map[string]bool{
		// Raw roster and ban-list replies are private.
		"conan-exiles/list-players": true, "conan-exiles/list-bans": true,
		"minecraft-bedrock/list-players": true, "unturned/list-players": true,
		"vintage-story/list-players": true,
		// No approved target mapping, fresh roster or matching list view.
		"ark-survival-ascended/kick-player": true,
		"ark-survival-ascended/ban-player":  true,
		"ark-survival-evolved/kick-player":  true,
		"conan-exiles/kick-player":          true,
		"conan-exiles/ban-player":           true,
		"dayz/kick-player":                  true,
		"factorio/ban-player":               true,
		"factorio/unban-player":             true,
		"left-4-dead-2/kick-player":         true,
		"minecraft-bedrock/allow-player":    true,
		"minecraft-bedrock/disallow-player": true,
		"minecraft-bedrock/kick-player":     true,
		"project-zomboid/kick-player":       true,
		"project-zomboid/ban-player":        true,
		"project-zomboid/unban-player":      true,
		"squad/kick-player":                 true,
		"terraria/kick-player":              true,
		"terraria/ban-player":               true,
		"the-isle/kick-player":              true,
		"unturned/kick-player":              true,
		"vintage-story/kick-player":         true,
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
	games, checked := 0, 0
	for _, path := range paths {
		game := filepath.Base(filepath.Dir(path))
		srv := installedGameServer(t, path, game)
		ids := srv.CommandIDs()
		if len(ids) == 0 {
			continue
		}
		games++
		admin := Snapshot{Target: srv.Target, enabled: true, PrimaryAdmin: true, UserID: 1}
		ctx := auth.WithUser(t.Context(), &auth.User{ID: 1})
		display, _, err := unstructured.NestedSlice(srv.DisplayTemplate(ctx, admin), "spec", "capabilities", "actions")
		if err != nil {
			t.Fatal(err)
		}
		shown := map[string]bool{}
		for _, raw := range display {
			row := raw.(map[string]any)
			id := row["id"].(string)
			if row["command"] != nil || row["commands"] != nil || shown[id] {
				t.Fatalf("%s/%s: repeated action or leaked command", game, id)
			}
			shown[id] = true
		}
		for _, id := range ids {
			key := game + "/" + id
			checked++
			req := srv.Request("actions.run", sa.Selector{ActionID: id}, Projection("actions.run"))
			want := !withheld[key]
			delete(withheld, key)
			gates := srv.Gates(ctx)
			d := admin.Decide(req, gates)
			if (d.Status == Permitted) != want || shown[id] != want {
				t.Errorf("%s: decision %s, shown %v, want %v, missing %v", key, d.Status, shown[id], want, d.Missing)
			}
			if !want {
				continue
			}
			required := strings.Fields("server.view actions.run " + checks[key])
			delete(checks, key)
			for _, action := range required {
				blocked := admin
				blocked.blocks = []block{{action: action}}
				if blocked.Decide(req, gates).Status == Permitted {
					t.Errorf("%s bypassed %s Block", key, action)
				}
			}
		}
	}
	if len(paths) < 35 || games < 26 || checked < 124 || len(withheld) != 0 || len(checks) != 0 {
		t.Fatalf("found %d modules, checked %d games and %d actions, missing withheld %v and required %v", len(paths), games, checked, withheld, checks)
	}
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
