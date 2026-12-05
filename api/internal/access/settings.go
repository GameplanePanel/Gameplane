package access

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// SettingsFields enumerates the static section or the effective, reviewed
// schema. Environment edits use the declared key, never arbitrary pod env.
func (s Server) SettingsFields(action string) []string {
	section, _, _ := strings.Cut(strings.TrimPrefix(action, "settings."), ".")
	if section != "game" && section != "environment" {
		return sa.StaticFields(action)
	}
	if s.Target.Template == "" {
		return nil
	}
	fields, _, _ := unstructured.NestedSlice(s.templateSpec, "configSchema")
	var out []string
	for _, raw := range fields {
		v, _ := raw.(map[string]any)
		id, _ := v["name"].(string)
		if id == "" || s.configField(section, id) == nil {
			continue
		}
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

func (s Server) configField(section, id string) map[string]any {
	fields, _, _ := unstructured.NestedSlice(s.templateSpec, "configSchema")
	var field map[string]any
	for _, raw := range fields {
		v, _ := raw.(map[string]any)
		if v["name"] != id {
			continue
		}
		if field != nil {
			return nil
		}
		if section == "environment" && v["target"] == "file" {
			return nil
		}
		field = v
	}
	return field
}

// ConfigInput describes the selected schema entry for an authorized settings
// control. Defaults and other schema fields stay private.
func (s Server) ConfigInput(section, id string) (kind, label string, choices []string) {
	field := s.configField(section, id)
	kind, _ = field["type"].(string)
	label, _ = field["displayName"].(string)
	choices, _, _ = unstructured.NestedStringSlice(field, "enum")
	return kind, label, choices
}

// ValidSettingValue enforces the module's type, enum, inclusive bounds and
// optionality at the same point for typed writes, generic writes and previews.
func (s Server) ValidSettingValue(section, id string, val any) bool {
	field := s.configField(section, id)
	if field == nil || s.Target.Template == "" {
		return false
	}
	if val == nil || val == "" {
		return field["required"] != true
	}
	str, ok := val.(string)
	if !ok {
		return false
	}
	within := func(n int64, minKey, maxKey string) bool {
		minimum, minOK, _ := unstructured.NestedInt64(field, minKey)
		maximum, maxOK, _ := unstructured.NestedInt64(field, maxKey)
		return (!minOK || n >= minimum) && (!maxOK || n <= maximum)
	}
	switch field["type"] {
	case nil, "", "string", "password":
		return within(int64(utf8.RuneCountInString(str)), "minLength", "maxLength")
	case "int":
		n, err := strconv.ParseInt(str, 10, 64)
		return err == nil && within(n, "min", "max")
	case "bool":
		return str == "true" || str == "false"
	case "enum":
		choices, _, err := unstructured.NestedStringSlice(field, "enum")
		return err == nil && slices.Contains(choices, str)
	}
	return false
}

// CanCopySetting checks a field that a server clone will persist under its new
// owner. Legacy config without a verified definition retains broad source
// read, subject to applicable holds on that exact key in either presentation.
func (s Snapshot) CanCopySetting(ctx context.Context, srv Server, action, field string, requireView bool) bool {
	gates := srv.Gates(ctx)
	req := srv.Request(action, sa.Selector{Field: field}, Projection(action))
	readable := func() bool {
		if requireView {
			return s.Decide(req, gates).Status == Permitted
		}
		return len(s.blockSources(req)) == 0
	}
	if action != "settings.game.view" {
		return readable()
	}
	if s.SettingBlocked(srv, field, false) {
		return false
	}
	if req.Selector.Definition != "" {
		return readable()
	}
	if requireView && !s.HasFleet("servers:read") && !s.OwnerAuthority(gates) {
		return false
	}
	for _, b := range s.blocks {
		if (b.action != "settings.game.view" && b.action != "settings.environment.view") || (b.role != "" && !s.roles[b.role]) {
			continue
		}
		if len(b.selectors) == 0 {
			return false
		}
		for _, sel := range b.selectors {
			if sel.Field == field && (b.stale || srv.Target.Template == "" || sel.Template == "" || sel.Template == srv.Target.Template) {
				return false
			}
		}
	}
	return true
}

// SettingBlocked detects a Block on another presentation of the same schema
// key. Both panels ultimately change a single spec.config value.
func (s Snapshot) SettingBlocked(srv Server, id string, edit bool) bool {
	verb := "view"
	if edit {
		verb = "edit"
	}
	for _, section := range []string{"game", "environment"} {
		if srv.configField(section, id) == nil {
			continue
		}
		for _, action := range []string{"settings." + section + ".view", "settings." + section + "." + verb} {
			req := srv.Request(action, sa.Selector{Field: id}, Projection(action))
			if len(s.blockSources(req)) > 0 {
				return true
			}
		}
	}
	return false
}
