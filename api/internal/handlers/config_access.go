package handlers

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"strconv"
	"unicode/utf8"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/registry"
	"github.com/GameplanePanel/gameplane/api/internal/strictjson"
)

// Always project from a known schema. Older stored documents can contain
// fields the current API no longer serves.
func sectionShape(section string) any {
	switch section {
	case "general":
		return new(generalCfg)
	case "auth":
		return new(authCfg)
	case "notifications":
		return new(notifCfg)
	case "modRegistries":
		return new(modRegistriesCfg)
	case "i18n":
		return new(i18nCfg)
	case "telemetry":
		return new(telemetryCfg)
	default:
		return nil
	}
}

// Check before reconciling references. A map round-trip loses duplicate
// fields, which can otherwise silently replace the reviewed value.
func unambiguousSection(section string, body []byte) bool {
	var doc map[string]json.RawMessage
	if !utf8.Valid(body) || !strictjson.Decode(body, &doc) || doc == nil {
		return false
	}
	if section == "telemetry" {
		for _, value := range doc {
			if string(value) == "null" {
				return false
			}
		}
	}
	return true
}

func checkSectionShape(section string, body []byte) error {
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	if err := d.Decode(sectionShape(section)); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("expected one settings object")
	}
	return nil
}

func sectionProjection(u *auth.User, section string, body json.RawMessage) (json.RawMessage, error) {
	shape := sectionShape(section)
	if err := json.Unmarshal(body, shape); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(shape)
	if err != nil || u.Can("config:read", false, "", "") {
		return raw, err
	}
	group := map[string]string{"notifications": "sinks", "auth": "providers", "modRegistries": "registries"}[section]
	if group == "" {
		return raw, nil
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(doc[group], &rows); err != nil {
		return nil, err
	}
	refs, err := referencesFor(section, raw)
	if err != nil {
		return nil, err
	}
	for i, row := range rows {
		_, has := row["configRef"]
		delete(row, "configRef")
		row["credentialReferenceConfigured"] = json.RawMessage(strconv.FormatBool(has))
		var key string
		switch c := shape.(type) {
		case *notifCfg:
			key = c.Sinks[i].Name
		case *modRegistriesCfg:
			key = c.Registries[i].Provider
		}
		if key != "" {
			row["credentialReferenceManaged"] = json.RawMessage(strconv.FormatBool(refs.managed(section, key)))
		}
	}
	doc[group], err = json.Marshal(rows)
	if err != nil {
		return nil, err
	}
	return json.Marshal(doc)
}

var errSectionCredential = errors.New("credential change requires separate permission")

type invalidSection struct{ error }

func (e invalidSection) Unwrap() error { return e.error }

// Credential decisions read map keys exactly. encoding/json also accepts
// case-insensitive aliases when decoding a struct, so reject any spelling
// that the permission check and the typed validator could read differently.
func credentialFieldsValid(section string, row map[string]json.RawMessage) bool {
	if row == nil {
		return false
	}
	for key := range row {
		switch key {
		case "configRef":
			if string(row[key]) == "null" {
				return false
			}
		case "credentialReferenceConfigured", "credentialReferenceManaged":
			continue
		case "provider":
			if section != "modRegistries" {
				return false
			}
		case "name", "kind", "enabled", "events", "language":
			if section != "notifications" {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// Preserve a hidden reference when saving a projected row. A caller can
// explicitly clear the reference with configRef:"" or delete the row.
func reconcileSectionCredentials(u *auth.User, section string, old, body []byte) ([]byte, error) {
	group, id := "sinks", "name"
	if section == "modRegistries" {
		group, id = "registries", "provider"
	}
	read := func(row map[string]json.RawMessage, key string) string {
		var value string
		_ = json.Unmarshal(row[key], &value)
		return value
	}
	refs, err := referencesFor(section, old)
	if err != nil {
		return nil, err
	}
	previous := maps.Clone(refs.byName)
	var doc map[string][]map[string]json.RawMessage
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, err
	}
	if len(doc) != 1 || doc[group] == nil {
		return nil, fmt.Errorf("expected %s array", group)
	}
	for _, row := range doc[group] {
		if !credentialFieldsValid(section, row) {
			return nil, errors.New("invalid credential settings fields")
		}
		key := read(row, id)
		prior, existed := previous[key]
		delete(previous, key)
		if configured, ok := row["credentialReferenceConfigured"]; ok {
			var value *bool
			if err := json.Unmarshal(configured, &value); err != nil || value == nil || *value != (prior.explicit != "") {
				return nil, errors.New("credential reference changed since this settings view")
			}
			if managed, ok := row["credentialReferenceManaged"]; ok {
				if err := json.Unmarshal(managed, &value); err != nil || value == nil || *value != refs.managed(section, key) {
					return nil, errors.New("credential reference changed since this settings view")
				}
				delete(row, "credentialReferenceManaged")
			}
			delete(row, "credentialReferenceConfigured")
			if _, specified := row["configRef"]; !specified && prior.explicit != "" {
				row["configRef"], _ = json.Marshal(prior.explicit)
			}
		}
		ref := read(row, "configRef")
		if ref == prior.explicit && (existed || section == "notifications") && (ref == "" || prior.kind == read(row, "kind")) {
			continue
		}
		if ref != "" || section == registry.ConfigSectionModRegistries {
			if !rbac.SectionAllowed(u, section, "replaceCredential") {
				return nil, errSectionCredential
			}
			// Only full panel configuration editors can select a manually
			// provisioned reference. Delegated replacement targets the managed
			// secret for this exact provider or sink.
			expected := credentialName(section, key)
			external := (prior.explicit != "" || refs.uses[expected] != 0) && !refs.managed(section, key)
			if (external || effectiveReference(section, key, ref) != expected) && !u.Can("config:manage", false, "", "") {
				return nil, errSectionCredential
			}
			if ref == "" && prior.explicit != "" && !rbac.SectionAllowed(u, section, "removeCredential") {
				return nil, errSectionCredential
			}
		} else if prior.explicit != "" && !rbac.SectionAllowed(u, section, "removeCredential") {
			return nil, errSectionCredential
		}
	}
	for _, row := range previous {
		if row.ref != "" && !rbac.SectionAllowed(u, section, "removeCredential") {
			return nil, errSectionCredential
		}
	}
	return json.Marshal(doc)
}

func (h *configHandler) saveCredentialSection(ctx context.Context, section string, body []byte, review *credentialReview) (json.RawMessage, error) {
	tx, err := h.db.BeginUserManagement(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	u := currentSectionEditor(ctx, tx, section)
	if u == nil || !currentCredentialTarget(ctx, review.client) {
		return nil, errSectionCredential
	}
	var old []byte
	err = tx.QueryRowContext(ctx, "SELECT value FROM config WHERE key=?", section).Scan(&old)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	prepared, err := reconcileSectionCredentials(u, section, old, body)
	if err == nil {
		err = checkSectionShape(section, prepared)
	}
	if err != nil {
		return nil, invalidSection{err}
	}
	canon, err := h.validators[section](prepared)
	if err != nil {
		return nil, invalidSection{err}
	}
	review.compare(string(old))
	if section == registry.ConfigSectionModRegistries {
		if err := protectRegistryBindings(ctx, tx, old, canon); err != nil {
			return nil, err
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO config(key,value,updated_at) VALUES(?,?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`, section, string(canon), db.NowTimestamp())
	if err != nil {
		return nil, err
	}
	projected, err := sectionProjection(u, section, canon)
	if err != nil {
		return nil, err
	}
	if !currentCredentialTarget(ctx, review.client) {
		return nil, errSectionCredential
	}
	return projected, tx.Commit()
}
