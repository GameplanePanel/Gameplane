package handlers

import (
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	kubejson "sigs.k8s.io/json"
)

// MountServerSettings registers typed field reads and writes. The middleware
// binds the caller and the live UID; each handler still checks its selectors.
func MountServerSettings(r chi.Router, reg *kube.Registry, auditor *audit.Auditor) {
	MountServerSettingsWithContent(r, reg, auditor, nil, RegistryOptions{})
}

// MountServerSettingsWithContent registers typed settings and previews backed by the configured mod registries.
func MountServerSettingsWithContent(r chi.Router, reg *kube.Registry, auditor *audit.Auditor, providers registrySet, opts RegistryOptions) {
	h := settingsAccess{reg: reg, auditor: auditor, providers: providers, registryOptions: opts}
	r.Get("/servers/{name}/settings/{section}", h.get)
	r.Put("/servers/{name}/settings/{section}", h.put)
	r.Post("/servers/{name}/access/preview", h.preview)
	r.Get("/servers/{name}/access/recovery-options", h.recoveryOptions)
	r.Get("/servers/{name}/activity", h.serverActivity)
}

type settingsAccess struct {
	providers       registrySet
	registryOptions RegistryOptions
	reg             *kube.Registry
	auditor         *audit.Auditor
}
type sectionData struct {
	UID             string                    `json:"uid"`
	ResourceVersion string                    `json:"resourceVersion"`
	Fields          map[string]any            `json:"fields"`
	Controls        map[string]settingControl `json:"controls,omitempty"`
	SecurityStatus  map[string]map[string]any `json:"securityStatus,omitempty"`
}

// Require the router's exact registry, requested placement and principal
// before resolving any typed values, provider selections or recovery data.
func (h settingsAccess) boundServer(r *http.Request) (access.Binding, bool) {
	if h.reg == nil {
		return access.Binding{}, false
	}
	ns, err := scope.Resolve(r)
	k, ok := h.reg.Get(scope.RequestedCluster(r))
	if err != nil || !ok {
		return access.Binding{}, false
	}
	b, ok := boundWorkload(r, h.reg, k, ns, chi.URLParam(r, "name"))
	return b, ok && b.Revalidate != nil
}

func (h settingsAccess) get(w http.ResponseWriter, r *http.Request) {
	b, ok := h.boundServer(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	section := chi.URLParam(r, "section")
	if expected := r.URL.Query()["expectedUid"]; len(expected) != 0 && (len(expected) != 1 || expected[0] != b.Server.Target.UID) {
		http.NotFound(w, r)
		return
	}
	action := "settings." + section + ".view"
	resp := sectionData{UID: b.Server.Target.UID, ResourceVersion: b.Server.Object.GetResourceVersion(), Fields: map[string]any{}, Controls: map[string]settingControl{}}
	var rules configRules
	if section == "game" || section == "environment" {
		k, ok := h.reg.Get(b.Server.Target.Cluster)
		if !ok {
			http.NotFound(w, r)
			return
		}
		rules = newConfigRuleCache(k).rulesFor(r.Context(), b.Server.Object)
	}
	for _, field := range b.Server.SettingsFields(action) {
		if (section == "game" || section == "environment") && b.Snapshot.SettingBlocked(b.Server, field, false) {
			continue
		}
		op := sa.Operation{Transport: "HTTP", Name: "GET /servers/{name}/settings/" + section}
		req := b.Server.Request(action, sa.Selector{Field: field}, op)
		if b.Snapshot.Decide(req, b.Server.Gates(r.Context())).Status != access.Permitted {
			continue
		}
		path := fieldPath(section, field)
		if len(path) == 0 {
			if section == "networking" && field == "tunnel.credentials" {
				resp.Fields[field] = nil
				resp.Controls[field] = settingControl{Kind: "credentials"}
			}
			continue
		}
		val, _, _ := unstructured.NestedFieldCopy(b.Server.Object.Object, path...)
		if section == "version" {
			id, valid := access.SelectedVersion(b.Server.Object)
			if !valid {
				continue
			}
			if id != "" {
				val = id
			}
		}
		if (section == "game" || section == "environment") && rules.redacts(field) && val != nil && val != "" {
			val = configRedactedMarker
		}
		resp.Fields[field] = val
		control := describeSetting(r, b, section, field, (section == "game" || section == "environment") && rules.redacts(field))
		if section == "version" {
			control.VersionChoices = b.Server.VersionChoices()
			control.Editable = control.Editable && len(control.VersionChoices) > 0
		}
		resp.Controls[field] = control
		if section == "security" {
			if resp.SecurityStatus == nil {
				resp.SecurityStatus = map[string]map[string]any{}
			}
			resp.SecurityStatus[field] = securityFieldStatus(b.Server.Object, field)
		}
	}
	if len(resp.Fields) == 0 || !h.settingsCurrent(r, b) {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, resp)
}

func securityFieldStatus(obj *unstructured.Unstructured, id string) map[string]any {
	out := map[string]any{}
	var desired, applied any
	for _, key := range []string{"desired", "applied"} {
		field, ok, _ := unstructured.NestedMap(obj.Object, "status", "security", key, id)
		if !ok {
			continue
		}
		out[key] = map[string]any{"source": field["source"], "value": field["value"]}
		if key == "desired" {
			desired = field["value"]
		} else {
			applied = field["value"]
		}
	}
	if out["desired"] != nil && out["applied"] != nil {
		out["pending"] = !securityValuesEqual(desired, applied)
	}
	return out
}

func readTyped(w http.ResponseWriter, r *http.Request, dst any) bool {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 256<<10))
	if err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return false
	}
	if problems, err := kubejson.UnmarshalStrict(data, dst); err != nil || len(problems) > 0 {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return false
	}
	return true
}

func (h settingsAccess) settingsCurrent(r *http.Request, b access.Binding) bool {
	k, ok := h.reg.Get(b.Server.Target.Cluster)
	return ok && settingsAuthorityCurrent(r.Context(), k, b)
}

func (h settingsAccess) put(w http.ResponseWriter, r *http.Request) {
	b, ok := h.boundServer(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	section := chi.URLParam(r, "section")
	var in sectionData
	if !readTyped(w, r, &in) {
		return
	}
	if in.SecurityStatus != nil || in.Controls != nil {
		http.Error(w, "field metadata is read-only", http.StatusBadRequest)
		return
	}
	live := b.Server.Object
	if in.UID != string(live.GetUID()) || in.ResourceVersion == "" || in.ResourceVersion != live.GetResourceVersion() {
		http.Error(w, "server changed; refresh the settings", http.StatusConflict)
		return
	}
	action := "settings." + section + ".edit"
	updated := live.DeepCopy()
	if len(in.Fields) == 0 {
		http.Error(w, "select a field", http.StatusBadRequest)
		return
	}
	for field, value := range in.Fields {
		if !slices.Contains(b.Server.SettingsFields(action), field) {
			http.Error(w, "field is unavailable", http.StatusForbidden)
			return
		}
		path := fieldPath(section, field)
		if len(path) == 0 {
			http.Error(w, "field is unavailable", http.StatusForbidden)
			return
		}
		rq := b.Server.Request(action, sa.Selector{Field: field}, sa.Operation{Transport: "HTTP", Name: "PUT /servers/{name}/settings/" + section})
		if settingDecision(r, b, rq, value).Status != access.Permitted {
			http.Error(w, "field is unavailable", http.StatusForbidden)
			return
		}
		if section == "version" {
			id, _ := value.(string)
			if err := setServerVersion(updated, id); err != nil {
				http.Error(w, "invalid version", http.StatusBadRequest)
				return
			}
			continue
		}
		if value == nil {
			unstructured.RemoveNestedField(updated.Object, path...)
		} else if err := unstructured.SetNestedField(updated.Object, value, path...); err != nil {
			http.Error(w, "invalid field value", http.StatusBadRequest)
			return
		}
	}
	if section == "resources" && !withinResourceLimits(updated, b.Server.ContentTemplate()) {
		http.Error(w, "resource requests must not exceed limits", http.StatusBadRequest)
		return
	}
	k, ok := resolveCluster(w, r, h.reg)
	if !ok {
		return
	}
	cl, ns, name := b.Server.Target.Cluster, b.Server.Target.Namespace, b.Server.Target.Name
	if err := validateAndProtectGameServer(r.Context(), k, cl, ns, name, updated, live); err != nil {
		writeSecurityRefusal(r, h.auditor, name, err)
		writeServerValidationError(w, r, err)
		return
	}
	if err := validateSecurityRootRule(r.Context(), h.reg, cl, updated, live); err != nil {
		writeSecurityRefusal(r, h.auditor, name, err)
		writeServerValidationError(w, r, err)
		return
	}
	var writeRules configRules
	if section == "game" || section == "environment" {
		cache := newConfigRuleCache(k)
		writeRules = cache.rulesFor(r.Context(), live)
		if err := cache.protectUnpinnedConfig(r.Context(), updated, &writeRules); err != nil {
			writeServerValidationError(w, r, err)
			return
		}
	}
	reason := securityChangeReason(r.Context(), k, updated, live)
	if !checkSettingsWrite(w, r, k, b, updated, live) {
		return
	}
	if !writeSecurityChange(w, r, h.auditor, k, updated, live, reason, http.StatusOK) {
		return
	}
	obj, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Update(r.Context(), updated, metav1.UpdateOptions{})
	if err != nil {
		if reason != "" {
			writeSecuritySaveFailed(r, h.auditor, name, err)
		}
		httperr.Write(w, r, err)
		return
	}
	if section == "game" || section == "environment" {
		for field, value := range in.Fields {
			if writeRules.redacts(field) && value != nil && value != "" {
				in.Fields[field] = configRedactedMarker
			}
		}
	}
	writeJSON(w, sectionData{UID: string(obj.GetUID()), ResourceVersion: obj.GetResourceVersion(), Fields: in.Fields})
}

func checkSettingsWrite(w http.ResponseWriter, r *http.Request, k *kube.Client, b access.Binding, desired, prior *unstructured.Unstructured) bool {
	switch settingsWriteStatus(r.Context(), k, b, desired, prior) {
	case http.StatusOK:
		return true
	case http.StatusConflict:
		http.Error(w, "server changed; refresh the settings", http.StatusConflict)
	default:
		http.Error(w, "field is unavailable", http.StatusForbidden)
	}
	return false
}

func settingDecision(r *http.Request, b access.Binding, rq access.Request, value any) access.Decision {
	if rq.Action == "settings.networking.edit" && rq.Selector.Field == "tunnel.frp.remotePorts" {
		return mappingDecision(r, b, rq, value)
	}
	ctx := r.Context()
	security := false
	if rq.Action == "settings.security.edit" {
		fields, err := selectedUIDs(ctx, access.RuntimeFrom(ctx), auth.UserFromContext(ctx), b.Server.Target.Cluster, b.Server.Target.Namespace, "servers:security")
		security = err == nil && fields[rq.Selector.Field]
	}
	gates := b.Server.Gates(ctx)
	base := gates.Resolve
	gates.Resolve = func(check access.Request, a sa.Action) ([]access.Request, bool) {
		if check != rq {
			return base(check, a)
		}
		switch rq.Action {
		case "settings.general.edit":
			description, text := value.(string)
			return nil, rq.Selector.Field == "description" && (value == nil || text && len(description) <= 256<<10)
		case "settings.game.edit", "settings.environment.edit":
			section := strings.TrimSuffix(strings.TrimPrefix(rq.Action, "settings."), ".edit")
			return nil, value != configRedactedMarker && b.Server.ValidSettingValue(section, rq.Selector.Field, value) &&
				!b.Snapshot.SettingBlocked(b.Server, rq.Selector.Field, true) && contentSettingAllowed(ctx, b, rq.Selector.Field, value)
		case "settings.security.edit":
			return nil, security
		case "settings.version.edit":
			current, ok := access.SelectedVersion(b.Server.Object)
			id, _ := value.(string)
			return nil, ok && rq.Selector.Field == "version" && b.Server.ValidVersion(value) &&
				(current == id || contentSelectionSafe(b, sa.PackAlias|sa.IDAlias))
		case "settings.resources.edit":
			return nil, validResourceSetting(rq.Selector.Field, value)
		case "settings.placement.edit":
			return nil, placementMatchesTemplate(b.Server.ContentTemplate(), rq.Selector.Field, value)
		case "settings.networking.edit":
			if !validNetworkingSetting(b.Server.ContentTemplate(), rq.Selector.Field, value) {
				return nil, false
			}
			switch rq.Selector.Field {
			case "hostname", "expose", "sourceRanges", "addressPool", "address", "dns.publish", "dns.publicMappings", "portOverrides", "tunnel.enabled", "tunnel.tailscale.hostname", "tunnel.tailscale.tags", "tunnel.playit.tunnelName":
				return nil, true
			case "tunnel.provider", "tunnel.frp.serverAddr", "tunnel.frp.serverPort":
				// The credential writer and the spec writer are separate endpoints.
				// An existing credential must be removed before changing its recipient.
				recipient := fieldPath("networking", rq.Selector.Field)
				current, _, err := unstructured.NestedFieldCopy(b.Server.Object.Object, recipient...)
				ref := strAt(b.Server.Object, "spec", "networking", "tunnel", "credentialsSecretRef", "name")
				return nil, err == nil && (ref == "" || reflect.DeepEqual(current, value))
			}
		case "settings.lifecycle.edit":
			if !validLifecycleSetting(rq.Selector.Field, value) {
				return nil, false
			}
			if rq.Selector.Field == "suspend" {
				stop, _ := value.(bool)
				id := "power.start"
				if stop {
					id = "power.stop"
				}
				return []access.Request{{Action: id, Operation: access.Projection(id)}}, true
			}
			return nil, true
		}
		return base(check, a)
	}
	decision := b.Snapshot.Decide(rq, gates)
	// Do not probe a Secret for a caller who cannot edit this field.
	if decision.Status == access.Permitted && rq.Action == "settings.networking.edit" && rq.Selector.Field == "tunnel.enabled" && value == true && !tunnelReady(ctx, b) {
		decision.Status = access.Unavailable
	}
	return decision
}

type previewRequest struct {
	Action    string           `json:"action"`
	Selector  sa.Selector      `json:"selector,omitempty"`
	Operation sa.Operation     `json:"operation"`
	Value     any              `json:"value,omitempty"`
	Resource  *previewResource `json:"resource,omitempty"`
}

func (h settingsAccess) preview(w http.ResponseWriter, r *http.Request) {
	b, ok := h.boundServer(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	pin := h.reg.PinWorkloadClient(b.Server.Target.Cluster)
	var in struct {
		Requests    []previewRequest `json:"requests"`
		ExpectedUID string           `json:"expectedUid,omitempty"`
	}
	if !readTyped(w, r, &in) {
		return
	}
	if in.ExpectedUID != "" && b.Server.Target.UID != in.ExpectedUID {
		http.NotFound(w, r)
		return
	}
	if len(in.Requests) == 0 || len(in.Requests) > 256 {
		http.Error(w, "invalid number of requests", http.StatusBadRequest)
		return
	}
	// A suspended account or changed grant during the body read must not
	// reach provider, recovery or child lookups. Check once for the batch.
	if !pin.Current(h.reg, b.Server.Target.Cluster) || !workloadPolicyUnchanged(r.Context(), access.RuntimeFrom(r.Context()), b) {
		http.NotFound(w, r)
		return
	}
	out := make([]access.Decision, 0, len(in.Requests))
	gates := b.Server.Gates(r.Context())
	var policy *sa.FilePolicy
	for _, item := range in.Requests {
		rq := b.Server.Request(item.Action, item.Selector, item.Operation)
		if policy == nil && (item.Action == "sftp.connect" || strings.HasPrefix(item.Action, "files.")) {
			var current sa.FilePolicy
			gates, current = b.Snapshot.FilePreviewGates(gates)
			policy = &current
		}
		var d access.Decision
		if item.Action == "files.rename" {
			d = b.Snapshot.RenameIntent(*policy, rq, item.Value, gates)
		} else if kind, ok := item.Value.(string); ok && item.Operation.Transport == "HTTP" && strings.HasPrefix(item.Action, "files.") && gates.Credential(rq) {
			d = access.FileIntent(*policy, rq, kind)
		} else {
			d = b.Snapshot.Decide(rq, gates)
		}
		if decision, ok := h.previewContent(r, b, rq, item.Value); ok {
			d = decision
		}
		if decision, ok := h.previewRecovery(r, rq, item); ok {
			d = decision
		}
		if strings.HasPrefix(rq.Action, "settings.") && strings.HasSuffix(rq.Action, ".edit") {
			d = settingDecision(r, b, rq, item.Value)
			if rq.Action == "settings.resources.edit" && d.Status == access.Permitted {
				next := b.Server.Object.DeepCopy()
				path := fieldPath("resources", rq.Selector.Field)
				if item.Value == nil {
					unstructured.RemoveNestedField(next.Object, path...)
				} else if err := unstructured.SetNestedField(next.Object, item.Value, path...); err != nil {
					d.Status = access.Unavailable
				}
				if !withinResourceLimits(next, b.Server.ContentTemplate()) {
					d.Status = access.Unavailable
				}
			}
			if rq.Action == "settings.security.edit" && d.Status == access.Permitted {
				live := b.Server.Object
				next := live.DeepCopy()
				path := fieldPath("security", rq.Selector.Field)
				if item.Value == nil {
					unstructured.RemoveNestedField(next.Object, path...)
				} else if err := unstructured.SetNestedField(next.Object, item.Value, path...); err != nil {
					d.Status = access.Unavailable
				}
				if validateSecurityOverride(r.Context(), b.Server.Target.Cluster, live.GetNamespace(), next, live) != nil ||
					validateSecurityRootRule(r.Context(), h.reg, b.Server.Target.Cluster, next, live) != nil {
					d.Status = access.Denied
				}
			}
		}
		if !b.Snapshot.PrimaryAdmin {
			// The current user can inspect their operation; review inventory
			// and the authors/subjects of admin Blocks stay privileged.
			d.Blocks = nil
			d.Grants = nil
			d.Needed = nil
		}
		out = append(out, d)
	}
	if !h.settingsCurrent(r, b) {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, out)
}
