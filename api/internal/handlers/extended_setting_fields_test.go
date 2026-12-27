package handlers

import (
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func relayTestCertificate(t *testing.T) string {
	t.Helper()
	server := httptest.NewTLSServer(http.NotFoundHandler())
	defer server.Close()
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
}

func TestExtendedSettingValues(t *testing.T) {
	cert := relayTestCertificate(t)
	digest := strings.Repeat("a0", 32)
	maximum := strings.Repeat("ns1.", 62) + "local/" + strings.Repeat("L", 63)
	for _, tc := range []struct {
		field          string
		valid, invalid []any
	}{
		{"terminationGracePeriodSeconds", []any{int64(1), float64(600)}, []any{int64(-1), int64(0), 0.5, 4.1, int64(601), "30", true}},
		{"loadBalancerClass", []any{"example.com/Cloud_v2", "local", maximum}, []any{"", "Upper/invalid", "nested/a/b", "bad /class", "x" + maximum, strings.Repeat("a", 64), int64(21)}},
		{"tunnel.frp.caCertificate", []any{cert, cert + "\r\n" + cert, strings.ReplaceAll(cert, "\n", "\r\n")}, []any{
			"", "secret", cert + "malformed", "not a PEM\n" + cert, cert + "-----BEGIN PRIVATE KEY-----", cert + strings.Repeat(" ", 16384),
			"-----BEGIN CERTIFICATE-----\nAQID\n-----END CERTIFICATE-----\n" + cert, "-----BEGIN CERTIFICATE-----\n" + cert,
			strings.Replace(cert, "-----\n", "-----\nPassword: private\n\n", 1), true,
		}},
		{"templateRollout", []any{map[string]any{}, map[string]any{"policy": "Automatic"}, map[string]any{"policy": "OnRequest", "requestedRevision": digest}}, []any{
			"OnRequest", map[string]any{"policy": "automatic"}, map[string]any{"requestedRevision": strings.ToUpper(digest)},
			map[string]any{"requestedRevision": digest + "a"}, map[string]any{"requestedRevision": digest[1:]}, map[string]any{"policy": nil}, map[string]any{"desired": digest},
		}},
	} {
		t.Run(tc.field, func(t *testing.T) {
			section := "networking"
			check := func(v any) bool { return validNetworkingSetting(nil, tc.field, v) }
			switch tc.field {
			case "terminationGracePeriodSeconds":
				section = "lifecycle"
				check = func(v any) bool { return validLifecycleSetting(tc.field, v) }
			case "templateRollout":
				section = "version"
				check = validTemplateRollout
			}
			if !check(nil) {
				t.Fatal("reset must be allowed")
			}
			for _, values := range []struct {
				ok   bool
				list []any
			}{{true, tc.valid}, {false, tc.invalid}} {
				for i, value := range values.list {
					gs := &unstructured.Unstructured{Object: map[string]any{}}
					if err := unstructured.SetNestedField(gs.Object, value, fieldPath(section, tc.field)...); err != nil {
						t.Fatal(err)
					}
					if check(value) != values.ok || validInitialOverrides(gs) != values.ok {
						t.Errorf("case %d (%T): typed and provisioning checks must both allow=%t", i, value, values.ok)
					}
				}
			}
		})
	}
}

// Start without fleet read, fleet write or permission to see the adjacent field.
// Even the rollout editor must work without a template game-version catalog.
func TestExtendedSettingsRequireTheirOwnField(t *testing.T) {
	digest := strings.Repeat("ab", 32)
	cert := relayTestCertificate(t)
	for _, tc := range []struct {
		section, field, kind, sibling string
		value, hidden, guess          any
	}{
		{"version", "templateRollout", "json", "version", map[string]any{"policy": "OnRequest", "requestedRevision": digest}, "1.2", "1.3"},
		{"lifecycle", "terminationGracePeriodSeconds", "integer", "stopGracePeriodSeconds", int64(600), int64(15), int64(17)},
		{"networking", "loadBalancerClass", "string", "addressPool", "cloud.local/balancer", "pool-a", "pool-b"},
		{"networking", "tunnel.frp.caCertificate", "string", "tunnel.frp.serverAddr", cert, "relay.example.org", "relay.example.com"},
	} {
		t.Run(tc.field, func(t *testing.T) {
			rt, u, k, gs := inlineTestPlacement(t)
			ctx := t.Context()
			ns := gs.GetNamespace()
			servers := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns)
			path, other := fieldPath(tc.section, tc.field), fieldPath(tc.section, tc.sibling)
			if err := unstructured.SetNestedField(gs.Object, tc.hidden, other...); err != nil {
				t.Fatal(err)
			}
			if tc.field == "templateRollout" {
				if err := unstructured.SetNestedField(gs.Object, digest, "status", "templateRevision", "desired"); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := servers.Update(ctx, gs, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			sel := sa.Selector{Field: tc.field}
			action := "settings." + tc.section + ".edit"
			grants, err := json.Marshal([]sa.Grant{{Action: "server.view"}, {Action: "settings." + tc.section + ".view", Selectors: []sa.Selector{sel}}, {Action: action, Selectors: []sa.Selector{sel}}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = rt.Store.DB.ExecContext(ctx, `INSERT INTO server_access_memberships
  (user_id,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,grants)
  VALUES(?,'local','local-generation',?,?,'arena','server-uid',?)`, u.ID, ns, "uid-"+ns, string(grants)); err != nil {
				t.Fatal(err)
			}
			r := contentRouter(rt, u)
			MountResources(r, rt.Registry, rt.Store)
			MountServerSettings(r, rt.Registry, nil)
			const url = "/servers/arena"
			settings := url + "/settings/" + tc.section
			read := func(editable bool, want any) {
				t.Helper()
				rr := do(t, r, "GET", settings, nil)
				var out sectionData
				if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &out) != nil || len(out.Controls) != 1 || len(out.Fields) != 1 ||
					out.Controls[tc.field].Kind != tc.kind || out.Controls[tc.field].Editable != editable || !sameJSON(out.Fields[tc.field], want) {
					t.Fatalf("wrong field response: %d %s", rr.Code, rr.Body)
				}
				if tc.field == "templateRollout" && out.Controls[tc.field].DesiredTemplateRevision != digest {
					t.Fatal("missing installed digest")
				}
			}
			preview := func(allow bool) {
				t.Helper()
				p := previewRequest{Action: action, Selector: sel, Operation: sa.Operation{Transport: "HTTP", Name: "PUT /servers/{name}/settings/" + tc.section}, Value: tc.value}
				rr := do(t, r, "POST", url+"/access/preview", map[string]any{"requests": []previewRequest{p}})
				var decisions []access.Decision
				if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &decisions) != nil || len(decisions) != 1 || (decisions[0].Status == access.Permitted) != allow {
					t.Fatalf("preview allow=%t: %d %s", allow, rr.Code, rr.Body)
				}
			}
			sectionPut := func(value any, want int) {
				t.Helper()
				update := sectionData{UID: "server-uid", ResourceVersion: "37", Fields: map[string]any{tc.field: value}}
				if rr := do(t, r, "PUT", settings, update); rr.Code != want {
					t.Fatalf("typed save: %d %s, want %d", rr.Code, rr.Body, want)
				}
			}
			rawPut := func(value, guess any, want int) {
				t.Helper()
				next := gs.DeepCopy()
				unstructured.RemoveNestedField(next.Object, other...)
				if guess != nil {
					if err := unstructured.SetNestedField(next.Object, guess, other...); err != nil {
						t.Fatal(err)
					}
				}
				if err := unstructured.SetNestedField(next.Object, value, path...); err != nil {
					t.Fatal(err)
				}
				if rr := do(t, r, "PUT", url, next); rr.Code != want {
					t.Fatalf("whole server save: %d %s, want %d", rr.Code, rr.Body, want)
				}
			}
			read(true, nil)
			preview(true)
			sectionPut(tc.value, 200)
			read(true, tc.value)
			sectionPut(nil, 200)
			read(true, nil)
			// The generic PUT independently requires servers:write. That
			// permission alone cannot read the sibling or bypass a Block.
			rawPut(tc.value, nil, 403)
			if _, err := rt.Store.DB.ExecContext(ctx, "INSERT INTO role_permissions(role_name, permission) VALUES (?, 'servers:write')", u.Role); err != nil {
				t.Fatal(err)
			}
			rawPut(tc.value, tc.hidden, 403)
			rawPut(tc.value, tc.guess, 403)
			rawPut(tc.value, nil, 200)
			read(true, tc.value)
			sectionPut(nil, 200)
			blocked, err := json.Marshal([]sa.Selector{sel})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = rt.Store.DB.ExecContext(ctx, `INSERT INTO access_blocks (id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
  VALUES('stop-setting',?,'local','local-generation',?,?,'arena','server-uid',?,?)`, u.ID, ns, "uid-"+ns, action, string(blocked)); err != nil {
				t.Fatal(err)
			}
			read(false, nil)
			preview(false)
			sectionPut(tc.value, 403)
			rawPut(tc.value, nil, 403)
			latest, err := k.GetServer(ctx, ns, "arena")
			if err != nil {
				t.Fatal(err)
			}
			hidden, _, err := unstructured.NestedFieldNoCopy(latest.Object, other...)
			if err != nil || !sameJSON(hidden, tc.hidden) {
				t.Fatal("hidden sibling overwritten")
			}
			if _, found, err := unstructured.NestedFieldNoCopy(latest.Object, path...); err != nil || found {
				t.Fatal("blocked write reached server")
			}
		})
	}
}

func TestRolloutRequestMatchesCurrentServerAndPolicy(t *testing.T) {
	installed := strings.Repeat("a", 64)
	obj := &unstructured.Unstructured{Object: map[string]any{"status": map[string]any{"templateRevision": map[string]any{"desired": installed}}}}
	for _, tc := range []struct {
		policy, digest string
		want           bool
	}{
		{"OnRequest", installed, true}, {"OnRequest", strings.Repeat("b", 64), false}, {"Automatic", installed, false},
	} {
		if validRolloutChange(obj, map[string]any{"policy": tc.policy, "requestedRevision": tc.digest}) != tc.want {
			t.Errorf("unexpected rollout decision for %s %q", tc.policy, tc.digest)
		}
	}
	if !validRolloutChange(obj, nil) || !validRolloutChange(obj, map[string]any{"policy": "Automatic"}) {
		t.Fatal("reset and automatic rollout must remain available")
	}
}

func TestActiveUnlinkedTunnelCannotChangeTrustBeforeDisable(t *testing.T) {
	f := resourceDefaultsFixture(t)
	if err := unstructured.SetNestedMap(f.src.Object, map[string]any{"enabled": true, "provider": "frp", "frp": map[string]any{"serverAddr": "relay.example.org"}}, "spec", "networking", "tunnel"); err != nil {
		t.Fatal(err)
	}
	f.persistSource(t)
	const url = "/servers/arena/settings/networking"
	fields := sectionData{UID: "server-uid", ResourceVersion: "37", Fields: map[string]any{"tunnel.frp.caCertificate": relayTestCertificate(t)}}
	if rr := doWithUser(t, f.router, "PUT", url, fields, f.u); rr.Code != 403 {
		t.Fatalf("changed active trust roots: %d", rr.Code)
	}
	fields.Fields = map[string]any{"tunnel.enabled": false}
	if rr := doWithUser(t, f.router, "PUT", url, fields, f.u); rr.Code != 200 {
		t.Fatalf("could not disable an incomplete tunnel: %d %s", rr.Code, rr.Body)
	}
}

func TestRelayTrustIsBoundToCredentials(t *testing.T) {
	f := resourceDefaultsFixture(t)
	const field = "tunnel.frp.caCertificate"
	path := fieldPath("networking", field)
	cert := relayTestCertificate(t)
	tunnel := map[string]any{"provider": "frp", "credentialsSecretRef": map[string]any{"name": "arena-tunnel-auth"}, "frp": map[string]any{
		"serverAddr": "relay.example.org", "caCertificate": cert,
	}}
	if err := unstructured.SetNestedMap(f.src.Object, tunnel, "spec", "networking", "tunnel"); err != nil {
		t.Fatal(err)
	}
	f.persistSource(t)
	if !tunnelMatchesRecipient(f.src, "frp") {
		t.Fatal("trusted recipient is unavailable")
	}
	const url = "/servers/arena/settings/networking"
	rr := doWithUser(t, f.router, "GET", url, nil, f.u)
	var out sectionData
	if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &out) != nil || out.Fields[field] != cert || out.Controls[field].Editable {
		t.Fatal("linked certificate must be read-only")
	}
	for _, value := range []any{nil, cert + cert} {
		update := sectionData{UID: "server-uid", ResourceVersion: "37", Fields: map[string]any{field: value}}
		if res := doWithUser(t, f.router, "PUT", url, update, f.u); res.Code != 403 {
			t.Fatalf("typed rebind returned %d", res.Code)
		}
		desired := f.src.DeepCopy()
		if value == nil {
			unstructured.RemoveNestedField(desired.Object, path...)
		} else if err := unstructured.SetNestedField(desired.Object, value, path...); err != nil {
			t.Fatal(err)
		}
		if res := doWithUser(t, f.router, "PUT", "/servers/arena", desired, f.u); res.Code != 403 {
			t.Fatalf("raw rebind returned %d", res.Code)
		}
	}
	const secret = "PRIVATE KEY FROM AN OLD MANIFEST"
	if err := unstructured.SetNestedField(f.src.Object, cert+secret, path...); err != nil {
		t.Fatal(err)
	}
	f.persistSource(t)
	if savedTunnelProvider(f.src) != "" {
		t.Fatal("malformed bundle would admit a new credential")
	}
	for _, endpoint := range []string{url, "/servers/arena"} {
		rr := doWithUser(t, f.router, "GET", endpoint, nil, f.u)
		if rr.Code != 200 || strings.Contains(rr.Body.String(), secret) {
			t.Errorf("malformed bundle must be redacted at %s (status %d)", endpoint, rr.Code)
		}
	}
}
