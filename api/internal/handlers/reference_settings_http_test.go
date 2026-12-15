package handlers

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func TestReferencePalworldSettingsAndPortMappingsThroughHTTP(t *testing.T) {
	store := newTestStore(t)
	reg := bindingTestRegistry()
	client, _ := reg.Get("local")
	ns := scope.DefaultNamespace
	author := seedUser(t, store, "palworld-editor", "@assigned-servers-only", "")
	file, err := os.ReadFile(filepath.Join("..", "..", "..", "modules", "palworld", "template.yaml"))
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
	tmpl.SetUID("installed-palworld")
	if _, err := client.Dynamic.Resource(kube.GVRs["templates"]).Create(t.Context(), &tmpl, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	server := fleetObject("GameServer", ns, "world", "world-uid")
	server.SetResourceVersion("19")
	server.Object["spec"] = map[string]any{"templateRef": map[string]any{"name": tmpl.GetName()}, "config": map[string]any{"PLAYERS": "12", "SERVER_PASSWORD": "secret-value"}}
	resource := client.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns)
	if _, err := resource.Create(t.Context(), server, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	rt := &access.Runtime{Store: store, Registry: reg}
	srv, err := rt.Resolve(t.Context(), "local", ns, "world")
	if err != nil || srv.Target.Template == "" {
		t.Fatalf("unavailable installed Palworld template: %v", err)
	}
	grant := func(id, field string) sa.Grant {
		g := sa.Grant{Action: id}
		if field != "" {
			g.Selectors = []sa.Selector{srv.Request(id, sa.Selector{Field: field}, access.Projection(id)).Selector}
		}
		return g
	}
	assign := func(extra ...sa.Grant) {
		t.Helper()
		raw, err := json.Marshal(append([]sa.Grant{{Action: "server.view"}}, extra...))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO server_access_memberships(user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants) VALUES(?,'local',?,'world','local-generation',?,'world-uid',?) ON CONFLICT(user_id,registration_uid,namespace_uid,server_uid) DO UPDATE SET grants=excluded.grants`, author, ns, "uid-"+ns, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	router := chi.NewRouter()
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), &auth.User{ID: author, Username: "palworld-editor"})))
		})
	})
	router.Use(rbac.MiddlewareWithServerAccess(rt, rbac.NewFileAccess(reg, reg)))
	MountServerSettings(router, reg, nil)
	call := func(method, path string, fields map[string]any, want int) string {
		t.Helper()
		var body any
		if fields != nil {
			live, err := resource.Get(t.Context(), "world", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			body = sectionData{UID: "world-uid", ResourceVersion: live.GetResourceVersion(), Fields: fields}
		}
		res := rawBindingRequest(t, router, method, "/servers/world/settings/"+path, body)
		if res.Code != want {
			t.Fatalf("%s %s: %d want %d, %s", method, path, res.Code, want, res.Body)
		}
		return res.Body.String()
	}
	assign(grant("settings.game.view", "PLAYERS"), grant("settings.game.edit", "PLAYERS"))
	if data := call("GET", "game", nil, 200); !strings.Contains(data, "PLAYERS") || strings.Contains(data, "PASSWORD") || strings.Contains(data, "secret-value") {
		t.Fatal(data)
	}
	call("PUT", "game", map[string]any{"PLAYERS": "18", "SERVER_PASSWORD": "new"}, 403)
	call("PUT", "game", map[string]any{"PLAYERS": "invalid"}, 403)
	call("PUT", "game", map[string]any{"PLAYERS": "18"}, 200)
	var fields sectionData
	if err := json.Unmarshal([]byte(call("GET", "game?expectedUid=world-uid", nil, 200)), &fields); err != nil ||
		len(fields.Controls) != 1 || !fields.Controls["PLAYERS"].Editable || fields.Controls["PLAYERS"].Kind != "numeric-string" {
		t.Fatal("incorrect scoped field controls", fields.Controls, err)
	}
	call("GET", "game?expectedUid=replacement", nil, 404)
	assign(grant("settings.game.view", "PLAYERS"))
	if err := json.Unmarshal([]byte(call("GET", "game", nil, 200)), &fields); err != nil || fields.Controls["PLAYERS"].Editable {
		t.Fatal("read-only field was editable", fields.Controls, err)
	}
	live, err := resource.Get(t.Context(), "world", metav1.GetOptions{})
	if err != nil || strAt(live, "spec", "config", "PLAYERS") != "18" || strAt(live, "spec", "config", "SERVER_PASSWORD") != "secret-value" {
		t.Fatal("game field write escaped selection", err)
	}
	assign(grant("settings.version.view", "version"), grant("settings.version.edit", "version"))
	call("PUT", "version", map[string]any{"version": "foreign-image"}, 403)
	call("PUT", "version", map[string]any{"version": "v2"}, 200)
	call("PUT", "game", map[string]any{"PLAYERS": "16"}, 403)
	// The real Palworld template has one advertised port. Add a second
	// advertised test port so removing a row retains a valid FRP block.
	public, _, err := unstructured.NestedSlice(tmpl.Object, "spec", "ports")
	if err != nil {
		t.Fatal(err)
	}
	public = append(public, map[string]any{"name": "extra", "advertise": true, "containerPort": int64(8020), "protocol": "TCP"})
	_ = unstructured.SetNestedSlice(tmpl.Object, public, "spec", "ports")
	if _, err := client.Dynamic.Resource(kube.GVRs["templates"]).Update(t.Context(), &tmpl, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	live, err = resource.Get(t.Context(), "world", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	base := map[string]any{"name": "extra", "remotePort": int64(8020)}
	_ = unstructured.SetNestedMap(live.Object, map[string]any{"provider": "frp", "frp": map[string]any{"serverAddr": "relay.test", "remotePorts": []any{base}}}, "spec", "networking", "tunnel")
	if _, err := resource.Update(t.Context(), live, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	const field = "tunnel.frp.remotePorts"
	ports := func(port int) map[string]any {
		return map[string]any{field: []any{base, map[string]any{"name": "game", "remotePort": port}}}
	}
	single := map[string]any{field: []any{base}}
	emptyMappings := map[string]any{field: []any{}}
	view := grant("settings.networking.view", field)
	assign(view)
	call("GET", "networking", nil, 200)
	call("PUT", "networking", single, 403)
	call("PUT", "networking", ports(8200), 403)
	assign(view, grant("network.mappings.add", ""))
	for _, name := range []string{"query", "rest-api", "unknown"} {
		call("PUT", "networking", map[string]any{field: []any{base, map[string]any{"name": name, "remotePort": 8200}}}, 403)
	}
	call("PUT", "networking", ports(8200), 200)
	call("PUT", "networking", ports(8201), 403)
	reordered := map[string]any{field: []any{map[string]any{"name": "game", "remotePort": 8200}, base}}
	call("PUT", "networking", reordered, 403)
	assign(view, grant("network.mappings.edit", ""))
	call("PUT", "networking", reordered, 200)
	call("PUT", "networking", ports(8201), 200)
	call("PUT", "networking", emptyMappings, 403)
	call("PUT", "networking", single, 403)
	assign(view, grant("network.mappings.remove", ""))
	call("PUT", "networking", single, 200)
	call("PUT", "networking", map[string]any{field: nil}, 403)
	call("PUT", "networking", emptyMappings, 403)
	call("PUT", "networking", ports(8202), 403)
}
