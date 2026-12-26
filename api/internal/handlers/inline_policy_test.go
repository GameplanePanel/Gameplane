package handlers

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

func TestDecodeResourceKeepsKubernetesIntegersAndChecksEntireBody(t *testing.T) {
	const raw = `{"metadata":{"generation":9007199254740993},"spec":{"retention":{"keepLast":4}}}`
	obj, err := decode(io.NopCloser(strings.NewReader(raw)))
	if err != nil || obj.GetGeneration() != 9007199254740993 {
		t.Fatalf("generation changed during decoding: %v %v", obj, err)
	}
	if n, ok, err := unstructured.NestedInt64(obj.Object, "spec", "retention", "keepLast"); err != nil || !ok || n != 4 {
		t.Fatalf("unchanged integer would imply an unauthorized retention change: %v %v", n, err)
	}
	for _, bad := range []string{raw + " {}", raw + strings.Repeat(" ", maxBodyBytes), "null"} {
		if _, err := decode(io.NopCloser(strings.NewReader(bad))); err == nil {
			t.Fatal("accepted invalid resource body")
		}
	}
}

func inlineTestPlacement(t *testing.T, grants ...string) (*access.Runtime, *auth.User, *kube.Client, *unstructured.Unstructured) {
	t.Helper()
	ctx := t.Context()
	const ns = scope.DefaultNamespace
	store, reg := newTestStore(t), bindingTestRegistry()
	seedRole(t, store, "inline-manager", grants...)
	u := &auth.User{ID: seedUser(t, store, "inline-actor", "inline-manager", "")}
	bindAccountActor(t, store, u, "inline-manager")
	k, _ := reg.Get("local")
	gs := fleetObject("GameServer", ns, "arena", "server-uid")
	gs.SetResourceVersion("37")
	gs.SetGeneration(2)
	gs.Object["spec"] = map[string]any{"templateRef": map[string]any{"name": "game"}}
	template := fleetObject("GameTemplate", "", "game", "template-uid")
	template.SetGeneration(1)
	if _, err := k.Dynamic.Resource(kube.GVRs["templates"]).Create(ctx, template, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Create(ctx, gs, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"approved", "other"} {
		s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, UID: types.UID("uid-" + name), Labels: map[string]string{destinationLabel: "true"}}}
		if _, err := k.Typed.CoreV1().Secrets(ns).Create(ctx, s, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	return &access.Runtime{Registry: reg, Store: store}, u, k, gs
}

func TestInlinePolicyPreviewAndSaveAuthorizeTheSameEffects(t *testing.T) {
	rt, user, k, gs := inlineTestPlacement(t, "servers:read", "servers:write", "schedules:read", "schedules:write", "backups:read", "backups:write")
	prepareRepository(t, k, "approved")
	prepareRepository(t, k, "other")
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	MountResources(r, rt.Registry, rt.Store)
	MountServerSettings(r, rt.Registry, nil)
	const path = "/servers/arena"
	preview := func(action string, value any, want bool) {
		t.Helper()
		in := map[string]any{"expectedUid": "server-uid", "requests": []previewRequest{{Action: action, Operation: access.Projection(action), Value: value}}}
		rr := doWithUser(t, r, http.MethodPost, path+"/access/preview", in, user)
		var d []access.Decision
		if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &d) != nil || len(d) != 1 || (d[0].Status == access.Permitted) != want {
			t.Fatalf("%s %#v preview = %d %s want allowed=%v", action, value, rr.Code, rr.Body, want)
		}
	}
	save := func(next map[string]any, expected int) {
		t.Helper()
		desired := gs.DeepCopy()
		desired.SetAnnotations(map[string]string{access.RecoveryDestinationUID: "forged"})
		if next == nil {
			unstructured.RemoveNestedField(desired.Object, "spec", "backupPolicy")
		} else {
			if err := unstructured.SetNestedMap(desired.Object, next, "spec", "backupPolicy"); err != nil {
				t.Fatal(err)
			}
		}
		rr := doWithUser(t, r, http.MethodPut, path, desired.Object, user)
		if rr.Code != expected {
			t.Fatalf("save %#v = %d %s want %d", next, rr.Code, rr.Body, expected)
		}
		got, err := k.GetServer(t.Context(), gs.GetNamespace(), gs.GetName())
		if err != nil {
			t.Fatal(err)
		}
		if expected == 200 {
			gs = got
			pin := "uid-approved"
			if next == nil {
				pin = ""
			}
			if got.GetAnnotations()[access.RecoveryDestinationUID] != pin {
				t.Fatalf("destination pin %v want %q", got.GetAnnotations(), pin)
			}
		} else if !reflect.DeepEqual(got.Object, gs.Object) {
			t.Fatal("failed request mutated the server")
		}
	}
	policy := map[string]any{"repoRef": map[string]any{"name": "approved", "key": "repo"}, "schedule": "0 1 * * *", "retention": map[string]any{"keepLast": int64(3)}, "powerPolicy": "stop-copy-restart"}
	value := map[string]any{"backupPolicy": policy}
	preview("schedules.create", map[string]any{"backupPolicy": policy, "spec": policy}, false)
	preview("schedules.create", value, true)
	preview("schedules.retention", value, true)
	preview("schedules.edit", value, false)
	save(policy, 200)
	policy["suspend"] = true
	preview("schedules.pause", value, true)
	preview("schedules.edit", value, false)
	save(policy, 200)
	for _, malformed := range []string{"0 24 * * *", "yes no never at all", "*/0 * * * *", "0 * 1 13 *", "TZ=UTC\t*\t*\t*\t*\t*"} {
		policy["schedule"] = malformed
		preview("schedules.edit", value, false)
		save(policy, 403)
	}
	policy["schedule"] = "15 0 3 * * MON"
	preview("schedules.edit", value, true)
	save(policy, 200)
	policy["suspend"] = false
	policy["schedule"] = "0 3 * * *"
	policy["repoRef"] = map[string]any{"name": "other", "key": "repo"}
	preview("schedules.resume", value, false)
	save(policy, 403)
	policy["repoRef"] = map[string]any{"name": "approved", "key": "repo"}
	preview("schedules.resume", value, true)
	preview("schedules.edit", value, true)
	save(policy, 200)
	for name, field := range map[string]any{"retention": map[string]any{"keepLast": -1.0}, "strategy": "volume-snapshot", "suspend": "true", "schedule": "every day", "powerPolicy": "unsafe", "repoRef": map[string]any{"name": "approved", "key": "repo", "namespace": "other"}} {
		old, present := policy[name]
		policy[name] = field
		preview("schedules.edit", value, false)
		save(policy, 403)
		if present {
			policy[name] = old
		} else {
			delete(policy, name)
		}
	}
	secret := k.Typed.CoreV1().Secrets(gs.GetNamespace())
	replacement, err := secret.Get(t.Context(), "approved", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := secret.Delete(t.Context(), replacement.Name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	replacement.UID = "replacement-uid"
	if _, err := secret.Create(t.Context(), replacement, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	policy["schedule"] = "0 4 * * *"
	preview("schedules.edit", value, false)
	save(policy, 403)
	preview("schedules.delete", map[string]any{"backupPolicy": nil}, true)
	save(nil, 200)
}

func TestInlinePolicyProvisioningNeverUsesSourceGrantsOrPins(t *testing.T) {
	const ns = scope.DefaultNamespace
	policy := map[string]any{"repoRef": map[string]any{"name": "approved", "key": "repo"}, "schedule": "0 1 * * *", "retention": map[string]any{"keepHourly": int64(2)}, "powerPolicy": "stop-copy-restart"}
	for _, tc := range []struct {
		name  string
		skip  string
		block string
		allow bool
	}{
		{"authority", "", "", true}, {"no-schedule", "schedules:write", "", false}, {"no-destination-read", "destinations:read", "", false},
		{"no-destination-authority", "destinations:manage", "", false}, {"no-resulting-backup", "backups:write", "", false},
		{"blocked-retention", "", "schedules.retention", false}, {"blocked-power", "", "power.stop", false}, {"blocked-pruning", "", "backups.delete", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			grants := []string{}
			for _, id := range []string{"servers:read", "servers:write", "schedules:read", "schedules:write", "backups:read", "backups:write", "destinations:read", "destinations:manage", "templates:read"} {
				if tc.skip != id {
					grants = append(grants, id)
				}
			}
			rt, u, k, src := inlineTestPlacement(t, grants...)
			prepareRepository(t, k, "approved")
			ctx := auth.WithUser(access.WithRuntime(t.Context(), rt), u)
			if tc.block != "" {
				if _, err := rt.Store.DB.ExecContext(ctx, `INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
                VALUES('future-block',?,'local','local-generation',?,?,'','',?,'[]')`, u.ID, ns, "uid-"+ns, tc.block); err != nil {
					t.Fatal(err)
				}
			}
			// The source owner must not supply an inherited future grant.
			src.SetAnnotations(map[string]string{access.RecoveryDestinationUID: "poison", access.RecoveryServerUID: "server-uid"})
			if err := unstructured.SetNestedMap(src.Object, policy, "spec", "backupPolicy"); err != nil {
				t.Fatal(err)
			}
			b, err := rt.RecoveryBinding(ctx, u.ID, "local", ns, src.GetName(), string(src.GetUID()))
			if err != nil {
				t.Fatal(err)
			}
			ctx = access.WithBinding(ctx, b)
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/servers/arena:clone", nil)
			clone, refused := prepareClone(req, rt.Registry, k, src, "copy", newConfigRuleCache(k), nil)
			if (refused == nil) != tc.allow {
				t.Fatalf("clone accepted=%v, want %v, refusal=%v", refused == nil, tc.allow, refused)
			}
			if tc.allow && (clone.GetAnnotations()[access.RecoveryDestinationUID] != "uid-approved" || clone.GetAnnotations()[access.RecoveryServerUID] != "") {
				t.Fatal("clone reused a source pin")
			}
			r := chi.NewRouter()
			r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
			MountResources(r, rt.Registry, rt.Store)
			desired := fleetObject("GameServer", ns, "copy", "")
			desired.Object["spec"] = src.Object["spec"]
			desired.SetAnnotations(src.GetAnnotations())
			rr := doWithUser(t, r, "POST", "/servers", desired.Object, u)
			want := http.StatusForbidden
			if tc.allow {
				want = http.StatusCreated
			}
			if rr.Code != want {
				t.Fatalf("create = %d %s want %d", rr.Code, rr.Body, want)
			}
			saved, err := k.GetServer(ctx, ns, "copy")
			if tc.allow {
				if err != nil || saved.GetAnnotations()[access.RecoveryDestinationUID] != "uid-approved" || saved.GetAnnotations()[access.RecoveryServerUID] != "" {
					t.Fatalf("unexpected destination identity %v %v", saved, err)
				}
			} else if !apierrors.IsNotFound(err) {
				t.Fatalf("unauthorized policy created a server: %v", err)
			}
		})
	}
}
