package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

// Simulate Kubernetes rejecting a stale write after the dispatch checks.
// Update the tracker directly, since the fake holds its lock in a reactor.
func heartbeatConflict(t *testing.T, k *kube.Client, server *unstructured.Unstructured, verb, scenario string, race func()) *int {
	t.Helper()
	client := k.Dynamic.(*dynamicfake.FakeDynamicClient)
	resource := kube.GVRs["servers"]
	calls := 0
	client.PrependReactor(verb, "gameservers", func(action ktesting.Action) (bool, runtime.Object, error) {
		calls++
		var target *unstructured.Unstructured
		switch a := action.(type) {
		case ktesting.PatchAction:
			target = &unstructured.Unstructured{}
			if err := json.Unmarshal(a.GetPatch(), &target.Object); err != nil {
				t.Fatal(err)
			}
		case ktesting.UpdateAction:
			target = a.GetObject().(*unstructured.Unstructured)
		default:
			t.Fatalf("unexpected server write %T", action)
		}
		wantVersion := "37"
		if calls > 1 {
			wantVersion = "38"
		}
		if target.GetUID() != server.GetUID() || target.GetResourceVersion() != wantVersion {
			t.Fatalf("attempt %d: expected UID %s version %s, got %s version %s", calls, server.GetUID(), wantVersion, target.GetUID(), target.GetResourceVersion())
		}
		if calls == 1 {
			live := server.DeepCopy()
			live.SetResourceVersion("38")
			if err := unstructured.SetNestedField(live.Object, "2026-01-01T12:00:00Z", "status", "agent", "lastHeartbeat"); err != nil {
				t.Fatal(err)
			}
			if scenario == "metadata" {
				live.SetLabels(map[string]string{"changed": "true"})
			}
			if err := client.Tracker().Update(resource, live, live.GetNamespace()); err != nil {
				t.Fatal(err)
			}
			if race != nil {
				race()
			}
		}
		if calls == 1 || scenario == "persistent" {
			return true, nil, apierrors.NewConflict(resource.GroupResource(), server.GetName(), errors.New("server changed"))
		}
		return false, nil, nil
	})
	return &calls
}

func TestSettingsRetryRechecksAuthorityAndObservation(t *testing.T) {
	for _, scenario := range []string{"heartbeat", "metadata", "persistent", "revoked"} {
		t.Run(scenario, func(t *testing.T) {
			f := aliasFixture(t)
			f.persistSource(t)
			calls := heartbeatConflict(t, f.k, f.src, "update", scenario, func() {
				if scenario == "revoked" {
					if err := blockContentAction(t.Context(), f.rt, f.u.ID, "settings.networking.edit"); err != nil {
						t.Fatal(err)
					}
				}
			})
			payload := sectionData{UID: "server-uid", ResourceVersion: "37", Fields: map[string]any{"hostname": "live"}}
			rr := doWithUser(t, f.router, http.MethodPut, "/servers/arena/settings/networking", payload, f.u)
			want, attempts, host := http.StatusConflict, 1, ""
			switch scenario {
			case "heartbeat":
				want, attempts, host = http.StatusOK, 2, "live"
			case "persistent":
				attempts = 2
			}
			if rr.Code != want || *calls != attempts {
				t.Fatalf("write status %d with %d attempts, want %d with %d: %s", rr.Code, *calls, want, attempts, rr.Body)
			}
			stored, err := f.k.GetServer(t.Context(), f.src.GetNamespace(), "arena")
			if err != nil || stored.GetResourceVersion() != "38" || strAt(stored, "spec", "networking", "hostname") != host ||
				strAt(stored, "status", "agent", "lastHeartbeat") != "2026-01-01T12:00:00Z" {
				t.Fatalf("unexpected settings after conflict: %v (%v)", stored, err)
			}
		})
	}
}

func TestTunnelRetryNeverReplaysSecret(t *testing.T) {
	for _, scenario := range []string{"heartbeat", "metadata", "persistent", "revoked", "rotated", "replaced during retry"} {
		t.Run(scenario, func(t *testing.T) {
			f := authenticatedTunnel(t, false)
			typed := f.k.Typed.(*kubefake.Clientset)
			writes := 0
			typed.PrependReactor("patch", "secrets", func(ktesting.Action) (bool, runtime.Object, error) {
				writes++
				return false, nil, nil
			})
			calls := heartbeatConflict(t, f.k, f.gs, "patch", scenario, func() {
				switch scenario {
				case "revoked":
					f.revoke(t)
				case "rotated":
					next := f.secret.DeepCopy()
					next.ResourceVersion = "different"
					if _, err := typed.CoreV1().Secrets(next.Namespace).Update(t.Context(), next, metav1.UpdateOptions{}); err != nil {
						t.Fatal(err)
					}
				}
			})
			replaced := false
			f.k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("get", "gameservers", func(ktesting.Action) (bool, runtime.Object, error) {
				if scenario == "replaced during retry" && *calls == 1 && !replaced {
					replaced = true
					next := f.secret.DeepCopy()
					next.UID = "another-uid"
					if _, err := typed.CoreV1().Secrets(next.Namespace).Update(t.Context(), next, metav1.UpdateOptions{}); err != nil {
						t.Fatal(err)
					}
				}
				return false, nil, nil
			})
			body := putReq{Provider: "frp", Values: map[string]string{"token": "updated"}}
			rr := doWithUser(t, f.r, http.MethodPut, tunnelAccessRoute+"?resourceVersion=37", body, f.caller)
			if scenario == "replaced during retry" && !replaced {
				t.Fatal("did not exercise a credential replacement during reauthorization")
			}
			want, attempts, ref := http.StatusConflict, 1, ""
			switch scenario {
			case "heartbeat":
				want, attempts, ref = http.StatusNoContent, 2, f.secret.Name
			case "persistent":
				attempts = 2
			}
			if rr.Code != want || *calls != attempts || writes != 1 {
				t.Fatalf("got status %d, link attempts %d, key writes %d, want %d, %d, 1", rr.Code, *calls, writes, want, attempts)
			}
			stored, err := f.k.GetServer(t.Context(), f.gs.GetNamespace(), "arena")
			if err != nil || stored.GetResourceVersion() != "38" || strAt(stored, "spec", "networking", "tunnel", "credentialsSecretRef", "name") != ref {
				t.Fatalf("unexpected link after conflict: %v (%v)", stored, err)
			}
		})
	}
}
