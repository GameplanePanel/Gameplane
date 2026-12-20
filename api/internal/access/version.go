package access

import (
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func versionEntry(spec map[string]any, selected string) (map[string]any, bool) {
	if version, loader, custom := strings.Cut(selected, "+"); custom {
		return customEntry(spec, version, loader)
	}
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

// VersionSelection resolves the proposed field against this exact template.
// The caller checks field authority before using the result.
func (s Server) VersionSelection(id string) (map[string]any, bool) {
	entry, valid := versionEntry(s.templateSpec, id)
	return entry, valid && (entry != nil || id == "" && s.templateSpec["customVersion"] != nil)
}

// ValidVersion accepts a current catalog entry, a resolved custom selection
// or the module's default. A custom-only template may also clear its override.
func (s Server) ValidVersion(value any) bool {
	id, ok := value.(string)
	if value != nil && !ok {
		return false
	}
	_, valid := s.VersionSelection(id)
	return valid
}
