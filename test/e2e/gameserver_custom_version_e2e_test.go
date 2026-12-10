//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

// TestGameServer_CustomVersion proves spec 050 against a real cluster: a
// GameServer.spec.customVersion selection resolves through the template's
// customVersion rule into the game container's image and env and its own
// cmods- mod volume, and switching between custom versions, a catalog
// entry and back re-renders the StatefulSet and rolls out each time. The
// first custom version's mod claim is reused when the server returns to
// it. Zero API logins: operator bucket.
func TestGameServer_CustomVersion(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	tmplName := "e2e-customver-tmpl"
	ns := "gameplane-games"
	gsName := "e2e-customver-gs"

	// Busybox template shaped like minecraft-java: one catalog entry plus a
	// customVersion rule whose image ranges pick busybox:1.36 below 2.0 and
	// busybox:1.38.0 from 2.0 on.
	tmpl := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameTemplate",
		"metadata":   map[string]any{"name": tmplName},
		"spec": map[string]any{
			"displayName": "E2E custom version",
			"game":        "busybox",
			"version":     "1",
			"image":       "busybox:1.36",
			"command":     []any{"sh", "-c", "sleep 100000"},
			"ports": []any{
				map[string]any{"name": "noop", "containerPort": int64(12345), "advertise": true, "protocol": "TCP"},
			},
			"versions": []any{
				map[string]any{
					"id": "alpha", "displayName": "Alpha", "image": "busybox:1.36",
					"default": true, "loader": "forge",
					"env": []any{map[string]any{"name": "CHANNEL", "value": "alpha"}},
				},
			},
			"customVersion": map[string]any{
				"displayName": "Custom version",
				"placeholder": "1.7.10",
				"pattern":     `^[0-9]+\.[0-9]+(\.[0-9]+)?$`,
				"versionEnv":  "GAME_VERSION",
				"loaders": []any{
					map[string]any{
						"loader": "forge", "displayName": "Forge",
						"env": []any{map[string]any{"name": "LOADER", "value": "FORGE"}},
					},
				},
				"images": []any{
					map[string]any{"below": "2.0", "image": "busybox:1.36"},
					map[string]any{"image": "busybox:1.38.0"},
				},
			},
			"capabilities": map[string]any{
				"mods": map[string]any{
					"loaders": map[string]any{
						"forge": map[string]any{"path": "mods", "extensions": []any{".jar"}},
					},
				},
			},
		},
	}}
	if _, err := envInstance.Dyn.Resource(gameTemplateGVR).
		Create(ctx, tmpl, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
		t.Fatalf("create template: %v", err)
	}
	t.Cleanup(func() {
		_ = envInstance.Dyn.Resource(gameTemplateGVR).
			Delete(context.Background(), tmplName, metav1.DeleteOptions{})
	})

	gs := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameServer",
		"metadata":   map[string]any{"name": gsName, "namespace": ns},
		"spec": map[string]any{
			"templateRef":   map[string]any{"name": tmplName},
			"customVersion": map[string]any{"version": "1.7.10", "loader": "forge"},
		},
	}}
	if _, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns).
		Create(ctx, gs, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
		t.Fatalf("create gameserver: %v", err)
	}
	t.Cleanup(func() {
		_ = envInstance.Dyn.Resource(gameServerGVR).Namespace(ns).
			Delete(context.Background(), gsName, metav1.DeleteOptions{})
	})

	// expect waits until the StatefulSet's game container runs image with
	// the given env and mounts a mod claim whose name starts with
	// claimPrefix, then until the rollout converges (the pod runs the new
	// revision and is ready) and the claim is bound. It returns the claim.
	expect := func(step, image string, env map[string]string, claimPrefix string) string {
		t.Helper()
		// A context of its own, so contextcheck does not ask the ctx-less
		// helpers below for the test's ctx.
		stepCtx := context.Background()
		claim := ""
		envInstance.Eventually(t, 90*time.Second, func() (bool, string) {
			ss, err := envInstance.K8s.AppsV1().StatefulSets(ns).Get(stepCtx, gsName, metav1.GetOptions{})
			if err != nil {
				return false, step + ": statefulset: " + err.Error()
			}
			img, got, c := gameContainerOf(ss)
			if img != image {
				return false, step + ": image=" + img + ", want " + image
			}
			for k, v := range env {
				if got[k] != v {
					return false, step + ": " + k + "=" + got[k] + ", want " + v
				}
			}
			if !strings.HasPrefix(c, claimPrefix) {
				return false, step + ": mod claim=" + c + ", want prefix " + claimPrefix
			}
			claim = c
			return true, ""
		})
		waitStatefulSetReplicas(t, ns, gsName, 1, 120*time.Second)
		// The rollout converged: the one pod runs the new revision and is ready.
		envInstance.Eventually(t, 180*time.Second, func() (bool, string) {
			ss, err := envInstance.K8s.AppsV1().StatefulSets(ns).Get(stepCtx, gsName, metav1.GetOptions{})
			if err != nil {
				return false, step + ": statefulset: " + err.Error()
			}
			st := ss.Status
			if st.ObservedGeneration < ss.Generation || st.UpdateRevision == "" ||
				st.CurrentRevision != st.UpdateRevision || st.UpdatedReplicas != 1 || st.ReadyReplicas != 1 {
				return false, fmt.Sprintf("%s: rollout gen=%d/%d revision=%s/%s updated=%d ready=%d", step,
					st.ObservedGeneration, ss.Generation, st.CurrentRevision, st.UpdateRevision, st.UpdatedReplicas, st.ReadyReplicas)
			}
			return true, ""
		})
		waitPVCBound(t, ns, claim, 120*time.Second)
		return claim
	}
	patch := func(step, body string) {
		t.Helper()
		if _, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns).
			Patch(ctx, gsName, types.MergePatchType, []byte(body), metav1.PatchOptions{}); err != nil {
			t.Fatalf("%s: patch: %v", step, err)
		}
	}

	// 1. Custom 1.7.10 + Forge: image from the "below 2.0" range, the
	// loader env then GAME_VERSION, and a cmods- claim of its own.
	first := expect("custom 1.7.10", "busybox:1.36",
		map[string]string{"LOADER": "FORGE", "GAME_VERSION": "1.7.10"},
		gsName+"-cmods-1-7-10-forge-")

	// 2. Another custom version: the open range's image and a new claim.
	patch("custom 3.1", `{"spec":{"customVersion":{"version":"3.1","loader":"forge"}}}`)
	second := expect("custom 3.1", "busybox:1.38.0",
		map[string]string{"LOADER": "FORGE", "GAME_VERSION": "3.1"},
		gsName+"-cmods-3-1-forge-")
	if second == first {
		t.Fatalf("custom 3.1 reuses the 1.7.10 mod claim %s", first)
	}

	// 3. Catalog entry, the way Settings does it: customVersion cleared and
	// spec.version set in one patch. The catalog entry's mods-<id> claim.
	patch("catalog alpha", `{"spec":{"customVersion":null,"version":"alpha"}}`)
	expect("catalog alpha", "busybox:1.36",
		map[string]string{"CHANNEL": "alpha"}, gsName+"-mods-alpha")

	// 4. Back to custom 1.7.10: the first claim, with its mods, comes back.
	patch("back to 1.7.10", `{"spec":{"version":null,"customVersion":{"version":"1.7.10","loader":"forge"}}}`)
	if again := expect("back to 1.7.10", "busybox:1.36",
		map[string]string{"LOADER": "FORGE", "GAME_VERSION": "1.7.10"},
		gsName+"-cmods-1-7-10-forge-"); again != first {
		t.Fatalf("back on 1.7.10 the mod claim is %s, want the first one %s", again, first)
	}
}

// gameContainerOf returns the game container's image and env and the claim
// behind the StatefulSet's mod volume (mods-<id> or cmods-<key>).
func gameContainerOf(ss *appsv1.StatefulSet) (string, map[string]string, string) {
	image, env, claim := "", map[string]string{}, ""
	for _, v := range ss.Spec.Template.Spec.Volumes {
		if v.PersistentVolumeClaim != nil && (strings.HasPrefix(v.Name, "cmods-") || strings.HasPrefix(v.Name, "mods-")) {
			claim = v.PersistentVolumeClaim.ClaimName
		}
	}
	for _, c := range ss.Spec.Template.Spec.Containers {
		if c.Name != "game" {
			continue
		}
		image = c.Image
		for _, e := range c.Env {
			env[e.Name] = e.Value
		}
	}
	return image, env, claim
}
