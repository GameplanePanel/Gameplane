package handlers

import (
	"encoding/json"
	"net/http"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func serverBodyWithMappings(name string, mappings []any) map[string]any {
	dns := map[string]any{"publish": true}
	if mappings != nil {
		dns["publicMappings"] = mappings
	}
	return map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameServer",
		"metadata":   map[string]any{"name": name, "namespace": "gameplane-games", "resourceVersion": "1"},
		"spec": map[string]any{
			"templateRef": map[string]any{"name": "minecraft"},
			"networking": map[string]any{
				"hostname": "play.example.com",
				"dns":      dns,
			},
		},
	}
}

func publicMapping(address string) []any {
	return []any{map[string]any{"port": "game", "address": address, "publicPort": int64(40000)}}
}

// grantPublicMappings delegates the one field that points the source server's
// DNS records at an address typed by hand.
func (f *initialContentFixture) grantPublicMappings(t *testing.T) {
	t.Helper()
	grants, err := json.Marshal([]sa.Grant{{Action: "settings.networking.edit", Selectors: []sa.Selector{{Field: "dns.publicMappings"}}}})
	if err != nil {
		t.Fatal(err)
	}
	ns := f.src.GetNamespace()
	if _, err := f.rt.Store.DB.ExecContext(t.Context(), `INSERT INTO server_access_memberships
		(user_id,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,grants)
		VALUES(?,'local','local-generation',?,?,'arena','server-uid',?)`, f.u.ID, ns, "uid-"+ns, string(grants)); err != nil {
		t.Fatal(err)
	}
}

// Broad write access does not let a user point a server's DNS records at an
// address of their choice; an admin can.
func TestResources_Security_PublicMappingsNeedMoreThanBroadWrite(t *testing.T) {
	tmpl := redactTemplate()
	if err := unstructured.SetNestedSlice(tmpl.Object, []any{map[string]any{"name": "game", "advertise": true}}, "spec", "ports"); err != nil {
		t.Fatal(err)
	}
	k := fakeKubeClient(tmpl, newServerObj("gameplane-games", "alpha"))
	r, admin, writer := serverPermissionRoutes(t, k)

	rr := doWithUser(t, r, "PUT", "/servers/alpha", serverBodyWithMappings("alpha", publicMapping("198.51.100.66")), writer)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("writer PUT with publicMappings: got %d %s, want 403", rr.Code, rr.Body)
	}
	rr = doWithUser(t, r, "POST", "/servers/", serverBodyWithMappings("delta", publicMapping("198.51.100.66")), writer)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("writer POST with publicMappings: got %d %s, want 403", rr.Code, rr.Body)
	}
	rr = doWithUser(t, r, "PUT", "/servers/alpha", serverBodyWithMappings("alpha", publicMapping("203.0.113.5")), admin)
	if rr.Code != http.StatusOK {
		t.Fatalf("admin PUT with publicMappings: got %d %s, want 200", rr.Code, rr.Body)
	}
}

// The field can be delegated on its own. Without the grant a writer can still
// save the server with the mappings unchanged, but not change or remove them.
func TestPublicMappingsFollowTheirFieldPermission(t *testing.T) {
	for _, granted := range []bool{false, true} {
		for _, tc := range []struct {
			name     string
			mappings []any
			change   bool
		}{
			{"unchanged", publicMapping("203.0.113.5"), false},
			{"changed", publicMapping("198.51.100.66"), true},
			{"removed", nil, true},
		} {
			name := tc.name + "/broad-write"
			if granted {
				name = tc.name + "/field-grant"
			}
			t.Run(name, func(t *testing.T) {
				f := resourceDefaultsFixture(t)
				if err := unstructured.SetNestedSlice(f.src.Object, publicMapping("203.0.113.5"), "spec", "networking", "dns", "publicMappings"); err != nil {
					t.Fatal(err)
				}
				f.persistSource(t)
				if granted {
					f.grantPublicMappings(t)
				}
				next := f.src.DeepCopy()
				if tc.mappings == nil {
					unstructured.RemoveNestedField(next.Object, "spec", "networking", "dns", "publicMappings")
				} else if err := unstructured.SetNestedSlice(next.Object, tc.mappings, "spec", "networking", "dns", "publicMappings"); err != nil {
					t.Fatal(err)
				}
				want := http.StatusOK
				if tc.change && !granted {
					want = http.StatusForbidden
				}
				if rr := doWithUser(t, f.router, "PUT", "/servers/arena", next, f.u); rr.Code != want {
					t.Fatalf("got %d %s, want %d", rr.Code, rr.Body, want)
				}
			})
		}
	}
}

// Only the unchanged mappings of a restore source reach a new server without
// an admin.
func TestCheckNewPublicMappings(t *testing.T) {
	body := func(mappings []any) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: serverBodyWithMappings("new", mappings)}
	}
	source := body(publicMapping("203.0.113.5"))
	for _, tc := range []struct {
		name            string
		desired, source *unstructured.Unstructured
		ok              bool
	}{
		{"none", body(nil), nil, true},
		{"empty", body([]any{}), nil, true},
		{"typed by hand", body(publicMapping("198.51.100.66")), nil, false},
		{"same as the source", body(publicMapping("203.0.113.5")), source, true},
		{"different from the source", body(publicMapping("198.51.100.66")), source, false},
	} {
		if err := checkNewPublicMappings(tc.desired, tc.source); (err == nil) != tc.ok {
			t.Errorf("%s: error %v, want allowed=%v", tc.name, err, tc.ok)
		}
	}
}

func TestSameJSONComparesNumbersByValue(t *testing.T) {
	fromRequest := []any{map[string]any{"port": "game", "address": "203.0.113.5", "publicPort": float64(40000)}}
	if !sameJSON(fromRequest, publicMapping("203.0.113.5")) {
		t.Fatal("a float64 port and the same int64 port compare as different")
	}
	if sameJSON(fromRequest, publicMapping("203.0.113.6")) {
		t.Fatal("different addresses compare as equal")
	}
}
