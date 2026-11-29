//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
)

func operatorDynamicClient(t *testing.T) dynamic.Interface {
	t.Helper()
	cfg := rest.CopyConfig(envInstance.Cfg)
	cfg.Impersonate = rest.ImpersonationConfig{UserName: "system:serviceaccount:gameplane-system:gameplane-operator"}
	operator, err := dynamic.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return operator
}

func TestBackupRestore_LifecycleAnnotationAdmission(t *testing.T) {
	t.Parallel()
	const ns = "gameplane-games"
	operator := operatorDynamicClient(t)
	for _, tc := range []struct {
		gvr                      schema.GroupVersionResource
		kind, source, annotation string
	}{
		{backupGVR, "Backup", "repoRef", "backup.gameplane.local/admission-fixture"},
		{restoreGVR, "Restore", "backupRef", "restore.gameplane.local/admission-fixture"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			objects := envInstance.Dyn.Resource(tc.gvr).Namespace(ns)
			// A nonexistent source and target keep this metadata fixture independent
			// of games, pods and storage. Its annotation has no controller behavior.
			ref := map[string]any{"name": "admission-fixture-absent"}
			source := map[string]any{"name": "admission-fixture-absent"}
			if tc.gvr == backupGVR {
				source["key"] = "repo"
			}
			obj := &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": tc.gvr.GroupVersion().String(), "kind": tc.kind,
				"metadata": map[string]any{"generateName": "annotation-check-", "namespace": ns},
				"spec":     map[string]any{"serverRef": ref, tc.source: source},
			}}
			dry := []string{metav1.DryRunAll}
			if _, err := objects.Create(t.Context(), obj, metav1.CreateOptions{DryRun: dry}); err != nil {
				t.Fatalf("ordinary create: %v", err)
			}
			obj.SetAnnotations(map[string]string{tc.annotation: "recorded"})
			envInstance.Eventually(t, time.Minute, func() (bool, string) {
				_, err := objects.Create(t.Context(), obj, metav1.CreateOptions{DryRun: dry})
				if err == nil {
					return false, "waiting for the lifecycle admission policy to take effect"
				}
				if !apierrors.IsForbidden(err) || !strings.Contains(err.Error(), "backup-restore-metadata.") {
					t.Fatalf("unexpected reserved annotation denial: %v", err)
				}
				return true, ""
			})
			fixture, err := operator.Resource(tc.gvr).Namespace(ns).Create(t.Context(), obj, metav1.CreateOptions{})
			if err != nil {
				t.Fatalf("operator create: %v", err)
			}
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				if err := objects.Delete(ctx, fixture.GetName(), metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
					t.Error(err)
				}
			})
			for _, change := range []struct {
				key     string
				value   any
				allowed bool
			}{
				{"example.net/note", "editable", true},
				{tc.annotation, "recorded", true},
				{tc.annotation, "different", false},
				{tc.annotation, nil, false},
			} {
				patch, err := json.Marshal(map[string]any{"metadata": map[string]any{"annotations": map[string]any{change.key: change.value}}})
				if err != nil {
					t.Fatal(err)
				}
				_, err = objects.Patch(t.Context(), fixture.GetName(), types.MergePatchType, patch, metav1.PatchOptions{DryRun: dry})
				if (change.allowed && err != nil) || (!change.allowed && !apierrors.IsForbidden(err)) {
					t.Errorf("patch %s=%v, allowed=%t: %v", change.key, change.value, change.allowed, err)
				}
			}
		})
	}
}
