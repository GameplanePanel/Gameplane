package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func readTargetSelections(ctx context.Context, q db.Reader, role string) (map[string][]string, error) {
	rows, err := q.QueryContext(ctx, "SELECT permission,target_uid FROM workload_permission_targets WHERE role_name=? ORDER BY permission,target_uid", role)
	if err != nil {
		return nil, fmt.Errorf("read role target selections: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string][]string{}
	for rows.Next() {
		var key, uid string
		if err := rows.Scan(&key, &uid); err != nil {
			return nil, fmt.Errorf("scan role target selection: %w", err)
		}
		out[key] = append(out[key], uid)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate role target selections: %w", err)
	}
	return out, nil
}

func validateWorkloadSelections(role workloadRole) error {
	for key := range role.Selections {
		if !panelWorkloadChoice(key) || !slices.Contains(role.Permissions, key) {
			return errScopeEligibility
		}
	}
	for _, key := range role.Permissions {
		if panelWorkloadChoice(key) {
			def, _ := rbac.LookupFleetPermission(key)
			if key == "servers:security" && len(role.Selections[key]) == 0 {
				return errScopeEligibility
			}
			if err := def.Selection.Validate(role.Selections[key]); err != nil {
				return errScopeEligibility
			}
		}
	}
	return nil
}

type fleetTargetOption struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Namespace string `json:"namespace,omitempty"`
}

func (h *userHandler) fleetTargetOptions(ctx context.Context, id scope.WorkloadIdentity, keys []string) (map[string][]fleetTargetOption, error) {
	return h.targetOptions(ctx, auth.UserFromContext(ctx), id, keys, auth.SelectedFleetTargets)
}

type targetSelectionReader func(context.Context, db.Reader, int64, scope.WorkloadIdentity, string) (map[string]bool, error)

func (h *userHandler) targetOptions(ctx context.Context, u *auth.User, id scope.WorkloadIdentity, keys []string, read targetSelectionReader) (map[string][]fleetTargetOption, error) {
	out := map[string][]fleetTargetOption{}
	if u == nil || !id.Verified() {
		return nil, errScopeDenied
	}
	reg, _ := h.clusters.(*kube.Registry)
	for _, key := range keys {
		if !panelWorkloadChoice(key) {
			continue
		}
		allowed, err := read(ctx, h.db.DB, u.ID, id, key)
		if err != nil {
			return nil, err
		}
		grant := func(uid string) bool { return uid != "" && (u.IsPrimaryAdmin() || allowed[uid]) }
		if key == "servers:security" {
			def, _ := rbac.LookupFleetPermission(key)
			for _, v := range def.Selection.Fields {
				if grant(v) {
					out[key] = append(out[key], fleetTargetOption{ID: v, Name: v})
				}
			}
			continue
		}
		if reg == nil || (!u.IsPrimaryAdmin() && len(allowed) == 0) {
			continue
		}
		k, ok := reg.Get(id.Cluster)
		if !ok || k == nil || k.Typed == nil || (key == "templates:use" || key == dnsPublishKey) && k.Dynamic == nil {
			return nil, errScopeChanged
		}
		if key == "templates:use" {
			list, err := k.Dynamic.Resource(kube.GVRs["templates"]).List(ctx, metav1.ListOptions{})
			if err != nil {
				return nil, err
			}
			if list == nil {
				return nil, errScopeChanged
			}
			for _, v := range list.Items {
				if grant(string(v.GetUID())) && v.GetName() != "" && v.GetNamespace() == "" && v.GetDeletionTimestamp() == nil {
					name, _, _ := unstructured.NestedString(v.Object, "spec", "displayName")
					if name == "" {
						name = v.GetName()
					}
					out[key] = append(out[key], fleetTargetOption{ID: string(v.GetUID()), Name: name})
				}
			}
			continue
		}
		if key == dnsPublishKey {
			zones, err := listDNSZones(ctx, k, id.Cluster)
			if err != nil {
				return nil, err
			}
			for i := range zones {
				zone := strAt(&zones[i], "spec", "zone")
				if uid := string(zones[i].GetUID()); grant(uid) && zone != "" && zones[i].GetDeletionTimestamp() == nil {
					out[key] = append(out[key], fleetTargetOption{ID: uid, Name: zone})
				}
			}
			continue
		}
		namespaces := []string{id.Namespace}
		if id.Namespace == "*" {
			namespaces = scope.AllowedNamespaces
		}
		for _, ns := range namespaces {
			list, err := k.Typed.CoreV1().Secrets(ns).List(ctx, metav1.ListOptions{LabelSelector: destinationLabel + "=true"})
			if err != nil {
				return nil, err
			}
			if list == nil {
				return nil, errScopeChanged
			}
			for i := range list.Items {
				v := &list.Items[i]
				if grant(string(v.UID)) && eligibleRepository(v, ns) {
					out[key] = append(out[key], fleetTargetOption{ID: string(v.UID), Name: v.Name, Namespace: ns})
				}
			}
		}
	}
	return out, nil
}

func (h *userHandler) verifyFleetChoices(ctx context.Context, id scope.WorkloadIdentity, choices map[string][]string) error {
	keys := []string{}
	for key := range choices {
		keys = append(keys, key)
	}
	allowed, err := h.fleetTargetOptions(ctx, id, keys)
	if err != nil {
		return err
	}
	for key, ids := range choices {
		for _, uid := range ids {
			if !slices.ContainsFunc(allowed[key], func(v fleetTargetOption) bool { return v.ID == uid }) {
				return errScopeEligibility
			}
		}
	}
	return nil
}

// A matching persisted registration and namespace generation is required on
// each decision. A broad template reader can select any live template at
// that placement, while a narrow user can select only reviewed object UIDs.
func selectedUIDs(ctx context.Context, rt *access.Runtime, u *auth.User, cl, ns, key string) (map[string]bool, error) {
	selected := map[string]bool{}
	if rt == nil || !u.Can(key, true, cl, ns) {
		return selected, nil
	}
	target, err := rt.Registry.ResolveWorkloadScope(ctx, cl, ns)
	if err != nil {
		return nil, err
	}
	if u.IsPrimaryAdmin() && key == "servers:security" {
		def, _ := rbac.LookupFleetPermission(key)
		for _, v := range def.Selection.Fields {
			selected[v] = true
		}
		return selected, nil
	}
	return auth.SelectedFleetTargets(ctx, rt.Store.DB, u.ID, target, key)
}

func permitProvision(req *http.Request, k *kube.Client, ns string, obj *unstructured.Unstructured) error {
	return permitProvisionAt(req.Context(), k, scope.RequestedCluster(req), ns, obj)
}

func provisionTargetReady(ctx context.Context, rt *access.Runtime, k *kube.Client, cl, ns string, obj *unstructured.Unstructured) bool {
	if !accessRuntimeReady(rt) || !isPanelSession(ctx) || !workloadClientReady(k) || ctx.Err() != nil ||
		auth.UserFromContext(ctx).ID <= 0 || obj == nil || ns == "" || ns == "*" || obj.GetNamespace() != "" && obj.GetNamespace() != ns {
		return false
	}
	current, ok := rt.Registry.Get(cl)
	return ok && current == k
}

func permitProvisionAt(ctx context.Context, k *kube.Client, cl, ns string, obj *unstructured.Unstructured) error {
	rt := access.RuntimeFrom(ctx)
	if !provisionTargetReady(ctx, rt, k, cl, ns, obj) {
		return errScopeDenied
	}
	u := auth.UserFromContext(ctx)
	// Full writers still pass validateSnapshotDataSource during admission.
	// Provision-only callers can supply only the storage size below.
	if !rbac.InfrastructureAllowed(u, cl, ns, "servers:create", "servers:write") {
		return errScopeDenied
	}
	if !u.Can("servers:write", true, cl, ns) {
		spec, _, _ := unstructured.NestedMap(obj.Object, "spec")
		// Create, clone and CSI restore separately authorize backup policy
		// and each content effect on the final destination before dispatch.
		for field := range spec {
			switch field {
			case "name", "description", "templateRef", "version", "customVersion", "config", "storage", "networking", "resources", "security", "backupPolicy", "mods", "modpack":
			default:
				return errScopeDenied
			}
		}
		// Workload-owned metadata on a new server comes from the API/operator.
		for _, group := range []struct {
			section string
			allowed []string
		}{
			{"templateRef", []string{"name"}},
			{"storage", []string{"size"}},
			{"customVersion", []string{"version", "loader"}},
			{"resources", []string{"limits", "requests"}},
		} {
			fields, _, err := unstructured.NestedMap(obj.Object, "spec", group.section)
			if err != nil {
				return errScopeDenied
			}
			for name := range fields {
				if !slices.Contains(group.allowed, name) {
					return errScopeDenied
				}
			}
		}
		if len(obj.GetLabels()) != 0 || len(obj.GetAnnotations()) != 0 {
			return errScopeDenied
		}
	}
	return checkProvisionTemplateAt(ctx, k, cl, ns, obj)
}

func checkProvisionTemplateAt(ctx context.Context, k *kube.Client, cl, ns string, obj *unstructured.Unstructured) error {
	rt := access.RuntimeFrom(ctx)
	if !provisionTargetReady(ctx, rt, k, cl, ns, obj) {
		return errScopeDenied
	}
	u := auth.UserFromContext(ctx)
	if !rbac.InfrastructureAllowed(u, cl, ns, "servers:create", "servers:write") {
		return errScopeDenied
	}
	name := strAt(obj, "spec", "templateRef", "name")
	if name == "" {
		return errors.New("a template is required")
	}
	tmpl, err := k.Dynamic.Resource(kube.GVRs["templates"]).Get(ctx, name, metav1.GetOptions{})
	if err != nil || tmpl == nil || tmpl.GetUID() == "" || tmpl.GetName() != name || tmpl.GetNamespace() != "" || tmpl.GetDeletionTimestamp() != nil {
		return errScopeDenied
	}
	if !u.Can("templates:read", true, cl, "") {
		uids, err := selectedUIDs(ctx, rt, u, cl, ns, "templates:use")
		if err != nil {
			return err
		}
		if !uids[string(tmpl.GetUID())] {
			return errScopeDenied
		}
		ann := obj.GetAnnotations()
		if ann == nil {
			ann = map[string]string{}
		}
		ann["gameplane.local/provisioned-template-uid"] = string(tmpl.GetUID())
		obj.SetAnnotations(ann)
	}
	if !access.CatalogSelectionAllowed(tmpl, obj) {
		return errScopeDenied
	}
	return nil
}

func placementTemplate(obj unstructured.Unstructured) unstructured.Unstructured {
	source, _ := obj.Object["spec"].(map[string]any)
	rules, valid := sa.ModConfigurationAliases(source)
	_, credentials, verified := sa.TemplatePasswords(source)
	spec := access.VersionChoices(source)
	for _, key := range []string{"displayName", "game", "description", "categories", "version", "icon", "ports", "resources", "storage"} {
		if v, found, _ := unstructured.NestedFieldCopy(obj.Object, "spec", key); found {
			spec[key] = v
		}
	}
	entries, found, _ := unstructured.NestedSlice(obj.Object, "spec", "configSchema")
	if found {
		out := []any{}
		for _, entry := range entries {
			item, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			row := map[string]any{}
			for _, field := range []string{"name", "displayName", "type", "description", "required", "enum", "min", "max", "minLength", "maxLength", "placeholder", "applyOnRestart"} {
				if v, ok := item[field]; ok {
					row[field] = v
				}
			}
			name, _ := item["name"].(string)
			rule := rules[name]
			if !valid {
				row["contentControl"] = "protected"
			} else if control := rule.Control(); control != "" {
				row["contentControl"] = control
			}
			if !valid || !verified || credentials[name] {
				row["type"] = "password"
				delete(row, "enum")
				delete(row, "placeholder")
			} else if v, ok := item["default"]; ok && rule.DisplayDefault(v) {
				row["default"] = v
			}
			out = append(out, row)
		}
		spec["configSchema"] = out
	}
	return unstructured.Unstructured{Object: map[string]any{"apiVersion": obj.GetAPIVersion(), "kind": obj.GetKind(), "metadata": map[string]any{"name": obj.GetName(), "uid": string(obj.GetUID())}, "spec": spec}}
}
