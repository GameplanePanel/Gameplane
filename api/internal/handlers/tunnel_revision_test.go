package handlers

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestTunnelCredentialsSettingsRevision(t *testing.T) {
	const (
		header      = "X-Gameplane-Settings-Revision"
		heartbeat   = "2026-01-01T12:00:00Z"
		networking  = "/servers/arena/settings/networking"
		replacement = "replacement-relay.example.test"
	)
	for _, tc := range []struct {
		name                     string
		linked, remove, inFlight bool
		conflict                 string
	}{
		{name: "rotate", linked: true},
		{name: "link"},
		{name: "unlink", linked: true, remove: true},
		{name: "link during heartbeat", inFlight: true},
		{name: "changed FRP recipient", linked: true, conflict: "recipient"},
		{name: "forged proof", conflict: "forge"},
		{name: "unlink without proof", linked: true, remove: true, conflict: "omit"},
		{name: "duplicate version", linked: true, conflict: "duplicate"},
		{name: "missing version with proof", conflict: "missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := authenticatedTunnel(t, tc.linked)
			MountServerSettings(f.r, f.rt.Registry, nil)
			review := doWithUser(t, f.r, http.MethodGet, networking, nil, f.caller)
			proofs := review.Header().Values(header)
			if review.Code != http.StatusOK || len(proofs) != 1 || proofs[0] == "" {
				t.Fatalf("networking review status %d, want 200 with one settings revision", review.Code)
			}

			ns := f.gs.GetNamespace()
			advance := func() {
				t.Helper()
				f.gs.SetResourceVersion("38")
				if err := unstructured.SetNestedField(f.gs.Object, heartbeat, "status", "agent", "lastHeartbeat"); err != nil {
					t.Fatal(err)
				}
				if tc.conflict == "recipient" {
					if err := unstructured.SetNestedField(f.gs.Object, replacement, "spec", "networking", "tunnel", "frp", "serverAddr"); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := f.k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Update(t.Context(), f.gs, metav1.UpdateOptions{}); err != nil {
					t.Fatal(err)
				}
			}

			method := http.MethodPut
			var body io.Reader
			if tc.remove {
				method = http.MethodDelete
			} else {
				raw, err := json.Marshal(putReq{Provider: "frp", Values: map[string]string{"token": "new"}})
				if err != nil {
					t.Fatal(err)
				}
				reader := strings.NewReader(string(raw))
				body = reader
				if tc.inFlight {
					body = &ownerRequestReader{reader: reader, before: advance}
				}
			}
			if !tc.inFlight {
				advance()
			}
			path := tunnelAccessRoute + "?expectedUid=server-uid&resourceVersion=37"
			proof := proofs[0]
			switch tc.conflict {
			case "forge":
				proof = "invalid-" + proof
			case "duplicate":
				path += "&resourceVersion=37"
			case "missing":
				path = strings.TrimSuffix(path, "&resourceVersion=37")
			}
			req := httptest.NewRequestWithContext(auth.WithUser(t.Context(), f.caller), method, path, body)
			if tc.conflict != "omit" {
				req.Header.Add(header, proof)
			}
			rec := httptest.NewRecorder()
			f.r.ServeHTTP(rec, req)

			wantStatus := http.StatusNoContent
			wantLinked := !tc.remove
			if tc.conflict != "" {
				wantStatus = http.StatusConflict
				wantLinked = tc.linked
			}
			if rec.Code != wantStatus {
				t.Errorf("%s returned %d, want %d", method, rec.Code, wantStatus)
			}
			stored, err := f.k.GetServer(t.Context(), ns, "arena")
			if err != nil {
				t.Fatal(err)
			}
			if stored.GetUID() != "server-uid" || stored.GetResourceVersion() != "38" || strAt(stored, "status", "agent", "lastHeartbeat") != heartbeat {
				t.Error("credential request did not retain the latest server identity, version and heartbeat")
			}
			if tc.conflict == "recipient" && strAt(stored, "spec", "networking", "tunnel", "frp", "serverAddr") != replacement {
				t.Error("refused rotation changed the concurrent FRP recipient")
			}
			wantRef := ""
			if wantLinked {
				wantRef = f.secret.Name
			}
			if got := strAt(stored, "spec", "networking", "tunnel", "credentialsSecretRef", "name"); got != wantRef {
				t.Errorf("credentials Secret reference %q, want %q", got, wantRef)
			}
			if tc.conflict != "" {
				f.checkUntouched(t)
				return
			}
			secret, err := f.k.Typed.CoreV1().Secrets(ns).Get(t.Context(), f.secret.Name, metav1.GetOptions{})
			if tc.remove {
				if !apierrors.IsNotFound(err) {
					t.Fatalf("expected owned Secret deletion, got %v", err)
				}
			} else if err != nil || secret.StringData["token"] != "new" {
				t.Fatalf("expected a token patch to the existing owned Secret, err %v", err)
			}
		})
	}
}
