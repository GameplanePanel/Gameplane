package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/registry"
)

const (
	authBindingsKey     = "authCredentialBindings"
	registryBindingsKey = "modRegistryCredentialBindings"
	authStagedKey       = "authStagedFor"
)

var errAuthRecipient = errors.New("use Add provider with a new name and credential reference for a different issuer or client")

// The historical assignments are private installation state. Saving the
// public section, removing a provider, and deleting its Secret never free
// a previously assigned reference for delivery to a different recipient.
type authBindings struct {
	Names      map[string]string `json:"names"`
	References map[string]string `json:"references"`
}

func newAuthBindings() authBindings {
	return authBindings{Names: map[string]string{}, References: map[string]string{}}
}

func (b *authBindings) decode(raw string) error {
	*b = authBindings{}
	if err := json.Unmarshal([]byte(raw), b); err != nil || b.Names == nil || b.References == nil {
		return errAuthRecipient
	}
	for _, bindings := range []map[string]string{b.Names, b.References} {
		for key, digest := range bindings {
			if key == "" || digest != "!" && len(digest) != 64 {
				return errAuthRecipient
			}
		}
	}
	return nil
}

func saveBindings(ctx context.Context, tx *sql.Tx, key string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO config(key,value,updated_at) VALUES(?,?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`, key, string(raw), db.NowTimestamp())
	return err
}

func recipientID(p authProvider) string {
	return auth.ProviderRecipientSHA256(p.Kind, p.Issuer, p.ClientID)
}

func providerName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// Preserve a conflict in old, already shared configurations. They can
// still be repaired or removed without ever assigning them to a third party.
func rememberRecipient(history map[string]string, key, recipient string) {
	if prior, ok := history[key]; ok && prior != recipient {
		history[key] = "!"
	} else {
		history[key] = recipient
	}
}

func (b authBindings) permits(name, ref, recipient string) bool {
	return (b.Names[providerName(name)] == "" || b.Names[providerName(name)] == recipient) &&
		(b.References[ref] == "" || b.References[ref] == recipient)
}

func (b authBindings) remember(p authProvider) {
	recipient := recipientID(p)
	rememberRecipient(b.Names, providerName(p.Name), recipient)
	rememberRecipient(b.References, effectiveReference("auth", p.Name, p.ConfigRef), recipient)
}

// A newly referenced panel credential must agree with the issuer selected
// during Add. Existing untracked orphans require a deliberate replacement.
// Manual, feature-labelled GitOps Secrets retain their external lifecycle.
func (h *configHandler) stagedAuthCredentials(ctx context.Context, canon []byte, review credentialReview) (map[string]string, error) {
	staged := map[string]string{}
	if h.credentialsNS == "" {
		return staged, nil
	}
	vault := h.credentialStore(review)
	if vault == nil {
		return nil, errAuthRecipient
	}
	raw, _, err := h.db.ConfigValue(ctx, "auth")
	if err != nil {
		return nil, err
	}
	old, err := referencesFor("auth", []byte(raw))
	if err != nil {
		return nil, err
	}
	next, err := referencesFor("auth", canon)
	if err != nil {
		return nil, err
	}
	for name, row := range next.byName {
		if row.ref == "" || old.byName[name].ref == row.ref {
			continue
		}
		if !kube.CredentialNameAllowed(row.ref) {
			return nil, errAuthRecipient
		}
		sec, err := vault.Get(ctx, row.ref, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil || !kube.DedicatedCredential(sec, h.credentialsNS, row.ref, auth.ProviderSecretLabel) {
			return nil, errAuthRecipient
		}
		if recipient, supplied := secretField(sec, auth.ProviderRecipientKey); supplied {
			if recipient == "" {
				return nil, errAuthRecipient
			}
			staged[row.ref] = recipient
		} else if legacyName, _ := secretField(sec, authStagedKey); sec.Labels[ManagedByLabel] == managedByValue && legacyName != name {
			staged[row.ref] = "" // untracked orphan
		}
	}
	return staged, nil
}

func protectAuthBindings(ctx context.Context, tx *sql.Tx, old, canon []byte, staged map[string]string) error {
	b := newAuthBindings()
	raw, ok, err := db.ConfigValueTx(ctx, tx, authBindingsKey)
	if err != nil {
		return err
	}
	if ok {
		if err := b.decode(raw); err != nil {
			return err
		}
	}
	var before, after authCfg
	if len(old) > 0 {
		if err := json.Unmarshal(old, &before); err != nil {
			return err
		}
	}
	if err := json.Unmarshal(canon, &after); err != nil {
		return err
	}
	previous := map[string]authProvider{}
	for _, p := range before.Providers {
		if p.Kind != "local" {
			previous[p.Name] = p
			b.remember(p)
		}
	}
	refs, err := referencesFor("auth", canon)
	if err != nil {
		return err
	}
	for _, p := range after.Providers {
		if p.Kind == "local" {
			continue
		}
		ref := effectiveReference("auth", p.Name, p.ConfigRef)
		recipient := recipientID(p)
		if prior, ok := previous[p.Name]; ok && recipient == recipientID(prior) && ref == effectiveReference("auth", prior.Name, prior.ConfigRef) {
			continue
		}
		if !b.permits(p.Name, ref, recipient) || refs.uses[ref] != 1 {
			return errAuthRecipient
		}
		if stagedFor, found := staged[ref]; found && stagedFor != recipient && (stagedFor != "" || b.References[ref] != recipient) {
			return errAuthRecipient
		}
		b.remember(p)
	}
	if len(b.Names) == 0 {
		return nil
	}
	return saveBindings(ctx, tx, authBindingsKey, b)
}

func protectRegistryBindings(ctx context.Context, tx *sql.Tx, old, canon []byte) error {
	raw, ok, err := db.ConfigValueTx(ctx, tx, registryBindingsKey)
	if err != nil {
		return err
	}
	bindings := map[string]string{}
	if ok {
		if err := json.Unmarshal([]byte(raw), &bindings); err != nil || bindings == nil {
			return errSectionCredential
		}
	}
	const section = registry.ConfigSectionModRegistries
	before, err := referencesFor(section, old)
	if err != nil {
		return err
	}
	after, err := referencesFor(section, canon)
	if err != nil {
		return err
	}
	// The registry resolver also looks up the default Secret in the
	// absence of a settings row, so its name is permanently reserved.
	for provider := range registry.KeyedProviders {
		rememberRecipient(bindings, credentialName(section, provider), provider)
	}
	for name, row := range before.byName {
		rememberRecipient(bindings, row.ref, name)
	}
	for name, row := range after.byName {
		if before.byName[name].ref == row.ref {
			continue
		}
		if bound := bindings[row.ref]; bound != "" && bound != name || after.uses[row.ref] != 1 {
			return errSectionCredential
		}
		rememberRecipient(bindings, row.ref, name)
	}
	return saveBindings(ctx, tx, registryBindingsKey, bindings)
}
