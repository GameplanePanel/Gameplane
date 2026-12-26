package handlers

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/strictjson"
	"github.com/GameplanePanel/gameplane/netguard"
)

// authProviderPrefix mirrors the registry's default configRef naming
// (auth.Registry resolves an empty configRef to this prefix + name).
const authProviderPrefix = "gameplane-auth-"

// MountAuthProviderSecrets exposes the managed clientSecret Secret behind
// an identity provider: the Add-provider form PUTs the value here, then
// saves the auth config row referencing it. Same labelled-Secret contract
// as notification sinks, under the auth-provider feature label.
func MountAuthProviderSecrets(r chi.Router, k *kube.Client, controlNS string) {
	h := authProviderSecretHandler{k: k, ns: controlNS}
	r.Put("/admin/auth/providers/{name}/secret", h.put)
	r.Delete("/admin/auth/providers/{name}/secret", h.del)
}

type authProviderSecretHandler struct {
	k  *kube.Client
	ns string
}

func validManagedProvider(w http.ResponseWriter, name string) bool {
	if !dnsLabelRE.MatchString(name) || name == auth.HelmProviderName {
		http.Error(w, "provider name must be a lowercase DNS label (and not the reserved \"helm\")", http.StatusUnprocessableEntity)
		return false
	}
	secretName := authProviderPrefix + name
	if len(secretName) > 63 {
		http.Error(w, fmt.Sprintf("provider name too long: %q must fit a DNS label with the %q prefix", name, authProviderPrefix), http.StatusUnprocessableEntity)
		return false
	}
	return true
}

func (h authProviderSecretHandler) put(w http.ResponseWriter, req *http.Request) {
	name := chi.URLParam(req, "name")
	if !validManagedProvider(w, name) {
		return
	}
	var body struct {
		ClientSecret string  `json:"clientSecret"`
		Kind         *string `json:"kind"`
		Issuer       *string `json:"issuer"`
		ClientID     *string `json:"clientID"`
	}
	if !strictjson.DecodeNonNullBody(w, req, &body, 1<<20) {
		httperr.WriteMessage(w, req, messages.New("server.common.invalid_json", nil))
		return
	}
	if body.ClientSecret == "" || redactedCredential(body.ClientSecret) {
		httperr.WriteMessage(w, req, messages.New("server.auth_providers.client_secret_required", nil))
		return
	}
	data := map[string]string{"clientSecret": body.ClientSecret}
	// Legacy clients omit the entire recipient. Supplying any part must
	// never degrade into staging an unbound credential.
	if body.Kind != nil || body.Issuer != nil || body.ClientID != nil {
		if body.Kind == nil || body.Issuer == nil || body.ClientID == nil ||
			!validAuthKinds[*body.Kind] || *body.Kind == "local" || netguard.RequireHTTPS(*body.Issuer) != nil ||
			strings.TrimSpace(*body.ClientID) == "" || redactedCredential(*body.ClientID) {
			http.Error(w, "supply a non-local provider kind, HTTPS issuer and client ID", http.StatusUnprocessableEntity)
			return
		}
		data[auth.ProviderRecipientKey] = auth.ProviderRecipientSHA256(*body.Kind, *body.Issuer, *body.ClientID)
	}
	credentialEndpoint{k: h.k, ns: h.ns, section: "auth", key: name}.mutate(w, req, data)
}

func (h authProviderSecretHandler) del(w http.ResponseWriter, req *http.Request) {
	name := chi.URLParam(req, "name")
	if !validManagedProvider(w, name) {
		return
	}
	credentialEndpoint{k: h.k, ns: h.ns, section: "auth", key: name}.mutate(w, req, nil)
}
