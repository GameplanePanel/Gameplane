package handlers

import (
	"errors"
	"fmt"
	"net/http"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// Acquire only after reading the body. Recheck the session and cluster after
// waiting for a concurrent install or publication on another replica.
func (h modulesHandler) beginModuleWrite(w http.ResponseWriter, r *http.Request) func() {
	binding, _ := r.Context().Value(catalogReadKey{}).(catalogBinding)
	if binding.store == nil {
		accountDenied(w, r)
		return nil
	}
	release, err := binding.store.LockModuleWrites(r.Context())
	if h.moduleActor(w, r, err) == nil {
		if release != nil {
			release()
		}
		return nil
	}
	return release
}

func canUpgradeModules(r *http.Request, u *auth.User) bool {
	return rbac.InfrastructureAllowed(u, scope.RequestedCluster(r), "", "modules:upgrade", "modules:manage")
}

// Upload sources index the same ConfigMaps. Match the package in Module.spec,
// not the installation name, phase or pinned version. Even the first write
// to the canonical ConfigMap can replace a hand-applied bundle, and the
// operator reapplies a changed digest under the same version.
func (h modulesHandler) allowUploadChange(w http.ResponseWriter, r *http.Request, source *unstructured.Unstructured, name string) bool {
	sources, err := h.k.Dynamic.Resource(kube.GVRModuleSource).List(r.Context(), metav1.ListOptions{})
	if h.moduleActor(w, r, err) == nil {
		return false
	}
	shared := map[string]bool{source.GetName(): true}
	for i := range sources.Items {
		src := &sources.Items[i]
		if strAt(src, "spec", "type") == "upload" {
			shared[src.GetName()] = true
		}
	}
	mods, err := h.k.Dynamic.Resource(kube.GVRModule).List(r.Context(), metav1.ListOptions{})
	if h.moduleActor(w, r, err) == nil || !h.currentUploadSource(w, r, source, name) {
		return false
	}
	actor := h.moduleActor(w, r, nil)
	if actor == nil {
		return false
	}
	remove := r.Method == http.MethodDelete
	if !remove && !canPublishBundle(r, actor) {
		return accountDenied(w, r)
	}
	for i := range mods.Items {
		mod := &mods.Items[i]
		if strAt(mod, "spec", "name") != name || !shared[strAt(mod, "spec", "source", "name")] {
			continue
		}
		if !remove {
			return canUpgradeModules(r, actor) || accountDenied(w, r)
		}
		err := errors.New("module is still installed")
		if canReadInstallations(r, actor) {
			err = fmt.Errorf("module %q is installed as %q; uninstall it before removing the upload", name, mod.GetName())
		}
		httperr.WriteCode(w, r, http.StatusConflict, err)
		return false
	}
	return true
}
