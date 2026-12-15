package handlers

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"

	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/registry"
	"github.com/GameplanePanel/gameplane/api/internal/strictjson"
)

// MountRegistrySecrets exposes the managed apiKey Secret behind a
// mod-registry provider: PUT writes the key to a labelled Secret at the
// conventional name (registry.DefaultKeySecretName), so registry.DBKeyFunc
// picks it up on the next resolve — no redeploy needed, and the provider
// stays hidden (registry.Set reports it unavailable) until a key exists.
// Same labelled-Secret contract as notification sinks and auth-provider
// secrets, under the mod-registry feature label.
func MountRegistrySecrets(r chi.Router, k *kube.Client, controlNS string) {
	h := registrySecretHandler{k: k, ns: controlNS}
	r.Put("/admin/registries/{provider}/secret", h.put)
	r.Delete("/admin/registries/{provider}/secret", h.del)
}

type registrySecretHandler struct {
	k  *kube.Client
	ns string
	// startupKey is true when the --curseforge-api-key startup flag is set.
	// Only this bool reaches the share view; the key itself never does.
	startupKey bool
}

// Reject unknown providers before constructing a Secret name.
func validKeyedRegistry(w http.ResponseWriter, provider string) bool {
	if !registry.KeyedProviders[provider] {
		http.Error(w, "unknown mod-registry provider (must be one of curseforge|steam|nexus)", http.StatusBadRequest)
		return false
	}
	return true
}

func (h registrySecretHandler) put(w http.ResponseWriter, req *http.Request) {
	provider := chi.URLParam(req, "provider")
	if !validKeyedRegistry(w, provider) {
		return
	}
	var body struct {
		APIKey string `json:"apiKey"`
	}
	if !strictjson.DecodeNonNullBody(w, req, &body, 1<<20) {
		httperr.WriteMessage(w, req, messages.New("server.common.invalid_json", nil))
		return
	}
	if body.APIKey == "" || redactedCredential(body.APIKey) {
		httperr.WriteMessage(w, req, messages.New("server.registry.api_key_required", nil))
		return
	}
	data := map[string]string{"apiKey": body.APIKey}
	credentialEndpoint{k: h.k, ns: h.ns, section: "modRegistries", key: provider}.mutate(w, req, data)
}

func (h registrySecretHandler) del(w http.ResponseWriter, req *http.Request) {
	provider := chi.URLParam(req, "provider")
	if !validKeyedRegistry(w, provider) {
		return
	}
	credentialEndpoint{k: h.k, ns: h.ns, section: "modRegistries", key: provider}.mutate(w, req, nil)
}

// curseforgeShareAnnotation on the managed CurseForge key Secret turns on
// sharing the key with game servers (the operator copies it into a Secret
// owned by each server that runs a CurseForge pack).
const curseforgeShareAnnotation = "gameplane.local/share-with-game-servers"

var errNoManagedKey = errors.New("no managed CurseForge key")

// MountRegistryShare exposes the admin "share the CurseForge key with game
// servers" setting. RBAC: /admin/registries is config:manage in rbac.go.
func MountRegistryShare(r chi.Router, k *kube.Client, controlNS string) {
	MountRegistryShareWithOptions(r, k, controlNS, RegistryShareOptions{})
}

// RegistryShareOptions carries what the share view needs to name the key
// source. It holds facts only (never the key value).
type RegistryShareOptions struct {
	// StartupKeySet is true when the --curseforge-api-key startup flag is set.
	StartupKeySet bool
}

// MountRegistryShareWithOptions is MountRegistryShare with the startup-flag
// fact, so the GET view can report where the effective key comes from.
func MountRegistryShareWithOptions(r chi.Router, k *kube.Client, controlNS string, opts RegistryShareOptions) {
	h := registrySecretHandler{k: k, ns: controlNS, startupKey: opts.StartupKeySet}
	r.Get("/admin/registries/curseforge/share", h.getShare)
	r.Put("/admin/registries/curseforge/share", h.putShare)
}

type shareView struct {
	Share      bool   `json:"share"`
	ManagedKey bool   `json:"managedKey"`
	KeySource  string `json:"keySource"`
}

// keySourceFor names where the CurseForge key comes from: "admin" for a
// managed Secret key, "startup-flag" when only the flag is set, else "".
func (h registrySecretHandler) keySourceFor(managed bool) string {
	switch {
	case managed:
		return "admin"
	case h.startupKey:
		return "startup-flag"
	default:
		return ""
	}
}

// curseforgeShareState reads the managed key Secret of the control namespace:
// managedKey is true when a Secret labelled for mod-registry keys holds a
// non-empty apiKey (a key given only by the startup flag does not count);
// share is true only then and with the annotation set to "true". Any read
// failure (or a nil client) is (false, false).
func curseforgeShareState(ctx context.Context, k *kube.Client, ns string) (share, managedKey bool) {
	store := k.Secrets(ns)
	if store == nil || ns == "" {
		return false, false
	}
	name := registry.DefaultKeySecretName("curseforge")
	sec, err := store.Get(ctx, name, metav1.GetOptions{})
	if err != nil || sec == nil || sec.Name != name || sec.Namespace != ns || sec.DeletionTimestamp != nil || sec.Labels[registry.RegistryKeySecretLabel] != "true" || len(sec.Data["apiKey"]) == 0 {
		return false, false
	}
	return sec.Annotations[curseforgeShareAnnotation] == "true", true
}

func (h registrySecretHandler) getShare(w http.ResponseWriter, req *http.Request) {
	share, managed := curseforgeShareState(req.Context(), h.k, h.ns)
	if !currentCredentialTarget(req.Context(), h.k) || !rbac.CanReadRegistryShare(currentSettingsActor(req.Context(), nil)) {
		accountDenied(w, req)
		return
	}
	writeJSON(w, shareView{Share: share, ManagedKey: managed, KeySource: h.keySourceFor(managed)})
}

func (h registrySecretHandler) putShare(w http.ResponseWriter, req *http.Request) {
	var body struct {
		Share *bool `json:"share"`
	}
	if !strictJSONBody(w, req, &body, 1<<10) || body.Share == nil {
		httperr.WriteMessage(w, req, messages.New("server.common.invalid_json", nil))
		return
	}
	want := *body.Share
	store := h.k.Secrets(h.ns)
	name := registry.DefaultKeySecretName("curseforge")
	ctx := req.Context()
	authorized := func() bool {
		return currentCredentialTarget(ctx, h.k) && currentSectionEditor(ctx, nil, registry.ConfigSectionModRegistries) != nil
	}
	if store == nil || h.ns == "" || !authorized() {
		accountDenied(w, req)
		return
	}
	var attempted bool
	var originalUID string
	var originalKey [sha256.Size]byte
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		sec, err := store.Get(ctx, name, metav1.GetOptions{})
		if !authorized() {
			return errSectionCredential
		}
		if err != nil {
			return err
		}
		if sec == nil || sec.Name != name || sec.Namespace != h.ns || sec.DeletionTimestamp != nil || sec.Labels[registry.RegistryKeySecretLabel] != "true" || len(sec.Data["apiKey"]) == 0 {
			return errNoManagedKey
		}
		// Retry only metadata conflicts on the same credential. Sharing a
		// replacement or rotated key needs a new, explicit request.
		key := sha256.Sum256(sec.Data["apiKey"])
		if attempted && (originalUID == "" || string(sec.UID) != originalUID || key != originalKey) {
			return errCredentialReference
		}
		attempted, originalUID, originalKey = true, string(sec.UID), key
		sec = sec.DeepCopy()
		if want {
			// Sharing is a provider policy edit with its own route permission.
			// Allow disabling stale sharing after a reference change, but never
			// start sharing a different provider's key.
			target := credentialEndpoint{section: registry.ConfigSectionModRegistries, key: "curseforge"}
			if err := target.verifyProvider(req, false, true, nil); err != nil {
				return err
			}
			if sec.Annotations == nil {
				sec.Annotations = map[string]string{}
			}
			sec.Annotations[curseforgeShareAnnotation] = "true"
		} else {
			delete(sec.Annotations, curseforgeShareAnnotation)
		}
		_, err = store.Update(ctx, sec, metav1.UpdateOptions{})
		return err
	})
	switch {
	case err == nil:
		writeJSON(w, shareView{Share: want, ManagedKey: true, KeySource: h.keySourceFor(true)})
	case errors.Is(err, errCredentialReference), errors.Is(err, errSectionCredential):
		writeCredentialError(w, req, err)
	case errors.Is(err, errNoManagedKey) || apierrors.IsNotFound(err):
		if !want {
			writeJSON(w, shareView{KeySource: h.keySourceFor(false)})
			return
		}
		httperr.WriteMessage(w, req, messages.New("server.registry.share_needs_managed_key", nil))
	default:
		httperr.Write(w, req, err)
	}
}
