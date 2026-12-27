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
	reg := env.registry
	rt := &access.Runtime{Registry: reg, Store: store}
	tmpl := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1", "kind": "GameTemplate",
		"metadata": map[string]any{"name": "minecraft"},
		"spec":     map[string]any{"displayName": "Minecraft", "game": "minecraft", "version": "1", "image": "ghcr.io/test/x:1"},
	}}
	templates := kubeC.Dynamic.Resource(gvrTemplates())
	created, err := templates.Create(t.Context(), tmpl, metav1.CreateOptions{})
	if err != nil && !apierrors.IsAlreadyExists(err) {
		t.Fatal(err)
	}
	if err == nil {
		t.Cleanup(func() {
			_ = templates.Delete(context.Background(), created.GetName(), metav1.DeleteOptions{Preconditions: objectDeletePreconditions(created)})
		})
	}
	seedRole(t, store, "security-writer", "templates:read", "servers:read", "servers:write")
	seedRole(t, store, "security-holder", "templates:read", "servers:read", "servers:write", "servers:security")
	admin := workloadTestActor(t, store, "admin-rbac", "admin")
	writer := workloadTestActor(t, store, "sec-op", "security-writer")
	holder := workloadTestActor(t, store, "sec-holder", "security-holder")
	auditor := audit.New(store)
	r := chi.NewRouter()
	r.Use(audit.Middleware(auditor), rbac.MiddlewareWithServerAccess(rt, nil))
	MountLifecycle(r, reg, auditor)
	MountResources(r, reg, store, auditor)
	MountTunnelCredentials(r, reg)
	return r, admin, writer, holder
}

// Send generic resource requests through the real access middleware, using
// the same actor and registry throughout each envtest scenario.
func gameServerEnv(t *testing.T, env *secAuditEnv) func(string, string, any) *http.Response {
	t.Helper()
	r, admin, _, _ := workloadEnvRoutes(t, env)
	return func(method, path string, body any) *http.Response {
		t.Helper()
		return doWithUser(t, r, method, path, body, admin).Result()
	}
}
