package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestSettingsRejectAmbiguousFieldsAndTargets(t *testing.T) {
	f := aliasFixture(t)
	for _, raw := range []string{
		`{"uid":"old","uid":"server-uid","resourceVersion":"37","fields":{"hostname":"live"}}`,
		`{"uid":"old","UID":"server-uid","resourceVersion":"37","fields":{"hostname":"live"}}`,
		`{"uid":"server-uid","resourceVersion":"37","fields":{"hostname":"old","hostname":"live"}}`,
		`{"uid":"server-uid","resourceVersion":"37","fields":{"hostname":"live"}}{}`,
	} {
		ctx := auth.WithUser(t.Context(), f.u)
		req := httptest.NewRequestWithContext(ctx, http.MethodPut, "/servers/arena/settings/networking", strings.NewReader(raw))
		rec := httptest.NewRecorder()
		f.router.ServeHTTP(rec, req)
		if rec.Code != 400 {
			t.Fatalf("ambiguous request %d %s", rec.Code, rec.Body)
		}
	}
	for _, suffix := range []string{"expectedUid=", "expectedUid=server-uid&expectedUid=replaced"} {
		rr := doWithUser(t, f.router, http.MethodGet, "/servers/arena/settings/networking?"+suffix, nil, f.u)
		if rr.Code != 404 {
			t.Fatalf("ambiguous identity %d %s", rr.Code, rr.Body)
		}
	}
	for _, field := range []string{"annotations", "labels"} {
		next := f.src.DeepCopy()
		_ = unstructured.SetNestedMap(next.Object, map[string]any{"foreign": map[string]any{}}, "metadata", field)
		if rr := doWithUser(t, f.router, "PUT", "/servers/arena", next, f.u); rr.Code != 400 {
			t.Fatalf("invalid metadata %s %d %s", field, rr.Code, rr.Body)
		}
	}
}

func TestSettingsRecheckAfterRequestBody(t *testing.T) {
	for _, route := range []string{"/servers/arena", "/servers/arena/settings/networking"} {
		for _, change := range []string{"role", "field", "template"} {
			t.Run(route+"/"+change, func(t *testing.T) {
				f := aliasFixture(t)
				f.persistSource(t)
				var update any = sectionData{UID: "server-uid", ResourceVersion: "37", Fields: map[string]any{"hostname": "live"}}
				if route == "/servers/arena" {
					desired := f.src.DeepCopy()
					_ = unstructured.SetNestedField(desired.Object, "live", "spec", "networking", "hostname")
					update = desired
				}
				raw, err := json.Marshal(update)
				if err != nil {
					t.Fatal(err)
				}
				ctx := auth.WithUser(t.Context(), f.u)
				body := &ownerRequestReader{reader: strings.NewReader(string(raw)), before: func() {
					switch change {
					case "field":
						if err := blockContentAction(ctx, f.rt, f.u.ID, "settings.networking.edit"); err != nil {
							t.Fatal(err)
						}
					case "role":
						if _, err := f.rt.Store.DB.ExecContext(ctx, "DELETE FROM role_permissions WHERE role_name='inline-manager' AND permission='servers:write'"); err != nil {
							t.Fatal(err)
						}
					case "template":
						_ = unstructured.SetNestedField(f.tmpl.Object, "different-image", "spec", "image")
						if _, err := f.k.Dynamic.Resource(kube.GVRs["templates"]).Update(ctx, f.tmpl, metav1.UpdateOptions{}); err != nil {
							t.Fatal(err)
						}
					}
				}}
				req := httptest.NewRequestWithContext(ctx, "PUT", route, body)
				rec := httptest.NewRecorder()
				f.router.ServeHTTP(rec, req)
				if rec.Code != 403 {
					t.Fatalf("stale update %d %s", rec.Code, rec.Body)
				}
				stored, err := f.k.GetServer(ctx, f.src.GetNamespace(), "arena")
				if err != nil || strAt(stored, "spec", "networking", "hostname") != "" {
					t.Fatal("stale write reached storage", err)
				}
			})
		}
	}
}

func TestSettingsAdmissionUsesEffectiveValues(t *testing.T) {
	for _, tc := range []struct {
		section, field string
		value          any
	}{
		{"resources", "requests.memory", "9Gi"},
		{"resources", "limits.cpu", "100m"},
		{"resources", "limits.memory", nil},
		{"placement", "nodeSelector", map[string]any{"kubernetes.io/arch": "amd64"}},
		{"general", "description", map[string]any{"role": "active"}},
		{"networking", "hostname", "-invalid"},
		{"networking", "sourceRanges", []any{"not-a-cidr/32"}},
		{"networking", "tunnel.provider", "foreign"},
		{"networking", "tunnel.frp.serverPort", float64(65536)},
		{"networking", "portOverrides", []any{map[string]any{"name": "game", "nodePort": int64(65536)}}},
		{"networking", "dns.publicMappings", []any{map[string]any{"port": "game", "address": "relay", "publicPort": int64(0)}}},
		{"lifecycle", "suspend", "false"},
		{"lifecycle", "stopGracePeriodSeconds", float64(1.2)},
		{"lifecycle", "idle.enabled", map[string]any{}},
		{"lifecycle", "idle.afterMinutes", int64(4)},
		{"lifecycle", "idle.wakeWindows", []any{"99 30 * * *"}},
	} {
		t.Run(tc.section+"/"+tc.field, func(t *testing.T) {
			f := resourceDefaultsFixture(t)
			p := previewRequest{Action: "settings." + tc.section + ".edit", Selector: sa.Selector{Field: tc.field}, Operation: sa.Operation{Transport: "HTTP", Name: "PUT /servers/{name}/settings/" + tc.section}, Value: tc.value}
			rr := doWithUser(t, f.router, "POST", "/servers/arena/access/preview", map[string]any{"requests": []previewRequest{p}}, f.u)
			var out []access.Decision
			if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &out) != nil || len(out) != 1 || out[0].Status == access.Permitted {
				t.Fatalf("invalid preview %d %s", rr.Code, rr.Body)
			}
			update := sectionData{UID: "server-uid", ResourceVersion: "37", Fields: map[string]any{tc.field: tc.value}}
			rr = doWithUser(t, f.router, "PUT", "/servers/arena/settings/"+tc.section, update, f.u)
			if rr.Code != 403 && rr.Code != 400 {
				t.Fatalf("typed change %d %s", rr.Code, rr.Body)
			}
			next := f.src.DeepCopy()
			path := fieldPath(tc.section, tc.field)
			if tc.value == nil {
				unstructured.RemoveNestedField(next.Object, path...)
			} else if err := unstructured.SetNestedField(next.Object, tc.value, path...); err != nil {
				t.Fatal(err)
			}
			rr = doWithUser(t, f.router, "PUT", "/servers/arena", next, f.u)
			if rr.Code != 403 && rr.Code != 400 {
				t.Fatalf("generic change %d %s", rr.Code, rr.Body)
			}
		})
	}
}

func resourceDefaultsFixture(t *testing.T) *initialContentFixture {
	t.Helper()
	f := aliasFixture(t)
	_ = unstructured.SetNestedMap(f.tmpl.Object, map[string]any{"requests": map[string]any{"cpu": "1", "memory": "1Gi"}, "limits": map[string]any{"cpu": "2", "memory": "2Gi"}}, "spec", "resources")
	_ = unstructured.SetNestedField(f.tmpl.Object, "arm64", "spec", "requiredNodeArchitecture")
	f.saveTemplate(t)
	_ = unstructured.SetNestedMap(f.src.Object, map[string]any{"requests": map[string]any{"memory": "3Gi"}, "limits": map[string]any{"memory": "4Gi"}}, "spec", "resources")
	f.persistSource(t)
	return f
}

func TestResourceOverridesMayIncreaseTogether(t *testing.T) {
	f := resourceDefaultsFixture(t)
	update := sectionData{UID: "server-uid", ResourceVersion: "37", Fields: map[string]any{"requests.memory": "5Gi", "limits.memory": "6Gi"}}
	if rr := doWithUser(t, f.router, "PUT", "/servers/arena/settings/resources", update, f.u); rr.Code != 200 {
		t.Fatalf("coordinated increase %d %s", rr.Code, rr.Body)
	}
}

func TestGenericFRPFinalRemovalRequiresParentChangeAndEveryEffect(t *testing.T) {
	for _, tc := range []struct {
		name, block   string
		retain, allow bool
	}{
		{"parent", "", false, true},
		{"retained-frp", "", true, false},
		{"remove", "network.mappings.remove", false, false},
		{"field-edit", "settings.networking.edit", false, false},
		{"view", "settings.networking.view", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := aliasFixture(t)
			_ = unstructured.SetNestedSlice(f.tmpl.Object, []any{map[string]any{"name": "game", "advertise": true}}, "spec", "ports")
			f.saveTemplate(t)
			_ = unstructured.SetNestedMap(f.src.Object, map[string]any{"provider": "frp", "enabled": false, "frp": map[string]any{"serverAddr": "relay", "remotePorts": []any{map[string]any{"name": "game", "remotePort": int64(1234)}}}}, "spec", "networking", "tunnel")
			f.persistSource(t)
			if tc.block != "" {
				if err := blockContentAction(t.Context(), f.rt, f.u.ID, tc.block); err != nil {
					t.Fatal(err)
				}
			}
			desired := f.src.DeepCopy()
			path := []string{"spec", "networking", "tunnel", "frp"}
			if tc.retain {
				path = append(path, "remotePorts")
			}
			unstructured.RemoveNestedField(desired.Object, path...)
			if tc.block == "settings.networking.view" {
				// Omitting a hidden field only restores it. An explicit clear
				// must still fail even on an otherwise valid parent change.
				_ = unstructured.SetNestedField(desired.Object, nil, path...)
			}
			rr := doWithUser(t, f.router, "PUT", "/servers/arena", desired, f.u)
			want := 403
			if tc.allow {
				want = 200
			}
			if rr.Code != want {
				t.Fatalf("parent change %d want %d %s", rr.Code, want, rr.Body)
			}
			stored, err := f.k.GetServer(t.Context(), f.src.GetNamespace(), "arena")
			if err != nil {
				t.Fatal(err)
			}
			_, retained, err := unstructured.NestedSlice(stored.Object, "spec", "networking", "tunnel", "frp", "remotePorts")
			if err != nil || retained == tc.allow {
				t.Fatalf("stored mapping retained=%t err=%v", retained, err)
			}
		})
	}
}
