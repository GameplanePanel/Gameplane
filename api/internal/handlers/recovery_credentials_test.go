package handlers

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"
)

// CSI uses the live source spec in addition to the approved volume snapshot.
// A recovery-only role can restore ordinary data but cannot carry unrelated
// live credentials into a server that the recovering actor will own.
func TestCSILiveCredentialCopiesRequireSourceSettings(t *testing.T) {
	for _, tc := range []struct {
		source, omit, block string
		allow               bool
	}{
		{"ordinary", "both", "", true},
		{"empty-password", "both", "", true},
		{"password", "both", "", false},
		{"password", "write", "", true},
		{"password", "", "settings.game.view", false},
		{"password", "", "settings.environment.view", false},
		{"rcon", "both", "", false},
		{"rcon", "write", "", true},
		{"tunnel", "", "", true},
		{"tunnel", "read", "", false},
		{"tunnel", "write", "", false},
		{"tunnel", "", "settings.networking.view", false},
		{"tunnel", "", "tunnelCredentials.replace", false},
		{"tunnel", "", "revoke-at-secret", false},
		{"secret", "", "", true},
		{"secret", "read", "", false},
		{"secret", "write", "", false},
		{"secret", "", "settings.environment.edit", false},
		{"configmap", "", "", true},
		{"configmap", "read", "", false},
		{"configmap", "write", "", false},
		{"configmap", "", "settings.environment.view", false},
	} {
		t.Run(strings.Join([]string{tc.source, tc.omit, tc.block}, "/"), func(t *testing.T) {
			f := aliasFixture(t)
			ctx := t.Context()
			ns := f.src.GetNamespace()
			for _, right := range []string{"read", "write"} {
				if tc.omit == "both" || tc.omit == right {
					if _, err := f.rt.Store.DB.ExecContext(ctx, "DELETE FROM role_permissions WHERE role_name='inline-manager' AND permission=?", "servers:"+right); err != nil {
						t.Fatal(err)
					}
				}
			}
			f.grant(t, "servers:create")
			if _, err := f.rt.Store.DB.ExecContext(ctx, `INSERT INTO server_access_memberships(user_id,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,grants)
    VALUES(?,'local','local-generation',?,?, 'arena','server-uid',?)`, f.u.ID, ns, "uid-"+ns, `[{"action":"server.view"},{"action":"backups.view"},{"action":"backups.download"},{"action":"restores.view"},{"action":"restores.createNew"}]`); err != nil {
				t.Fatal(err)
			}
			revoked := false
			if tc.block != "" && tc.block != "revoke-at-secret" {
				if err := blockContentAction(ctx, f.rt, f.u.ID, tc.block); err != nil {
					t.Fatal(err)
				}
			}
			spec := f.src.Object["spec"].(map[string]any)
			switch tc.source {
			case "ordinary", "empty-password", "password", "rcon":
				field := map[string]any{"name": "SETTING", "type": "password"}
				value := "private-value"
				if tc.source == "ordinary" || tc.source == "rcon" {
					field["type"] = "string"
				}
				if tc.source == "rcon" {
					_ = unstructured.SetNestedField(f.tmpl.Object, "SETTING", "spec", "rcon", "passwordEnv")
				}
				if tc.source == "empty-password" {
					value = ""
				}
				_ = unstructured.SetNestedSlice(f.tmpl.Object, []any{field}, "spec", "configSchema")
				f.saveTemplate(t)
				spec["config"] = map[string]any{"SETTING": value}
			case "tunnel", "secret", "configmap":
				kind, key := "Secret", "secretKeyRef"
				if tc.source == "configmap" {
					kind, key = "ConfigMap", "configMapKeyRef"
				}
				ref := ownedServerInput(kind, "server-input", f.src)
				ref.SetUID("owned-input")
				ref.SetResourceVersion("1")
				gvr := schema.GroupVersionResource{Version: "v1", Resource: strings.ToLower(kind) + "s"}
				if _, err := f.k.Dynamic.Resource(gvr).Namespace(ns).Create(ctx, ref, metav1.CreateOptions{}); err != nil {
					t.Fatal(err)
				}
				if tc.source == "tunnel" {
					_ = unstructured.SetNestedField(f.src.Object, ref.GetName(), "spec", "networking", "tunnel", "credentialsSecretRef", "name")
				} else {
					spec["env"] = []any{map[string]any{"name": "INPUT", "valueFrom": map[string]any{key: map[string]any{"name": ref.GetName(), "key": "value"}}}}
				}
			}
			f.persistSource(t)
			backup := admissionBackup(t, f.k, f.src, "volume-snapshot")
			job := fleetObject("Restore", ns, "recover", "")
			job.Object["spec"] = map[string]any{"serverRef": map[string]any{"name": "copy"}, "backupRef": map[string]any{"name": backup.GetName()}}
			preview := previewRequest{Action: "restores.createNew", Operation: recoveryOp("POST", "/restores"), Resource: &previewResource{Name: backup.GetName(), UID: string(backup.GetUID())}, Value: job.Object}
			rr := doWithUserContext(ctx, t, f.router, "POST", "/servers/arena/access/preview", map[string]any{"requests": []previewRequest{preview}}, f.u)
			var decisions []access.Decision
			if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &decisions) != nil || len(decisions) != 1 || (decisions[0].Status == access.Permitted) != (tc.allow || tc.block == "revoke-at-secret") || strings.Contains(rr.Body.String(), "private-value") {
				t.Fatalf("preview %d %s", rr.Code, rr.Body)
			}
			if tc.block == "revoke-at-secret" {
				f.k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("get", "secrets", func(clienttesting.Action) (bool, runtime.Object, error) {
					if !revoked {
						revoked = true
						if err := blockContentAction(ctx, f.rt, f.u.ID, "tunnelCredentials.replace"); err != nil {
							t.Fatal(err)
						}
					}
					return false, nil, nil
				})
			}
			rr = doWithUserContext(ctx, t, f.router, "POST", "/restores", job, f.u)
			want := http.StatusForbidden
			if tc.allow {
				want = http.StatusCreated
			}
			if rr.Code != want || strings.Contains(rr.Body.String(), "private-value") || tc.block == "revoke-at-secret" && !revoked {
				t.Fatalf("restore %d want %d %s", rr.Code, want, rr.Body)
			}
			if !tc.allow {
				for _, act := range f.k.Dynamic.(*dynamicfake.FakeDynamicClient).Actions() {
					if act.Matches("create", "restores") {
						t.Fatal("unauthorized restore reached storage")
					}
				}
			}
		})
	}
}
