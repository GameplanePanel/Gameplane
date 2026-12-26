package handlers

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// evaluateServer resolves the same live policy used by targeted middleware
// before projecting a collection item. The original Kubernetes object never
// becomes the response to an unauthorized or unavailable lookup.
func evaluateServer(ctx context.Context, rt *access.Runtime, actor int64, cl, ns string, obj *unstructured.Unstructured) (access.Binding, bool) {
	if !accessRuntimeReady(rt) || actor <= 0 || ctx.Err() != nil {
		return access.Binding{}, false
	}
	s, err := rt.CurrentInventory(ctx, cl, ns, obj)
	if err != nil {
		return access.Binding{}, false
	}
	return rt.ServerView(ctx, actor, s)
}

// Return values and field permissions from the same live resolution. A
// concurrent policy change needs a fresh request, even on the same UID.
func currentServerDetail(ctx context.Context, prior access.Binding, cluster, namespace, name string) (access.Binding, bool) {
	target := prior.Server.Target
	if prior.ReadCurrent == nil || target.Cluster != cluster || target.Namespace != namespace || target.Name != name {
		return access.Binding{}, false
	}
	live, ok := prior.ReadCurrent(ctx)
	return live, ok && prior.Snapshot.SameAuthority(live.Snapshot)
}

// Call currentCollections after the last namespace's rows are collected.
func projectServerRows(ctx context.Context, list *unstructured.UnstructuredList, read *collectionRead, refs []access.InventoryRef) {
	items := make([]unstructured.Unstructured, 0, len(refs))
	if read != nil {
		views := read.rt.InventoryViews(ctx, read.pin, read.id, refs, !incompleteInventory(list, len(refs), 0))
		for i := range refs {
			b, ok := views[i]
			if ok && read.record(b.Server.Object, b.Snapshot) {
				items = append(items, *projectCurrentServer(ctx, b))
			}
		}
	}
	list.Items = items
}

func projectCurrentServer(ctx context.Context, b access.Binding) *unstructured.Unstructured {
	// All redaction runs on one owned copy. The authorization gates still
	// read the original server, including its unmodified nested fields.
	current := b.Server.Object.DeepCopy()
	gateStaleAgent(current)
	// Re-reading an unpinned template here could classify a password as
	// ordinary after authorization, or wait on Kubernetes after revocation.
	redactServerConfig(current, func() configRules {
		return effectiveConfigRules(current, b.Server.ContentTemplate())
	})

	gates := b.Server.Gates(ctx)
	count := access.Request{Action: "players.count", Operation: access.Projection("players.count")}
	showCount := b.Snapshot.Decide(count, gates).Status == access.Permitted
	if b.Snapshot.FullBaselineRead() {
		restrictAddressStatus(current)
		annotations := current.GetAnnotations()
		delete(annotations, collaboratorsAnnotation)
		delete(annotations, collaboratorNamesAnnotation)
		delete(annotations, transferReceiptAnnotation)
		current.SetAnnotations(annotations)
		if !showCount {
			unstructured.RemoveNestedField(current.Object, "status", "agent", "playersOnline")
			unstructured.RemoveNestedField(current.Object, "status", "agent", "playersMax")
		}
		return current
	}
	// Generic labels, annotations, status messages and nested kube references
	// can contain secrets, player names, paths or siblings. Start with the
	// three basic status fields and add only explicitly readable selectors.
	obj := &unstructured.Unstructured{Object: map[string]any{}}
	obj.SetAPIVersion(current.GetAPIVersion())
	obj.SetKind(current.GetKind())
	obj.SetName(current.GetName())
	obj.SetNamespace(current.GetNamespace())
	obj.SetUID(current.GetUID())
	obj.SetResourceVersion(current.GetResourceVersion())
	for _, p := range [][]string{{"status", "phase"}, {"spec", "templateRef", "name"}} {
		copyProjection(obj, current, p)
	}
	if showCount {
		for _, key := range []string{"playersOnline", "playersMax"} {
			copyProjection(obj, current, []string{"status", "agent", key})
		}
	}
	for _, section := range []string{"general", "version", "resources", "networking", "security", "lifecycle", "placement", "game", "environment"} {
		action := "settings." + section + ".view"
		op := access.Projection(action)
		for _, id := range b.Server.SettingsFields(action) {
			r := b.Server.Request(action, sa.Selector{Field: id}, op)
			if b.Snapshot.Decide(r, gates).Status != access.Permitted {
				continue
			}
			path := fieldPath(section, id)
			if len(path) == 0 {
				continue
			}
			if section == "game" || section == "environment" {
				if b.Snapshot.SettingBlocked(b.Server, id, false) {
					continue
				}
				if b.Server.SecretSetting(id) {
					v, found, _ := unstructured.NestedString(current.Object, path...)
					if found && v != "" {
						_ = unstructured.SetNestedField(obj.Object, configRedactedMarker, path...)
					}
					continue
				}
			}
			if section == "version" && id == "version" {
				if id, valid := access.SelectedVersion(current); valid {
					_ = setServerVersion(obj, id)
				}
				continue
			}
			copyProjection(obj, current, path)
		}
	}
	return obj
}

func copyProjection(dst, src *unstructured.Unstructured, path []string) {
	// SetNestedField deep-copies maps and slices into the destination.
	value, found, err := unstructured.NestedFieldNoCopy(src.Object, path...)
	if found && err == nil {
		_ = unstructured.SetNestedField(dst.Object, value, path...)
	}
}

func effectiveFleetAccess(ctx context.Context, b access.Binding) fleetServerAccess {
	g := b.Server.Gates(ctx)
	can := func(id string) bool {
		return b.Snapshot.Decide(access.Request{Action: id, Operation: access.Projection(id)}, g).Status == access.Permitted
	}
	power := []string{}
	for _, verb := range []string{"start", "stop", "restart", "wake"} {
		if can("power." + verb) {
			power = append(power, verb)
		}
	}
	return fleetServerAccess{
		CanWrite: b.Snapshot.HasFleet("servers:write"), CanControl: len(power) > 0, Power: &power,
		CanConsole: can("console.send") || b.Snapshot.Decide(access.Request{Action: "console.send", Operation: sa.Operation{Transport: "WebSocket", Name: "/ws/servers/{name}/console-pty"}}, g).Status == access.Permitted, CanDelete: b.Snapshot.OwnerAuthority(g), IsOwner: b.Server.Target.OwnerID == b.Snapshot.UserID,
		CanViewMembers: can("members.view"),
	}
}

// detailActions supplies navigation and immediate controls for one verified
// target. The decision for a particular file, child or proposed setting still
// depends on the request's selectors, resource identity and proposed values.
func detailActions(r *http.Request, b access.Binding) []string {
	ctx := r.Context()
	gates := b.Server.Gates(ctx)
	permitted := map[string]bool{}
	check := func(id string, sel sa.Selector, op sa.Operation) {
		if !permitted[id] && b.Snapshot.Decide(b.Server.Request(id, sel, op), gates).Status == access.Permitted {
			permitted[id] = true
		}
	}
	for _, rq := range access.PreviewRequests(b.Snapshot, b.Snapshot, gates) {
		if strings.HasPrefix(rq.Action, "files.") || (strings.HasPrefix(rq.Action, "settings.") && strings.HasSuffix(rq.Action, ".view")) {
			continue
		}
		check(rq.Action, rq.Selector, rq.Operation)
	}
	for _, section := range []string{"general", "version", "resources", "networking", "security", "lifecycle", "placement", "game", "environment"} {
		id := "settings." + section + ".view"
		for _, field := range b.Server.SettingsFields(id) {
			if (section != "environment" && section != "game") || !b.Snapshot.SettingBlocked(b.Server, field, false) {
				check(id, sa.Selector{Field: field}, access.Projection(id))
			}
		}
	}
	// Version changes depend on the proposed value. Expose only the
	// editor hint here and let each choice go through the preview.
	delete(permitted, "settings.version.edit")
	if isPanelSession(ctx) && permitted["settings.version.view"] {
		for _, field := range b.Server.SettingsFields("settings.version.edit") {
			if describeSetting(r, b, "version", field, false).Editable {
				permitted["settings.version.edit"] = true
				break
			}
		}
	}
	for _, metric := range b.Server.MetricIDs() {
		check("metrics.view", sa.Selector{Field: metric}, access.Projection("metrics.view"))
	}
	for _, command := range b.Server.CommandIDs() {
		check("actions.run", sa.Selector{ActionID: command}, access.Projection("actions.run"))
	}
	check("console.send", sa.Selector{}, sa.Operation{Transport: "WebSocket", Name: "/ws/servers/{name}/console-pty"})
	policy, ok := b.Snapshot.FilePolicy(ctx, b.Server, false)
	if ok {
		for _, id := range []string{"files.list", "files.read"} {
			if policy.Reachable(id, ".") {
				permitted[id] = true
			}
		}
	}
	for _, kind := range []string{"backups", "restores", "schedules"} {
		id := kind + ".view"
		if access.RecoveryDecision(ctx, b, id, access.Projection(id), nil, true).Status == access.Permitted {
			permitted[id] = true
		}
	}
	recoveryContentEntryPoints(ctx, b, permitted)
	out := make([]string, 0, len(permitted))
	for id := range permitted {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

func fieldPath(section, id string) []string {
	switch section {
	case "general":
		if id == "description" {
			return []string{"metadata", "annotations", "gameplane.local/description"}
		}
	case "version":
		if id == "version" || id == "templateRollout" {
			return []string{"spec", id}
		}
	case "game", "environment":
		return []string{"spec", "config", id}
	case "security":
		return []string{"spec", "security", id}
	case "resources":
		if strings.HasPrefix(id, "storage.") {
			return append([]string{"spec"}, strings.Split(id, ".")...)
		}
		return append([]string{"spec", "resources"}, strings.Split(id, ".")...)
	case "placement", "lifecycle":
		return append([]string{"spec"}, strings.Split(id, ".")...)
	case "networking":
		if id == "tunnel.credentials" {
			return nil
		} // presence uses the redacted credential endpoint
		return append([]string{"spec", "networking"}, strings.Split(id, ".")...)
	}
	return nil
}
