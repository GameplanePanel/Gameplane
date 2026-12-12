package access

import "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

func versionEntry(spec map[string]any, selected string) (map[string]any, bool) {
	list, _, err := unstructured.NestedSlice(spec, "versions")
	if err != nil {
		return nil, false
	}
	if len(list) == 0 {
		return nil, true
	}
	var pick map[string]any
	for i, raw := range list {
		item, ok := raw.(map[string]any)
		if !ok {
			return nil, false
		}
		if selected != "" {
			if item["id"] == selected {
				if pick != nil {
					return nil, false
				}
				pick = item
			}
		} else if i == 0 || item["default"] == true {
			pick = item
			if item["default"] == true {
				break
			}
		}
	}
	return pick, pick != nil
}

// ValidVersion accepts a current catalog entry or the module's default selection.
func (s Server) ValidVersion(value any) bool {
	id, ok := value.(string)
	if value != nil && !ok {
		return false
	}
	entry, valid := versionEntry(s.templateSpec, id)
	return valid && entry != nil
}

// SecretSetting identifies write-only module keys for redacted server projections.
func (s Server) SecretSetting(id string) bool {
	field := s.configField("game", id)
	return field == nil || field["type"] == "password"
}
