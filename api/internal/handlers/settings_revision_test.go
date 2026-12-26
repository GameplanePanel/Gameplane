package handlers

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestSettingsRevisionGuardsConcurrentWrites(t *testing.T) {
	const (
		header  = "X-Gameplane-Settings-Revision"
		initial = "2026-01-01T12:00:00Z"
		newer   = "2026-01-01T12:00:01Z"
	)
	set := func(t *testing.T, obj *unstructured.Unstructured, value any, path ...string) {
		t.Helper()
		if err := unstructured.SetNestedField(obj.Object, value, path...); err != nil {
			t.Fatal(err)
		}
	}
	type edit func(*testing.T, *initialContentFixture)
	also := func(value any, path ...string) edit {
		return func(t *testing.T, f *initialContentFixture) {
			set(t, f.src, value, path...)
		}
	}
	advance := func(stamp string, edits ...edit) edit {
		return func(t *testing.T, f *initialContentFixture) {
			f.src.SetResourceVersion("38")
			if stamp == "" {
				unstructured.RemoveNestedField(f.src.Object, "status", "agent", "lastHeartbeat")
			} else {
				set(t, f.src, stamp, "status", "agent", "lastHeartbeat")
			}
			for _, change := range edits {
				change(t, f)
			}
			f.persistSource(t)
		}
	}
	templateChange := func(t *testing.T, f *initialContentFixture) {
		set(t, f.tmpl, "different-image", "spec", "image")
		f.saveTemplate(t)
	}
	managedFields := []any{map[string]any{
		"manager": "agent", "operation": "Update", "apiVersion": "gameplane.local/v1alpha1",
	}}
	cases := []struct {
		name      string
		both      bool
		allow     bool
		firstBeat bool
		inFlight  bool
		token     string
		change    edit
	}{
		{name: "unchanged", both: true, allow: true},
		{name: "exact version without token", both: true, token: "omit", allow: true},
		{name: "newer heartbeat", both: true, change: advance(newer), allow: true},
		{name: "first heartbeat", firstBeat: true, change: advance(newer), allow: true},
		{name: "heartbeat during body read", both: true, inFlight: true, change: advance(newer), allow: true},
		{name: "managed fields and heartbeat", change: advance(newer, also(managedFields, "metadata", "managedFields")), allow: true},
		{name: "unchanged timestamp", change: advance(initial)},
		{name: "same instant with offset", change: advance("2026-01-01T13:00:00+01:00")},
		{name: "older timestamp", change: advance("2026-01-01T11:59:59Z")},
		{name: "malformed timestamp", change: advance("invalid")},
		{name: "removed timestamp", change: advance("")},
		{name: "forged at exact version", both: true, token: "forge"},
		{name: "duplicate at exact version", token: "duplicate"},
		{name: "stale version without token", token: "omit", change: advance(newer)},
		{name: "phase and heartbeat", change: advance(newer, also("Restarting", "status", "phase"))},
		{name: "label and heartbeat", change: advance(newer, also("edited", "metadata", "labels", "revision"))},
		{name: "spec and heartbeat", both: true, change: advance(newer, also("concurrent", "spec", "networking", "hostname"))},
		{name: "changed template at exact version", both: true, change: templateChange},
	}
	for _, surface := range []struct {
		name, route string
		full        bool
	}{
		{"networking", "/servers/arena/settings/networking", false},
		{"server", "/servers/arena", true},
	} {
		for _, tc := range cases {
			if surface.full && !tc.both {
				continue
			}
			t.Run(surface.name+"/"+tc.name, func(t *testing.T) {
				f := aliasFixture(t)
				if tc.firstBeat {
					unstructured.RemoveNestedField(f.src.Object, "status", "agent", "lastHeartbeat")
				} else {
					set(t, f.src, initial, "status", "agent", "lastHeartbeat")
				}
				f.persistSource(t)
				review := doWithUser(t, f.router, http.MethodGet, surface.route, nil, f.u)
				tokens := review.Header().Values(header)
				if review.Code != http.StatusOK || len(tokens) != 1 || strings.TrimSpace(tokens[0]) == "" {
					t.Fatalf("review status %d, expected 200 and a single nonempty revision", review.Code)
				}

				// Form the PUT from the reviewed version before any concurrent edit.
				var payload any = sectionData{UID: "server-uid", ResourceVersion: "37", Fields: map[string]any{"hostname": "live"}}
				if surface.full {
					desired := f.src.DeepCopy()
					set(t, desired, "live", "spec", "networking", "hostname")
					payload = desired
				}
				raw, err := json.Marshal(payload)
				if err != nil {
					t.Fatal(err)
				}
				latest := f.src.DeepCopy()
				applyEdit := func() {
					tc.change(t, f)
					latest = f.src.DeepCopy()
				}
				var body io.Reader = bytes.NewReader(raw)
				if tc.inFlight {
					body = &ownerRequestReader{reader: strings.NewReader(string(raw)), before: applyEdit}
				} else if tc.change != nil {
					applyEdit()
				}

				req := httptest.NewRequestWithContext(auth.WithUser(t.Context(), f.u), http.MethodPut, surface.route, body)
				switch tc.token {
				case "omit":
					// Older clients rely on the exact resource version.
				case "forge":
					forged := []byte(tokens[0])
					i := len(forged) * 3 / 4
					if forged[i] == 'a' {
						forged[i] = 'b'
					} else {
						forged[i] = 'a'
					}
					req.Header.Add(header, string(forged))
				case "duplicate":
					req.Header.Add(header, tokens[0])
					req.Header.Add(header, tokens[0])
				default:
					req.Header.Add(header, tokens[0])
				}
				rec := httptest.NewRecorder()
				f.router.ServeHTTP(rec, req)
				if tc.inFlight && latest.GetResourceVersion() != "38" {
					t.Fatal("the request never read the body and triggered the heartbeat")
				}
				wantStatus := http.StatusConflict
				wantHost := strAt(latest, "spec", "networking", "hostname")
				if tc.allow {
					wantStatus = http.StatusOK
					wantHost = "live"
				}
				if rec.Code != wantStatus {
					t.Errorf("PUT status %d, want %d", rec.Code, wantStatus)
				}
				stored, err := f.k.GetServer(t.Context(), f.src.GetNamespace(), "arena")
				if err != nil {
					t.Fatal(err)
				}
				if got := strAt(stored, "spec", "networking", "hostname"); got != wantHost {
					t.Errorf("stored hostname %q, want %q", got, wantHost)
				}
				if got, want := stored.GetResourceVersion(), latest.GetResourceVersion(); got != want {
					t.Errorf("stored resource version %q, want %q", got, want)
				}
				if got, want := strAt(stored, "status", "agent", "lastHeartbeat"), strAt(latest, "status", "agent", "lastHeartbeat"); got != want {
					t.Errorf("stored heartbeat %q, want %q", got, want)
				}
			})
		}
	}
}
