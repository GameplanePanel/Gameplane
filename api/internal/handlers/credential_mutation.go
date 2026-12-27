package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/notify"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/registry"
)

type credentialEndpoint struct {
	k                *kube.Client
	ns, section, key string
	sinkKind         string
	notifier         *notify.Notifier
}

func redactedCredential(values ...string) bool {
	for _, value := range values {
		if strings.TrimSpace(value) == configRedactedMarker {
			return true
		}
	}
	return false
}

func (c credentialEndpoint) feature() string {
	switch c.section {
	case "notifications":
		return notify.SinkSecretLabel
	case "modRegistries":
		return registry.RegistryKeySecretLabel
	}
	return auth.ProviderSecretLabel
}

func (c credentialEndpoint) verifyReference(req *http.Request, unused bool, data map[string]string) error {
	ctx := req.Context()
	key := credentialName(c.section, c.key)
	u := currentSettingsActor(ctx, nil)
	action := "replaceCredential"
	if req.Method == http.MethodDelete {
		action = "removeCredential"
	}
	if !rbac.SectionAllowed(u, c.section, action) || !currentCredentialTarget(ctx, c.k) {
		return errSectionCredential
	}
	editor := rbac.SectionAllowed(u, c.section, "manage")
	if c.section == "notifications" {
		if !c.notifier.UsesCredentials(access.RuntimeFrom(ctx).Store, c.k, c.ns) {
			return errSectionCredential
		}
		ok, err := c.notifier.CanManageSinkSecret(ctx, c.key, key, c.sinkKind, editor, unused)
		if err != nil {
			return err
		}
		if !ok {
			return errCredentialReference
		}
		return nil
	}
	return c.verifyProvider(req, unused, editor, data)
}

func (c credentialEndpoint) verifyProvider(req *http.Request, unused, editor bool, data map[string]string) error {
	ctx := req.Context()
	rt := access.RuntimeFrom(ctx)
	if !accessRuntimeReady(rt) {
		return errSectionCredential
	}
	raw, _, err := rt.Store.ConfigValue(ctx, c.section)
	if err != nil {
		return err
	}
	refs, err := referencesFor(c.section, []byte(raw))
	if err != nil {
		return err
	}
	_, found := refs.byName[c.key]
	if found && (unused || !refs.managed(c.section, c.key)) || !found && (!editor || refs.uses[credentialName(c.section, c.key)] != 0) {
		return errCredentialReference
	}
	if c.section == "auth" && data != nil {
		return c.checkRecipient(req, raw, data)
	}
	return nil
}

func (c credentialEndpoint) checkRecipient(req *http.Request, raw string, data map[string]string) error {
	rt := access.RuntimeFrom(req.Context())
	history, ok, err := rt.Store.ConfigValue(req.Context(), authBindingsKey)
	if err != nil {
		return err
	}
	b := newAuthBindings()
	if ok {
		if err := b.decode(history); err != nil {
			return err
		}
	}
	var current authCfg
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &current); err != nil {
			return err
		}
	}
	for _, p := range current.Providers {
		if p.Name == c.key && p.Kind != "local" {
			b.remember(p)
		}
	}
	ref := credentialName(c.section, c.key)
	digest := data[auth.ProviderRecipientKey]
	if digest == "" {
		digest = b.References[ref]
	}
	if !b.permits(c.key, ref, digest) || digest == "!" {
		return errAuthRecipient
	}
	if digest != "" {
		data[auth.ProviderRecipientKey] = digest
		delete(data, authStagedKey)
	} else {
		// Existing clients can stage a fresh credential without the optional
		// recipient fields. Never stamp an old orphan implicitly on update.
		data[authStagedKey] = c.key
	}
	return nil
}

// An external controller may supply a credential for delivery or sign-in.
// Do not adopt, rotate or delete it through panel management routes.
func (c credentialEndpoint) validTarget(name string, existing *corev1.Secret) bool {
	if c.section == registry.ConfigSectionModRegistries {
		return registry.KeyNameAllowed(name) && (existing == nil || registry.ValidKeySecret(existing, c.ns, name))
	}
	if existing == nil {
		return kube.CredentialNameAllowed(name)
	}
	return existing.Labels[ManagedByLabel] == managedByValue && len(existing.OwnerReferences) == 0 &&
		kube.DedicatedCredential(existing, c.ns, name, c.feature())
}

func (c credentialEndpoint) mutate(w http.ResponseWriter, req *http.Request, data map[string]string) {
	conditions, err := requestConditions(req)
	if err != nil {
		writeCredentialError(w, req, err)
		return
	}
	ctx := req.Context()
	name := credentialName(c.section, c.key)
	check := func(existing *corev1.Secret) error {
		if existing != nil && conditions.match != "" && credentialVersion(existing) != conditions.match {
			return errCredentialPrecondition
		}
		err := c.verifyReference(req, conditions.unreferenced, data)
		if errors.Is(err, errCredentialReference) && conditions.unreferenced {
			return errCredentialPrecondition
		}
		if err == nil && !currentCredentialTarget(ctx, c.k) {
			return errSectionCredential
		}
		if err == nil && !c.validTarget(name, existing) {
			return errNotManagedSecret
		}
		return err
	}
	if err := check(nil); err != nil {
		writeCredentialError(w, req, err)
		return
	}
	if req.Method == http.MethodDelete {
		if err := deleteManagedSecretIf(ctx, c.k, c.ns, name, c.feature(), check); err != nil {
			writeCredentialError(w, req, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	opts := secretWrite{createOnly: conditions.unreferenced, prepare: func(secret *corev1.Secret) error {
		if err := check(secret); err != nil {
			return err
		}
		switch c.section {
		case "notifications":
			return prepareSinkUpdate(secret, data)
		case "auth":
			if data[auth.ProviderRecipientKey] == "" {
				return errAuthRecipient
			}
		}
		return nil
	}}
	saved, err := upsertSecret(ctx, c.k, c.ns, name, c.feature(), data, opts)
	if err != nil {
		writeCredentialError(w, req, err)
		return
	}
	if version := credentialVersion(saved); version != "" {
		w.Header().Set("ETag", version)
	}
	keys := make([]string, 0, len(data))
	for key := range data {
		if key != auth.ProviderRecipientKey && key != authStagedKey {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	writeJSON(w, map[string]any{"name": name, "keys": keys})
}
