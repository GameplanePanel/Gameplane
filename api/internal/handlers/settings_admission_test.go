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

func TestFullServerPutSeparatesStaleVersionsFromDeniedAccess(t *testing.T) {
	f := aliasFixture(t)
	f.persistSource(t)
	for _, tc := range []struct {
		uid, version string
		status       int
	}{
		{"server-uid", "36", http.StatusConflict},
		{"", "36", http.StatusConflict},
		{"other-server", "36", http.StatusForbidden},
		{"server-uid", "", http.StatusForbidden},
	} {
		desired := f.src.DeepCopy()
		desired.Object["metadata"].(map[string]any)["uid"] = tc.uid
		desired.SetResourceVersion(tc.version)
		if err := unstructured.SetNestedField(desired.Object, "stale", "spec", "networking", "hostname"); err != nil {
			t.Fatal(err)
		}
		rr := doWithUser(t, f.router, http.MethodPut, "/servers/arena", desired, f.u)
		if rr.Code != tc.status {
			t.Fatalf("UID %q version %q: %d %s", tc.uid, tc.version, rr.Code, rr.Body)
		}
	}
	stored, err := f.k.GetServer(t.Context(), f.src.GetNamespace(), "arena")
	if err != nil || strAt(stored, "spec", "networking", "hostname") != "" {
		t.Fatal("refused update reached storage", err)
	}
}

func TestSettingsRecheckAfterRequestBody(t *testing.T) {
	for _, route := range []string{"/servers/arena", "/servers/arena/settings/networking"} {
		for _, change := range []string{"role", "field", "template", "status"} {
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
					case "status":
						next := f.src.DeepCopy()
						next.SetResourceVersion("38")
						if _, err := f.k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(next.GetNamespace()).Update(ctx, next, metav1.UpdateOptions{}); err != nil {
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
				want := http.StatusForbidden
				if change == "status" {
					want = http.StatusConflict
				}
				if rec.Code != want {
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
		{"networking", "address", "no-such-address"},
		{"networking", "address", " "},
		{"networking", "tunnel.tailscale.tags", []any{"valid", "tag:"}},
		{"networking", "tunnel.tailscale.tags", []any{"tag:1invalid"}},
		{"networking", "tunnel.tailscale.tags", []any{"tag:bad_token"}},
		{"networking", "tunnel.tailscale.tags", []any{"valid", " "}},
		{"networking", "tunnel.tailscale.tags", []any{"first,second"}},
		{"networking", "tunnel.frp.serverAddr", "127.0.0.1"},
		{"networking", "tunnel.frp.serverAddr", "::ffff:169.254.169.254"},
		{"networking", "tunnel.frp.serverAddr", "fe80::1"},
		{"networking", "tunnel.provider", "foreign"},
		{"networking", "tunnel.frp.caCertificate", "-----BEGIN CERTIFICATE-----\nZg==\n-----END CERTIFICATE-----"},
		{"networking", "loadBalancerClass", "cluster.local/invalid/class"},
		{"version", "templateRollout", map[string]any{"policy": "OnRequest", "requestedRevision": "next"}},
		{"version", "templateRollout", map[string]any{"policy": "OnRequest", "requestedRevision": strings.Repeat("a", 64)}},
		{"version", "templateRollout", map[string]any{"policy": "Automatic", "unexpected": true}},
		{"networking", "tunnel.frp.serverPort", float64(65536)},
		{"networking", "portOverrides", []any{map[string]any{"name": "game", "nodePort": int64(65536)}}},
		{"networking", "portOverrides", []any{map[string]any{"name": "private", "nodePort": int64(32000)}}},
		{"networking", "portOverrides", []any{map[string]any{"name": "unknown", "servicePort": int64(443)}}},
		{"networking", "portOverrides", []any{map[string]any{"name": " ", "servicePort": int64(443)}}},
		{"networking", "dns.publicMappings", dnsFixtureRows("private", "relay.test")},
		{"networking", "dns.publicMappings", dnsFixtureRows("unknown", "relay.test")},
		{"networking", "dns.publicMappings", dnsFixtureRows(" ", "relay.test")},
		{"networking", "dns.publicMappings", dnsFixtureRows("game", " ")},
		{"networking", "dns.publicMappings", dnsFixtureRows("game", "host:8080")},
		{"networking", "dns.publicMappings", dnsFixtureRows("game", "relay.test\nforged")},
		{"networking", "dns.publicMappings", dnsFixtureRows("game", "user@host")},
		{"networking", "dns.publicMappings", dnsFixtureRows("game", "https://host/")},
		{"networking", "dns.publicMappings", []any{map[string]any{"port": "game", "address": "relay", "publicPort": int64(0)}}},
		{"lifecycle", "suspend", "false"},
		{"lifecycle", "stopGracePeriodSeconds", float64(1.2)},
		{"lifecycle", "terminationGracePeriodSeconds", int64(0)},
		{"lifecycle", "terminationGracePeriodSeconds", int64(601)},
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
	_ = unstructured.SetNestedSlice(f.tmpl.Object, []any{
		map[string]any{"name": "game", "advertise": true, "protocol": "UDP"},
		map[string]any{"name": "query", "advertise": true, "protocol": "TCP"},
		map[string]any{"name": "private", "advertise": false, "protocol": "TCP"},
	}, "spec", "ports")
	_ = unstructured.SetNestedMap(f.tmpl.Object, map[string]any{"requests": map[string]any{"cpu": "1", "memory": "1Gi"}, "limits": map[string]any{"cpu": "2", "memory": "2Gi"}}, "spec", "resources")
	_ = unstructured.SetNestedField(f.tmpl.Object, "arm64", "spec", "requiredNodeArchitecture")
	f.saveTemplate(t)
	_ = unstructured.SetNestedMap(f.src.Object, map[string]any{"requests": map[string]any{"memory": "3Gi"}, "limits": map[string]any{"memory": "4Gi"}}, "spec", "resources")
	f.persistSource(t)
	return f
}

func TestResourceOverridesMayIncreaseTogether(t *testing.T) {
	f := resourceDefaultsFixture(t)
	var requests []previewRequest
	for _, field := range []string{"limits.memory", "requests.memory"} {
		requests = append(requests, previewRequest{
			Action: "settings.resources.edit", Selector: sa.Selector{Field: field},
			Operation: sa.Operation{Transport: "HTTP", Name: "PUT /servers/{name}/settings/resources"},
			Value:     "5Gi",
		})
	}
	// Preview each proposal against the same effective state. The first
	// proposal must not change a second consumer's answer on this server.
	rec := doWithUser(t, f.router, "POST", "/servers/arena/access/preview", map[string]any{"requests": requests}, f.u)
	var decisions []access.Decision
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &decisions) != nil || len(decisions) != 2 ||
		decisions[0].Status != access.Permitted || decisions[1].Status == access.Permitted {
		t.Fatalf("resource preview %d %s", rec.Code, rec.Body)
	}
	update := sectionData{UID: "server-uid", ResourceVersion: "37", Fields: map[string]any{"requests.memory": "5Gi", "limits.memory": "6Gi"}}
	if rr := doWithUser(t, f.router, "PUT", "/servers/arena/settings/resources", update, f.u); rr.Code != 200 {
		t.Fatalf("coordinated increase %d %s", rr.Code, rr.Body)
	}
}

func dnsFixtureRows(port, address string) []any {
	return []any{map[string]any{"port": port, "address": address, "publicPort": int64(443)}}
}

func TestNetworkingInputsMatchPublishedTemplatePorts(t *testing.T) {
	for _, fields := range []map[string]any{
		{"portOverrides": []any{map[string]any{"name": "game", "servicePort": int64(443)}, map[string]any{"name": "query", "nodePort": int64(32000)}}},
		{"dns.publicMappings": dnsFixtureRows("game", "Relay.example.")},
		{"dns.publicMappings": dnsFixtureRows("query", "2001:db8::1")},
		{"address": "192.0.2.4", "addressPool": "pool.us-east"},
		{"address": "2001:db8::1"},
		{"address": ""},
		{"tunnel.tailscale.hostname": "", "tunnel.tailscale.tags": []any{"alpha", "tag:B2-", " tag:trimmed "}},
	} {
		f := resourceDefaultsFixture(t)
		_ = unstructured.SetNestedMap(f.src.Object, map[string]any{"provider": "tailscale", "enabled": false}, "spec", "networking", "tunnel")
		f.persistSource(t)
		if _, ok := fields["dns.publicMappings"]; ok {
			f.grantPublicMappings(t)
		}
		update := sectionData{UID: "server-uid", ResourceVersion: "37", Fields: fields}
		if rr := doWithUser(t, f.router, "PUT", "/servers/arena/settings/networking", update, f.u); rr.Code != 200 {
			t.Fatalf("networking fields %v returned %d %s", fields, rr.Code, rr.Body)
		}
	}
}

func TestScopedNetworkingEditBlocksOnlyMatchingEffects(t *testing.T) {
	for _, blocked := range []string{"tunnel.credentials", "tunnel.frp.remotePorts", "hostname"} {
		t.Run(blocked, func(t *testing.T) {
			f := resourceDefaultsFixture(t)
			MountTunnelCredentials(f.router, f.rt.Registry)
			assignCreatedSecretIdentity(f.k)
			base := map[string]any{"name": "game", "remotePort": int64(8443)}
			frp := map[string]any{"serverAddr": "relay.test", "remotePorts": []any{base}}
			tunnel := map[string]any{"enabled": false, "provider": "frp", "frp": frp}
			_ = unstructured.SetNestedMap(f.src.Object, tunnel, "spec", "networking", "tunnel")
			f.persistSource(t)
			ns := f.src.GetNamespace()
			_, err := f.rt.Store.DB.ExecContext(t.Context(), `INSERT INTO access_blocks
				(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
				VALUES('edit-block',?,'local','local-generation',?,?,'arena','server-uid','settings.networking.edit',?)`,
				f.u.ID, ns, "uid-"+ns, `[{"field":"`+blocked+`"}]`)
			if err != nil {
				t.Fatal(err)
			}
			mappings := []any{base, map[string]any{"name": "query", "remotePort": int64(8444)}}
			update := sectionData{UID: "server-uid", ResourceVersion: "37", Fields: map[string]any{"tunnel.frp.remotePorts": mappings}}
			rr := doWithUser(t, f.router, "PUT", "/servers/arena/settings/networking", update, f.u)
			want := 200
			if blocked == "tunnel.frp.remotePorts" {
				want = 403
			}
			if rr.Code != want {
				t.Fatalf("mapping %d want %d %s", rr.Code, want, rr.Body)
			}
			body := putReq{Provider: "frp", Values: map[string]string{"token": "new"}}
			rr = doWithUser(t, f.router, "PUT", "/servers/arena:tunnel-credentials", body, f.u)
			want = 204
			if blocked == "tunnel.credentials" {
				want = 403
			}
			if rr.Code != want {
				t.Fatalf("credential %d want %d %s", rr.Code, want, rr.Body)
			}
		})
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
