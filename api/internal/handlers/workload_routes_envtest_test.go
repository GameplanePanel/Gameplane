//go:build envtest

package handlers

import (
	"context"
	"net/http"
	"testing"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
)

// Lifecycle and security fixtures refer to the same catalog name. Supply a
// real CRD object so provisioning checks use the envtest API server.
func workloadEnvRoutes(t *testing.T, env *secAuditEnv) (http.Handler, *auth.User, *auth.User, *auth.User) {
	t.Helper()
	store := env.store
	reg := clusterTestRegistry(env.client)
	reg.SetControlPlaneNamespace(env.ns)
	rt := &access.Runtime{Registry: reg, Store: store}
	tmpl := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1", "kind": "GameTemplate",
		"metadata": map[string]any{"name": "minecraft"},
		"spec":     map[string]any{"displayName": "Minecraft", "game": "minecraft", "version": "1", "image": "ghcr.io/test/x:1"},
	}}
	templates := env.client.Dynamic.Resource(gvrTemplates())
	created, err := templates.Create(t.Context(), tmpl, metav1.CreateOptions{})
	if err != nil && !apierrors.IsAlreadyExists(err) {
		t.Fatal(err)
	}
	if err == nil {
		t.Cleanup(func() {
			_ = templates.Delete(context.Background(), created.GetName(), metav1.DeleteOptions{Preconditions: objectDeletePreconditions(created)})
		})
	}
	seedRole(t, store, "clone-writer", "templates:read", "servers:read", "servers:write")
	seedRole(t, store, "clone-holder", "templates:read", "servers:read", "servers:write", "servers:security")
	admin := workloadTestActor(t, store, "admin-rbac", "admin")
	writer := workloadTestActor(t, store, "sec-op", "clone-writer")
	holder := workloadTestActor(t, store, "sec-holder", "clone-holder")
	auditor := audit.New(store)
	r := chi.NewRouter()
	r.Use(audit.Middleware(auditor), rbac.MiddlewareWithServerAccess(rt, nil))
	MountLifecycle(r, reg, auditor)
	MountResources(r, reg, store, auditor)
	return r, admin, writer, holder
}
