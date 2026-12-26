package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/GameplanePanel/gameplane/gameversion"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// A caller updating presentation fields can round-trip masked values but
// cannot authorize a different command, image, schema or credential link.
func sameTemplateConfiguration(a, b *unstructured.Unstructured) bool {
	if a == nil || b == nil {
		return false
	}
	configuration := func(obj *unstructured.Unstructured) ([]byte, bool) {
		spec, ok, err := unstructured.NestedMap(obj.Object, "spec")
		if err != nil || !ok {
			return nil, false
		}
		for _, key := range []string{"displayName", "description", "accentColor", "categories", "icon"} {
			delete(spec, key)
		}
		body, err := json.Marshal(spec)
		return body, err == nil
	}
	before, valid := configuration(a)
	after, ok := configuration(b)
	return valid && ok && bytes.Equal(before, after)
}

func templateAuthority(req *http.Request, k *kube.Client, action string) (*auth.User, bool) {
	cl := scope.RequestedCluster(req)
	u := currentCatalogUser(req, k)
	if u == nil || !u.Can("templates:read", true, cl, "") {
		return nil, false
	}
	return u, action == "" || rbac.InfrastructureAllowed(u, cl, "", action, "templates:write")
}

func currentTemplateReader(w http.ResponseWriter, req *http.Request, k *kube.Client) bool {
	if _, ok := templateAuthority(req, k, ""); !ok {
		httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
		return false
	}
	return true
}

// Check the same stored UID and revision later supplied as Kubernetes
// preconditions. A second get must never substitute a managed replacement.
func admitTemplateChange(w http.ResponseWriter, req *http.Request, k *kube.Client, desired, live *unstructured.Unstructured) bool {
	if live != nil && live.GetLabels()[ManagedByLabel] == "Module" {
		modName := live.GetLabels()["gameplane.local/module-name"]
		if modName == "" {
			modName = live.GetName()
		}
		http.Error(w, "GameTemplate \""+live.GetName()+"\" is managed by Module \""+modName+"\"; mutate via /modules instead", http.StatusConflict)
		return false
	}
	if !templateChangePermitted(req, k, desired, live) {
		httperr.WriteCode(w, req, http.StatusForbidden, errTemplateAdmin)
		return false
	}
	return true
}

func templateChangePermitted(req *http.Request, k *kube.Client, desired, live *unstructured.Unstructured) bool {
	action, name := "templates:create", ""
	if live != nil {
		name, action = live.GetName(), "templates:edit"
		if name == "" || live.GetDeletionTimestamp() != nil || live.GetNamespace() != "" || live.GetUID() == "" || live.GetResourceVersion() == "" {
			return false
		}
		live = live.DeepCopy()
		clearTemplateControls(live)
		if desired == nil {
			action = "templates:delete"
		}
	} else if desired == nil || req.Method != http.MethodPost {
		return false
	} else if desired.GetUID() != "" || desired.GetResourceVersion() != "" || desired.GetDeletionTimestamp() != nil {
		return false
	}
	if desired != nil {
		if _, ok := desired.Object["spec"].(map[string]any); !ok {
			return false
		}
		if desired.GetNamespace() != "" || live != nil && desired.GetName() != name {
			return false
		}
		clearTemplateControls(desired)
		desired.SetManagedFields(nil)
		unstructured.RemoveNestedField(desired.Object, "metadata", "annotations", lastAppliedManifest)
		if live == nil {
			name = desired.GetName()
		} else {
			if desired.GetUID() != "" && desired.GetUID() != live.GetUID() ||
				desired.GetResourceVersion() != "" && desired.GetResourceVersion() != live.GetResourceVersion() {
				return false
			}
			if original, found := live.GetAnnotations()[lastAppliedManifest]; found {
				if err := unstructured.SetNestedField(desired.Object, original, "metadata", "annotations", lastAppliedManifest); err != nil {
					return false
				}
			}
			desired.SetUID(live.GetUID())
		}
	}
	before, valid := templateCredentialInputs(live)
	after, ok := templateCredentialInputs(desired)
	if !ok || !valid {
		return false
	}
	unchanged := sameTemplateConfiguration(desired, live)
	if live != nil && desired != nil && len(before.literals) > 0 && !unchanged && sameTemplateConfiguration(desired, catalogTemplate(live)) {
		if !after.restore(before) {
			return false
		}
		unchanged = true
	}
	if live != nil && desired != nil {
		if before.holdsCredentials() && (desired.GetResourceVersion() == "" || live.GetUID() == "") {
			return false
		}
		desired.SetResourceVersion(live.GetResourceVersion())
	}
	if !unchanged {
		if desired != nil {
			spec, _ := desired.Object["spec"].(map[string]any)
			if spec["customVersion"] != nil {
				rule, err := access.CustomVersionRule(spec)
				if err != nil || rule == nil || gameversion.CheckRule(*rule) != nil {
					return false
				}
			}
		}
		if !templateLinksSafe(req.Context(), k, name, before, after) || !templateCredentialChange(req, desired, before, after) {
			return false
		}
	}
	u, ok := templateAuthority(req, k, action)
	if !ok {
		return false
	}
	if desired == nil {
		return true
	}
	if u.Can("templates:admin", true, scope.RequestedCluster(req), "") {
		return true
	}
	return unchanged && sameStrings(live.GetAnnotations(), desired.GetAnnotations()) && sameStrings(live.GetLabels(), desired.GetLabels())
}

// A recipient change always requires a distinct credential. A marker has no
// meaning on creation or on any write beyond an unchanged configuration.
func templateCredentialChange(r *http.Request, desired *unstructured.Unstructured, before, after templateInputs) bool {
	if desired != nil {
		data, err := json.Marshal(desired.Object["spec"])
		if err != nil || bytes.Contains(data, []byte(configRedactedMarker)) {
			return false
		}
	}
	nextValues := map[string]bool{}
	if desired != nil {
		templateLiteralValues(desired.Object["spec"], nextValues)
	}
	var replace, remove bool
	for id, previous := range before.literals {
		next, kept := after.literals[id]
		if previous.provider && (!kept || !next.provider) {
			remove = true
		}
		// Reclassifying an old literal as a public input would leak it, even
		// with authority to remove the former mapping.
		if previous.reused(nextValues) {
			return false
		}
	}
	for _, value := range after.literals {
		replace = replace || value.provider
	}
	linked := map[string]bool{}
	for id, name := range after.links {
		replace = replace || id != "rcon"
		linked[name] = true
	}
	for id, ref := range before.links {
		if linked[ref] || after.envRefs[ref] {
			return false
		}
		if id != "rcon" && after.links[id] == "" {
			remove = true
		}
	}
	return (!replace || canChangeRegistryKey(r.Context(), "replaceCredential")) && (!remove || canChangeRegistryKey(r.Context(), "removeCredential"))
}

func templateLiteralValues(raw any, values map[string]bool) {
	switch input := raw.(type) {
	case []any:
		for _, v := range input {
			templateLiteralValues(v, values)
		}
	case map[string]any:
		for _, v := range input {
			templateLiteralValues(v, values)
		}
	case string:
		if input != "" {
			values[input] = true
		}
	}
}

func (l templateLiteral) reused(values map[string]bool) bool {
	switch old := l.row[l.key].(type) {
	case []any:
		for _, item := range old {
			s, ok := item.(string)
			if !ok || values[s] {
				return true
			}
		}
	case string:
		return values[old]
	default:
		return true
	}
	return false
}
