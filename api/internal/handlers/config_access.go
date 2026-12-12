package handlers

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/registry"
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
	for i, row := range rows {
		_, has := row["configRef"]
		delete(row, "configRef")
		row["credentialReferenceConfigured"] = json.RawMessage(strconv.FormatBool(has))
		if notifications, ok := shape.(*notifCfg); ok {
			sink := notifications.Sinks[i]
			row["credentialReferenceManaged"] = json.RawMessage(strconv.FormatBool(sink.ConfigRef == sinkSecretPrefix+sink.Name))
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

// Preserve a hidden reference when saving a projected row. A caller can
// explicitly clear the reference with configRef:"" or delete the row.
func reconcileSectionCredentials(u *auth.User, section string, old, body []byte) ([]byte, error) {
	group, id := "sinks", "name"
	if section == "modRegistries" {
		group, id = "registries", "provider"
	}
	type credentialRow struct{ Ref, Kind string }
	previous := map[string]credentialRow{}
	var stored map[string][]map[string]json.RawMessage
	if len(old) > 0 {
		if err := json.Unmarshal(old, &stored); err != nil {
			return nil, err
		}
	}
	read := func(row map[string]json.RawMessage, key string) string {
		var value string
		_ = json.Unmarshal(row[key], &value)
		return value
	}
	for _, row := range stored[group] {
		previous[read(row, id)] = credentialRow{read(row, "configRef"), read(row, "kind")}
	}
	var doc map[string][]map[string]json.RawMessage
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, err
	}
	if len(doc) != 1 || doc[group] == nil {
		return nil, fmt.Errorf("expected %s array", group)
	}
	for _, row := range doc[group] {
		key := read(row, id)
		prior := previous[key]
		delete(previous, key)
		if configured, ok := row["credentialReferenceConfigured"]; ok {
			var value *bool
			if err := json.Unmarshal(configured, &value); err != nil || value == nil || *value != (prior.Ref != "") {
				return nil, errors.New("credential reference changed since this settings view")
			}
			if managed, ok := row["credentialReferenceManaged"]; ok && section == "notifications" {
				if err := json.Unmarshal(managed, &value); err != nil || value == nil || *value != (prior.Ref == sinkSecretPrefix+key) {
					return nil, errors.New("credential reference changed since this settings view")
				}
				delete(row, "credentialReferenceManaged")
			}
			delete(row, "credentialReferenceConfigured")
			if _, specified := row["configRef"]; !specified && prior.Ref != "" {
				row["configRef"], _ = json.Marshal(prior.Ref)
			}
		}
		ref := read(row, "configRef")
		if ref == prior.Ref && (ref == "" || prior.Kind == read(row, "kind")) {
			continue
		}
		if ref != "" {
			if !rbac.SectionAllowed(u, section, "replaceCredential") {
				return nil, errSectionCredential
			}
			// Only full panel configuration editors can select a manually
			// provisioned reference. Delegated replacement targets the managed
			// secret for this exact provider or sink.
			expected := sinkSecretPrefix + key
			if section == "modRegistries" {
				expected = registry.DefaultKeySecretName(key)
			}
			if ref != prior.Ref && ref != expected && !u.Can("config:manage", false, "", "") {
				return nil, errSectionCredential
			}
		} else if prior.Ref != "" && !rbac.SectionAllowed(u, section, "removeCredential") {
			return nil, errSectionCredential
		}
	}
	for _, row := range previous {
		if row.Ref != "" && !rbac.SectionAllowed(u, section, "removeCredential") {
			return nil, errSectionCredential
		}
	}
	return json.Marshal(doc)
}

func (h *configHandler) saveCredentialSection(ctx context.Context, u *auth.User, section string, body []byte) (json.RawMessage, error) {
	tx, err := h.db.BeginUserManagement(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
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
	_, err = tx.ExecContext(ctx, `INSERT INTO config(key,value,updated_at) VALUES(?,?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`, section, string(canon), db.NowTimestamp())
	if err != nil {
		return nil, err
	}
	return canon, tx.Commit()
}
