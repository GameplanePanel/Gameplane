package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

const redactNS = "gameplane-games"

// redactTemplate is a GameTemplate with one plain field and two password
// fields, one of them required.
func redactTemplate() *unstructured.Unstructured {
	tmpl := templateObj("minecraft", nil)
	testObjectIdentity(tmpl)
	tmpl.Object["spec"] = map[string]any{"image": "game:1", "configSchema": []any{
		map[string]any{"name": "MOTD", "type": "string"},
		map[string]any{"name": "RCON_PASSWORD", "type": "password"},
		map[string]any{"name": "ADMIN_PASSWORD", "type": "password", "required": true},
	}}
	return tmpl
}

func plainConfig() map[string]any {
	return map[string]any{"MOTD": "hello", "RCON_PASSWORD": "s3cret", "ADMIN_PASSWORD": "adm1n"}
}

func serverWithConfig(name string, cfg map[string]any) *unstructured.Unstructured {
	gs := newServerObj(redactNS, name)
	gs.Object["spec"].(map[string]any)["config"] = cfg
	return gs
}

func specConfig(t *testing.T, obj map[string]any) map[string]any {
	t.Helper()
	spec, _ := obj["spec"].(map[string]any)
	cfg, _ := spec["config"].(map[string]any)
	return cfg
}

func configFromBody(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return specConfig(t, obj)
}

func storedConfig(t *testing.T, k *kube.Client, name string) map[string]any {
	t.Helper()
	obj, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(redactNS).Get(t.Context(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get stored %s: %v", name, err)
	}
	cfg, _, _ := unstructured.NestedMap(obj.Object, "spec", "config")
	return cfg
}

func assertNoSecretLeak(t *testing.T, body string) {
	t.Helper()
	for _, secret := range []string{"s3cret", "adm1n", "n3w"} {
		if strings.Contains(body, secret) {
			t.Fatalf("response leaks %q: %s", secret, body)
		}
	}
}

func sameConfig(a, b map[string]any) bool {
	return (len(a) == 0 && len(b) == 0) || reflect.DeepEqual(a, b)
}

func TestRedact_GetAndListHidePasswordValues(t *testing.T) {
	other := serverWithConfig("beta", plainConfig())
	testObjectIdentity(other)
	if err := unstructured.SetNestedField(other.Object, "missing", "spec", "templateRef", "name"); err != nil {
		t.Fatal(err)
	}
	k := fakeKubeClient(redactTemplate(), serverWithConfig("alpha", plainConfig()), other)
	r := adminWorkloadRoutes(t, k)
	want := map[string]any{"MOTD": "hello", "RCON_PASSWORD": configRedactedMarker, "ADMIN_PASSWORD": configRedactedMarker}

	rr := do(t, r, "GET", "/servers/alpha", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("get: %d %s", rr.Code, rr.Body)
	}
	assertNoSecretLeak(t, rr.Body.String())
	if got := configFromBody(t, rr.Body.Bytes()); !reflect.DeepEqual(got, want) {
		t.Fatalf("get config = %v, want %v", got, want)
	}

	rr = do(t, r, "GET", "/servers/", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("list: %d %s", rr.Code, rr.Body)
	}
	assertNoSecretLeak(t, rr.Body.String())
	var list struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil || len(list.Items) != 2 {
		t.Fatalf("list decode: %v %s", err, rr.Body)
	}
	for _, item := range list.Items {
		meta, _ := item["metadata"].(map[string]any)
		name, _ := meta["name"].(string)
		expected := want
		switch name {
		case "alpha":
		case "beta":
			expected = map[string]any{"MOTD": configRedactedMarker, "RCON_PASSWORD": configRedactedMarker, "ADMIN_PASSWORD": configRedactedMarker}
		default:
			t.Fatalf("unexpected list item %q", name)
		}
		if got := specConfig(t, item); !reflect.DeepEqual(got, expected) {
			t.Fatalf("%s list config = %v, want %v", name, got, expected)
		}
		if got := storedConfig(t, k, name); !reflect.DeepEqual(got, plainConfig()) {
			t.Fatalf("%s stored config was modified: %v", name, got)
		}
	}
}

func TestRedact_EmptyPasswordIsNotMasked(t *testing.T) {
	k := fakeKubeClient(redactTemplate(), serverWithConfig("alpha", map[string]any{"MOTD": "hi", "RCON_PASSWORD": ""}))
	rr := do(t, adminWorkloadRoutes(t, k), "GET", "/servers/alpha", nil)
	got := configFromBody(t, rr.Body.Bytes())
	if got["RCON_PASSWORD"] != "" || got["MOTD"] != "hi" {
		t.Fatalf("config = %v, want empty password left empty", got)
	}
}

func TestRedact_UnreadableTemplateFailsClosed(t *testing.T) {
	t.Run("template missing", func(t *testing.T) {
		k := fakeKubeClient(serverWithConfig("alpha", plainConfig()))
		rr := do(t, adminWorkloadRoutes(t, k), "GET", "/servers/alpha", nil)
		if rr.Code != http.StatusOK || len(configFromBody(t, rr.Body.Bytes())) != len(plainConfig()) {
			t.Fatalf("missing catalog response: %d %s", rr.Code, rr.Body)
		}
		assertNoSecretLeak(t, rr.Body.String())
		for key, val := range configFromBody(t, rr.Body.Bytes()) {
			if val != configRedactedMarker {
				t.Fatalf("%s = %v, want marker", key, val)
			}
		}
	})
	t.Run("no templateRef", func(t *testing.T) {
		gs := serverWithConfig("alpha", plainConfig())
		delete(gs.Object["spec"].(map[string]any), "templateRef")
		k := fakeKubeClient(redactTemplate(), gs)
		rr := do(t, adminWorkloadRoutes(t, k), "GET", "/servers/alpha", nil)
		assertNoSecretLeak(t, rr.Body.String())
		if got := configFromBody(t, rr.Body.Bytes()); got["MOTD"] != configRedactedMarker {
			t.Fatalf("MOTD = %v, want marker", got["MOTD"])
		}
	})
}

func updateBody(cfg map[string]any) map[string]any {
	return map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameServer",
		"metadata":   map[string]any{"name": "alpha", "namespace": redactNS, "resourceVersion": "1"},
		"spec":       map[string]any{"templateRef": map[string]any{"name": "minecraft"}, "config": cfg},
	}
}

func TestRedact_UpdateRules(t *testing.T) {
	marker := configRedactedMarker
	cases := []struct {
		name         string
		withTemplate bool
		in           map[string]any
		want         map[string]any
	}{
		{
			name: "marker keeps stored values", withTemplate: true,
			in:   map[string]any{"MOTD": "new", "RCON_PASSWORD": marker, "ADMIN_PASSWORD": marker},
			want: map[string]any{"MOTD": "new", "RCON_PASSWORD": "s3cret", "ADMIN_PASSWORD": "adm1n"},
		},
		{
			name: "different value replaces", withTemplate: true,
			in:   map[string]any{"MOTD": "hello", "RCON_PASSWORD": "n3w", "ADMIN_PASSWORD": marker},
			want: map[string]any{"MOTD": "hello", "RCON_PASSWORD": "n3w", "ADMIN_PASSWORD": "adm1n"},
		},
		{
			name: "empty clears an optional field but not a required one", withTemplate: true,
			in:   map[string]any{"MOTD": "hello", "RCON_PASSWORD": "", "ADMIN_PASSWORD": ""},
			want: map[string]any{"MOTD": "hello", "RCON_PASSWORD": "", "ADMIN_PASSWORD": "adm1n"},
		},
		{
			name: "omitted required password is restored, omitted optional is removed", withTemplate: true,
			in:   map[string]any{"MOTD": "x"},
			want: map[string]any{"MOTD": "x", "ADMIN_PASSWORD": "adm1n"},
		},
		{
			name: "marker on a non-password key restores the stored value", withTemplate: true,
			in:   map[string]any{"MOTD": marker, "RCON_PASSWORD": marker, "ADMIN_PASSWORD": marker},
			want: map[string]any{"MOTD": "hello", "RCON_PASSWORD": "s3cret", "ADMIN_PASSWORD": "adm1n"},
		},
		{
			name: "unreadable template: markers keep every stored value", withTemplate: false,
			in:   map[string]any{"MOTD": marker, "RCON_PASSWORD": marker, "ADMIN_PASSWORD": marker},
			want: plainConfig(),
		},
		{
			name: "unreadable template: new values are not verifiable", withTemplate: false,
			in:   map[string]any{"MOTD": marker, "RCON_PASSWORD": "n3w", "ADMIN_PASSWORD": ""},
			want: plainConfig(),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			objs := []runtime.Object{serverWithConfig("alpha", plainConfig())}
			if tc.withTemplate {
				objs = append(objs, redactTemplate())
			}
			k := fakeKubeClient(objs...)
			rr := do(t, adminWorkloadRoutes(t, k), "PUT", "/servers/alpha", updateBody(tc.in))
			wantCode := http.StatusOK
			if !tc.withTemplate && tc.in["RCON_PASSWORD"] != marker {
				wantCode = http.StatusForbidden
			}
			if rr.Code != wantCode {
				t.Fatalf("put: %d %s", rr.Code, rr.Body)
			}
			assertNoSecretLeak(t, rr.Body.String())
			if got := storedConfig(t, k, "alpha"); !sameConfig(got, tc.want) {
				t.Fatalf("stored config = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRedact_CreateDropsMarkerAndRedactsResponse(t *testing.T) {
	k := fakeKubeClient(redactTemplate())
	r := adminWorkloadRoutes(t, k)
	body := map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameServer",
		"metadata":   map[string]any{"name": "beta"},
		"spec": map[string]any{
			"templateRef": map[string]any{"name": "minecraft"},
			"config":      map[string]any{"MOTD": "hi", "RCON_PASSWORD": "s3cret", "ADMIN_PASSWORD": configRedactedMarker},
		},
	}
	rr := do(t, r, "POST", "/servers/", body)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rr.Code, rr.Body)
	}
	assertNoSecretLeak(t, rr.Body.String())
	if got := configFromBody(t, rr.Body.Bytes()); got["RCON_PASSWORD"] != configRedactedMarker {
		t.Fatalf("response RCON_PASSWORD = %v, want marker", got["RCON_PASSWORD"])
	}
	stored := storedConfig(t, k, "beta")
	if stored["RCON_PASSWORD"] != "s3cret" {
		t.Fatalf("stored RCON_PASSWORD = %v, want s3cret", stored["RCON_PASSWORD"])
	}
	if _, ok := stored["ADMIN_PASSWORD"]; ok {
		t.Fatalf("marker value was stored: %v", stored)
	}
}

func TestRedact_CloneResponseHidesPasswordsButCopiesStoredValues(t *testing.T) {
	k := fakeKubeClient(redactTemplate(), serverWithConfig("alpha", plainConfig()))
	r := adminWorkloadRoutes(t, k)
	rr := do(t, r, "POST", "/servers/alpha:clone", map[string]any{"newName": "beta"})
	if rr.Code != http.StatusOK {
		t.Fatalf("clone: %d %s", rr.Code, rr.Body)
	}
	assertNoSecretLeak(t, rr.Body.String())
	var receipt metav1.PartialObjectMetadata
	if err := json.Unmarshal(rr.Body.Bytes(), &receipt); err != nil || receipt.Name != "beta" ||
		receipt.Namespace != redactNS || receipt.UID != "uid-beta" {
		t.Fatalf("missing clone identity: %v %s", err, rr.Body)
	}
	cfg := configFromBody(t, rr.Body.Bytes())
	if cfg["MOTD"] != "hello" || cfg["RCON_PASSWORD"] != configRedactedMarker || cfg["ADMIN_PASSWORD"] != configRedactedMarker {
		t.Fatalf("unexpected clone projection: %v", cfg)
	}
	if got := storedConfig(t, k, "beta"); !reflect.DeepEqual(got, plainConfig()) {
		t.Fatalf("clone stored config = %v, want the source's values", got)
	}
}

func TestRedact_OwnedServersHidePasswordValues(t *testing.T) {
	gs := serverWithConfig("alpha", plainConfig())
	gs.SetAnnotations(map[string]string{ownerIDAnnotation: "7"})
	testObjectIdentity(gs)
	k := fakeKubeClient(redactTemplate(), gs)
	actor := &auth.User{ID: 7}
	r := fleetRouter(t, clusterTestRegistry(k), actor)
	rr := doWithUser(t, r, "GET", "/users/me/servers", nil, actor)
	if rr.Code != http.StatusOK {
		t.Fatalf("owned: %d %s", rr.Code, rr.Body)
	}
	assertNoSecretLeak(t, rr.Body.String())
	var list struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil || len(list.Items) != 1 {
		t.Fatalf("owned decode: %v %s", err, rr.Body)
	}
	if got := specConfig(t, list.Items[0]); got["RCON_PASSWORD"] != configRedactedMarker || got["MOTD"] != "hello" {
		t.Fatalf("owned config = %v", got)
	}
}

func TestRedact_FleetServersHidePasswordValues(t *testing.T) {
	previous := scope.AllowedNamespaces
	scope.AllowedNamespaces = []string{scope.DefaultNamespace}
	t.Cleanup(func() { scope.AllowedNamespaces = previous })
	gs := fleetObject("GameServer", scope.DefaultNamespace, "alpha", "uid-a")
	gs.Object["spec"] = map[string]any{"templateRef": map[string]any{"name": "minecraft"}, "config": plainConfig()}
	reg := clusterTestRegistry(fleetTestClient(gs, redactTemplate()))
	u := inventoryUser("local", scope.DefaultNamespace, "servers:read")
	rr := inventoryRequest(t, fleetRouter(t, reg, u), u, http.MethodGet, "/fleet/servers")
	if rr.Code != http.StatusOK {
		t.Fatalf("fleet: %d %s", rr.Code, rr.Body)
	}
	assertNoSecretLeak(t, rr.Body.String())
	var result fleetResult[fleetResource]
	if err := json.Unmarshal(rr.Body.Bytes(), &result); err != nil || len(result.Items) != 1 {
		t.Fatalf("fleet decode: %v %s", err, rr.Body)
	}
	if got := specConfig(t, result.Items[0].Resource.Object); got["RCON_PASSWORD"] != configRedactedMarker || got["MOTD"] != "hello" {
		t.Fatalf("fleet config = %v", got)
	}
}

// Preload a finite watch so each test exercises the real server projection
// without sleeping, racing the watcher or leaving an open stream on failure.
func queueServerEvents(k *kube.Client, initial *unstructured.Unstructured, updates ...*unstructured.Unstructured) {
	fw := watch.NewFakeWithChanSize(1+len(updates), false)
	fw.Add(initial)
	for _, next := range updates {
		fw.Modify(next)
	}
	fw.Stop()
	k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependWatchReactor("*", func(a clienttesting.Action) (bool, watch.Interface, error) {
		if a.GetResource() == kube.GVRs["servers"] {
			return true, fw, nil
		}
		return true, watch.NewEmptyWatch(), nil
	})
}

func TestRedact_EventsStreamHidesPasswordValues(t *testing.T) {
	gs := serverWithConfig("alpha", plainConfig())
	testObjectIdentity(gs)
	const lastApplied = "kubectl.kubernetes.io/last-applied-configuration"
	gs.SetAnnotations(map[string]string{lastApplied: `{"spec":{"config":{"OLD_PASSWORD":"historical-secret"}}}`})
	k := fleetTestClient(redactTemplate(), gs)
	queueServerEvents(k, gs)
	r := eventFixture(t, clusterTestRegistry(k), testAdminUser())
	w := do(t, r, http.MethodGet, "/events", nil)
	out := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(out, "data: ") || !strings.Contains(out, "hello") {
		t.Fatalf("missing redacted server frame: %d %s", w.Code, out)
	}
	assertNoSecretLeak(t, out)
	if strings.Contains(out, lastApplied) || strings.Contains(out, "historical-secret") {
		t.Fatalf("event exposed last-applied configuration: %s", out)
	}
	if gs.GetAnnotations()[lastApplied] == "" {
		t.Fatal("watch object's last-applied annotation was mutated in place")
	}
	if !strings.Contains(out, configRedactedMarker) {
		t.Fatalf("frame has no redaction marker: %s", out)
	}
	if got, _, _ := unstructured.NestedString(gs.Object, "spec", "config", "RCON_PASSWORD"); got != "s3cret" {
		t.Fatalf("watch object was mutated in place: %q", got)
	}
}

func TestRedact_UpdateMarkerRestoresStoredValueOnAnyKey(t *testing.T) {
	k := fakeKubeClient(redactTemplate(), serverWithConfig("alpha", plainConfig()))
	in := map[string]any{"MOTD": configRedactedMarker, "RCON_PASSWORD": configRedactedMarker, "ADMIN_PASSWORD": configRedactedMarker}
	rr := do(t, adminWorkloadRoutes(t, k), "PUT", "/servers/alpha", updateBody(in))
	if rr.Code != http.StatusOK {
		t.Fatalf("put: %d %s", rr.Code, rr.Body)
	}
	if got := storedConfig(t, k, "alpha"); !sameConfig(got, plainConfig()) {
		t.Fatalf("stored config = %v, want %v", got, plainConfig())
	}
}

func TestRedact_UpdateMarkerForAbsentStoredKeyIsDropped(t *testing.T) {
	k := fakeKubeClient(redactTemplate(), serverWithConfig("alpha", plainConfig()))
	in := map[string]any{"MOTD": "hello", "EXTRA": configRedactedMarker, "RCON_PASSWORD": configRedactedMarker, "ADMIN_PASSWORD": configRedactedMarker}
	rr := do(t, adminWorkloadRoutes(t, k), "PUT", "/servers/alpha", updateBody(in))
	if rr.Code != http.StatusOK {
		t.Fatalf("put: %d %s", rr.Code, rr.Body)
	}
	got := storedConfig(t, k, "alpha")
	if _, present := got["EXTRA"]; present {
		t.Fatalf("marker for an absent key was stored: %v", got)
	}
	if !sameConfig(got, plainConfig()) {
		t.Fatalf("stored config = %v, want %v", got, plainConfig())
	}
}

func TestRedact_UpdateMarkerPreservesNonStringStoredValue(t *testing.T) {
	stored := map[string]any{
		"MOTD": "hello", "RCON_PASSWORD": "s3cret", "ADMIN_PASSWORD": "adm1n",
		"MAX_PLAYERS": int64(20), "OPS": []any{"a", "b"},
	}
	k := fakeKubeClient(redactTemplate(), serverWithConfig("alpha", stored))
	in := map[string]any{
		"MOTD": "hello", "RCON_PASSWORD": configRedactedMarker, "ADMIN_PASSWORD": configRedactedMarker,
		"MAX_PLAYERS": configRedactedMarker, "OPS": configRedactedMarker,
	}
	rr := do(t, adminWorkloadRoutes(t, k), "PUT", "/servers/alpha", updateBody(in))
	if rr.Code != http.StatusOK {
		t.Fatalf("put: %d %s", rr.Code, rr.Body)
	}
	if got := storedConfig(t, k, "alpha"); !sameConfig(got, stored) {
		t.Fatalf("stored config = %v, want %v", got, stored)
	}
}

// TestRedact_EventsStreamHonoursTemplateChangeBetweenEvents guards against a
// cache outliving one event: a field that becomes password-type after the first
// event must be redacted in the second.
func TestRedact_EventsStreamHonoursTemplateChangeBetweenEvents(t *testing.T) {
	tmpl := redactTemplate()
	tmpl.Object["spec"] = map[string]any{"configSchema": []any{
		map[string]any{"name": "TOKEN", "type": "string"},
	}}
	first := serverWithConfig("alpha", map[string]any{"TOKEN": "tok-first"})
	testObjectIdentity(first)
	next := first.DeepCopy()
	next.SetResourceVersion("2")
	if err := unstructured.SetNestedField(next.Object, "tok-second", "spec", "config", "TOKEN"); err != nil {
		t.Fatal(err)
	}
	k := fleetTestClient(tmpl, first)
	queueServerEvents(k, first, next)
	r := eventFixture(t, clusterTestRegistry(k), testAdminUser())
	w := &deleteOnFlush{ResponseRecorder: httptest.NewRecorder(), afterFirst: func() {
		updated := tmpl.DeepCopy()
		updated.SetResourceVersion("2")
		updated.Object["spec"] = map[string]any{"configSchema": []any{
			map[string]any{"name": "TOKEN", "type": "password"},
		}}
		if _, err := k.Dynamic.Resource(kube.GVRs["templates"]).Update(t.Context(), updated, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(next.GetNamespace()).Update(t.Context(), next, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
	}}
	r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/events", nil))
	frames := strings.Split(strings.TrimSpace(w.Body.String()), "\n\n")
	if w.Code != http.StatusOK || len(frames) != 2 || !strings.Contains(frames[0], "tok-first") ||
		!strings.Contains(frames[1], configRedactedMarker) || strings.Contains(w.Body.String(), "tok-second") {
		t.Fatalf("expected one plaintext frame and one redacted frame: %d %s", w.Code, w.Body)
	}
}
