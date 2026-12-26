package access

import (
	"context"
	"math"
	"slices"
	"strconv"
	"strings"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/api/resource"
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
	fields := s.configSchemaRows()
	eligible := make(map[string]bool, len(fields))
	for _, raw := range fields {
		v, _ := raw.(map[string]any)
		id, _ := v["name"].(string)
		if id == "" {
			continue
		}
		// A file row also makes an environment row with the same name
		// ambiguous. Keep rejected names in the set regardless of order.
		_, duplicate := eligible[id]
		eligible[id] = !duplicate && configTarget(section, v)
	}
	var out []string
	for id, ok := range eligible {
		if ok {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

// The schema belongs to the immutable template snapshot. Its rows are
// read-only and must stay private to the access package.
func (s Server) configSchemaRows() []any {
	raw, _, _ := unstructured.NestedFieldNoCopy(s.templateSpec, "configSchema")
	fields, _ := raw.([]any)
	return fields
}

func configTarget(section string, field map[string]any) bool {
	return section != "environment" || field["target"] != "file"
}

func (s Server) configField(section, id string) map[string]any {
	if id == "" {
		return nil
	}
	var field map[string]any
	for _, raw := range s.configSchemaRows() {
		v, _ := raw.(map[string]any)
		if v["name"] != id {
			continue
		}
		if field != nil || !configTarget(section, v) {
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
	if field == nil {
		return "", "", nil
	}
	label, _ = field["displayName"].(string)
	if s.passwordSetting(id) {
		return "password", label, nil
	}
	kind, _ = field["type"].(string)
	// NestedStringSlice materializes a separate slice for the caller.
	choices, _, _ = unstructured.NestedStringSlice(field, "enum")
	return kind, label, choices
}

// SecretSetting identifies write-only module keys for redacted projections.
func (s Server) SecretSetting(id string) bool {
	return s.configField("game", id) == nil || s.passwordSetting(id)
}

func (s Server) passwordSetting(id string) bool {
	_, keys, valid := sa.TemplatePasswords(s.templateSpec)
	return !valid || keys[id]
}

// WithSettingResources validates a mixed update against the proposed memory
// limit. All authorization and template inputs still come from the live UID.
func (s Server) WithSettingResources(desired *unstructured.Unstructured) Server {
	s.settingResources = desired
	return s
}

// Match the operator's resource merge and autoMemoryValue. An omitted
// override retains the template memory limit even when CPU was overridden.
func (s Server) memorySetting(percent int64) string {
	if percent < 1 || percent > 100 {
		return ""
	}
	obj := s.settingResources
	if obj == nil {
		obj = s.Object
	}
	var value any
	var found bool
	var err error
	if obj != nil {
		value, found, err = unstructured.NestedFieldNoCopy(obj.Object, "spec", "resources", "limits", "memory")
	}
	if err == nil && !found {
		value, _, err = unstructured.NestedFieldNoCopy(s.templateSpec, "resources", "limits", "memory")
	}
	if err != nil || value == nil {
		return ""
	}
	text, _ := value.(string)
	if n, ok := value.(int64); ok {
		text = strconv.FormatInt(n, 10)
	}
	q, err := resource.ParseQuantity(text)
	if err != nil || q.Sign() <= 0 {
		return ""
	}
	limit := q.Value()
	if limit <= 0 || limit > math.MaxInt64/percent {
		return ""
	}
	mib := limit * percent / 100 / (1 << 20)
	if mib == 0 {
		return ""
	}
	return strconv.FormatInt(mib, 10) + "M"
}

// ValidSettingValue enforces the module's type, enum, inclusive bounds and
// optionality at the same point for typed writes, generic writes and previews.
func (s Server) ValidSettingValue(section, id string, val any) bool {
	field := s.configField(section, id)
	if field == nil || s.Target.Template == "" {
		return false
	}
	if val == nil {
		val = field["default"]
		if val == nil {
			val = ""
		}
	}
	str, ok := val.(string)
	if !ok {
		return false
	}
	if str == "" && field["autoFromMemoryLimit"] != nil {
		percent, _, _ := unstructured.NestedInt64(field, "autoFromMemoryLimit", "percent")
		str = s.memorySetting(percent)
	}
	if str == "" {
		return field["required"] != true
	}
	within := func(n int64, minKey, maxKey string) bool {
		minimum, minOK, minErr := unstructured.NestedInt64(field, minKey)
		maximum, maxOK, maxErr := unstructured.NestedInt64(field, maxKey)
		return minErr == nil && maxErr == nil && (!minOK || n >= minimum) && (!maxOK || n <= maximum)
	}
	switch field["type"] {
	case nil, "", "string", "password":
		return within(int64(len(str)), "minLength", "maxLength")
	case "int":
		n, err := strconv.ParseInt(str, 10, 64)
		return err == nil && within(n, "min", "max")
	case "bool":
		_, err := strconv.ParseBool(str)
		return err == nil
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
		if (b.action != "settings.game.view" && b.action != "settings.environment.view") || (b.role != "" && !s.blockRole(b.role)) {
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
