package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/notify"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/registry"
)

var (
	errCredentialPrecondition = errors.New("credential or settings changed since review")
	errCredentialReference    = errors.New("the current configuration does not exclusively reference this credential")
)

// configRef is optional. Only registries and identity providers use their
// conventional Secret when it is omitted. Notifications have no fallback.
type credentialReference struct {
	ref, explicit, kind string
}

type credentialReferences struct {
	byName map[string]credentialReference
	uses   map[string]int
}

func credentialName(section, key string) string {
	switch section {
	case "notifications":
		return sinkSecretPrefix + key
	case "auth":
		return authProviderPrefix + key
	case "modRegistries":
		return registry.DefaultKeySecretName(key)
	}
	return ""
}

func effectiveReference(section, key, ref string) string {
	if ref == "" && section != "notifications" {
		return credentialName(section, key)
	}
	return ref
}

func (refs credentialReferences) managed(section, key string) bool {
	row, ok := refs.byName[key]
	return ok && row.ref == credentialName(section, key) && refs.uses[row.ref] == 1
}

func referencesFor(section string, body []byte) (credentialReferences, error) {
	refs := credentialReferences{map[string]credentialReference{}, map[string]int{}}
	if len(body) == 0 {
		return refs, nil
	}
	cfg := sectionShape(section)
	if err := json.Unmarshal(body, cfg); err != nil {
		return refs, err
	}
	add := func(name, explicit, kind string) {
		ref := effectiveReference(section, name, explicit)
		if section == "auth" && kind == "local" {
			ref = ""
		}
		if _, duplicate := refs.byName[name]; duplicate {
			// Treat a duplicate identifier as unavailable, even when only
			// one of its rows points at the conventional name.
			refs.uses[credentialName(section, name)] += 2
		}
		refs.uses[ref]++
		refs.byName[name] = credentialReference{ref, explicit, kind}
	}
	switch c := cfg.(type) {
	case *notifCfg:
		for _, s := range c.Sinks {
			add(s.Name, s.ConfigRef, s.Kind)
		}
	case *modRegistriesCfg:
		for _, r := range c.Registries {
			add(r.Provider, r.ConfigRef, "")
		}
	case *authCfg:
		for _, p := range c.Providers {
			add(p.Name, p.ConfigRef, p.Kind)
		}
	}
	return refs, nil
}

func credentialVersion(secret *corev1.Secret) string {
	if secret == nil || secret.UID == "" || secret.ResourceVersion == "" || secret.DeletionTimestamp != nil {
		return ""
	}
	// Do not hash secret data, even for a write-only value. A digest of
	// low-entropy values would give the reader an offline password oracle.
	identity, _ := json.Marshal([4]string{secret.Namespace, secret.Name, string(secret.UID), secret.ResourceVersion})
	return fmt.Sprintf(`"%x"`, sha256.Sum256(identity))
}

// An Add is create-only. Automatic cleanup also requires that the row
// remains absent and the credential has exactly the reviewed version.
type credentialConditions struct {
	unreferenced bool
	match        string
}

func requestConditions(req *http.Request) (credentialConditions, error) {
	query, err := url.ParseQuery(req.URL.RawQuery)
	flag, cleanup := query["unreferenced"]
	none, match := req.Header.Values("If-None-Match"), req.Header.Values("If-Match")
	var c credentialConditions
	if err != nil {
		return c, errCredentialPrecondition
	}
	if req.Method == http.MethodPut {
		if cleanup || len(match) != 0 || len(none) != 0 && (len(none) != 1 || none[0] != "*") {
			return c, errCredentialPrecondition
		}
		c.unreferenced = len(none) == 1
		return c, nil
	}
	if len(none) != 0 || cleanup && (len(flag) != 1 || flag[0] != "true") {
		return c, errCredentialPrecondition
	}
	if cleanup || len(match) > 0 {
		if len(match) != 1 || match[0] == "" {
			return c, errCredentialPrecondition
		}
		c.match = match[0]
	}
	c.unreferenced = cleanup
	return c, nil
}

func writeCredentialError(w http.ResponseWriter, req *http.Request, err error) {
	switch {
	case errors.Is(err, errSectionCredential):
		accountDenied(w, req)
	case errors.Is(err, errCredentialPrecondition):
		httperr.WriteCode(w, req, http.StatusPreconditionFailed, err)
	case errors.Is(err, errNotManagedSecret), errors.Is(err, errFreshSMTPPassword),
		errors.Is(err, errCredentialReference), errors.Is(err, errAuthRecipient):
		httperr.WriteCode(w, req, http.StatusConflict, err)
	default:
		httperr.Write(w, req, err)
	}
}

// Preload cleanup receipts outside the transaction. The standalone encrypted
// vault may use the same single-connection database as settings. A concurrent
// settings save discards the receipts, and a subsequent credential write
// invalidates the version the client must return.
type credentialReview struct {
	client   *kube.Client
	before   string
	versions map[string]string
}

func (h *configHandler) credentialStore(review credentialReview) kube.SecretStore {
	if h.credentialsNS == "" {
		return nil
	}
	return review.client.Secrets(h.credentialsNS)
}

func (h *configHandler) cleanupReview(ctx context.Context, section string, body []byte, review credentialReview, editor *auth.User) credentialReview {
	if !rbac.SectionAllowed(editor, section, "removeCredential") {
		return review
	}
	vault := h.credentialStore(review)
	if vault == nil {
		return review
	}
	raw, ok, err := h.db.ConfigValue(ctx, section)
	if err != nil || !ok {
		return review
	}
	old, err := referencesFor(section, []byte(raw))
	if err != nil {
		return review
	}
	next, err := referencesFor(section, body)
	if err != nil {
		return review
	}
	review.before = raw
	features := map[string]string{"auth": auth.ProviderSecretLabel, "notifications": notify.SinkSecretLabel, "modRegistries": registry.RegistryKeySecretLabel}
	for key, row := range old.byName {
		if _, retained := next.byName[key]; retained || !old.managed(section, key) || next.uses[row.ref] != 0 || !dnsLabelRE.MatchString(row.ref) {
			continue
		}
		secret, err := vault.Get(ctx, row.ref, metav1.GetOptions{})
		if err != nil || secret == nil || secret.DeletionTimestamp != nil || secret.Name != row.ref || secret.Namespace != h.credentialsNS ||
			secret.Labels[features[section]] != "true" || secret.Labels[ManagedByLabel] != managedByValue {
			continue
		}
		if section == registry.ConfigSectionModRegistries && !registry.ValidKeySecret(secret, h.credentialsNS, row.ref) {
			continue
		}
		if version := credentialVersion(secret); version != "" {
			if review.versions == nil {
				review.versions = map[string]string{}
			}
			review.versions[key] = version
		}
	}
	return review
}

func (r *credentialReview) compare(actual string) {
	if actual != r.before {
		r.versions = nil
	}
}

func (r credentialReview) response(w http.ResponseWriter, section string, value json.RawMessage) {
	out := map[string]any{"section": section, "value": value}
	if len(r.versions) > 0 {
		out["cleanupVersions"] = r.versions
	}
	writeJSON(w, out)
}
