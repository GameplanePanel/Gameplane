package handlers

import (
	"context"
	"slices"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// evaluateServer resolves the same live policy used by targeted middleware
// before projecting a collection item. The original Kubernetes object never
// becomes the response to an unauthorized or unavailable lookup.
func evaluateServer(ctx context.Context, rt *access.Runtime, actor int64, cl, ns string, obj *unstructured.Unstructured) (access.Binding, bool) {
	s, err := rt.CurrentInventory(ctx, cl, ns, obj)
	if err != nil {
		return access.Binding{}, false
	}
	snap, err := access.Load(ctx, rt.Store, actor, s.Target)
	if err != nil {
		return access.Binding{}, false
	}
	b := access.Binding{Server: s, Snapshot: snap}
	return b, snap.Decide(access.Request{Action: "server.view", Operation: access.Projection("server.view")}, s.Gates(ctx)).Status == access.Permitted
}

func projectServers(ctx context.Context, rt *access.Runtime, cl, ns string, list *unstructured.UnstructuredList, cfgRules *configRuleCache) {
	items := make([]unstructured.Unstructured, 0, len(list.Items))
	u := auth.UserFromContext(ctx)
	if u != nil {
		for i := range list.Items {
			b, ok := evaluateServer(ctx, rt, u.ID, cl, ns, &list.Items[i])
			if ok {
				items = append(items, *projectCurrentServer(ctx, b, cfgRules))
			}
		}
	}
	list.Items = items
	// Kubernetes pagination metadata counts entries from its broader collection.
	list.SetRemainingItemCount(nil)
	list.SetContinue("")
}

func projectCurrentServer(ctx context.Context, b access.Binding, cfgRules *configRuleCache) *unstructured.Unstructured {
	current := b.Server.Object.DeepCopy()
	gateStaleAgent(current)
	cfgRules.redact(ctx, current)
	return projectServer(ctx, b, current)
}

func projectServer(ctx context.Context, b access.Binding, original *unstructured.Unstructured) *unstructured.Unstructured {
	if b.Snapshot.FullBaselineRead() {
		obj := original.DeepCopy()
		annotations := obj.GetAnnotations()
		delete(annotations, collaboratorsAnnotation)
		delete(annotations, collaboratorNamesAnnotation)
		delete(annotations, transferReceiptAnnotation)
		obj.SetAnnotations(annotations)
		return obj
	}
	// Generic labels, annotations, status messages and nested kube references
	// can contain secrets, player names, paths or siblings. Start with the
	// three basic status fields and add only explicitly readable selectors.
	obj := &unstructured.Unstructured{Object: map[string]any{}}
	obj.SetAPIVersion(original.GetAPIVersion())
	obj.SetKind(original.GetKind())
	obj.SetName(original.GetName())
	obj.SetNamespace(original.GetNamespace())
	obj.SetUID(original.GetUID())
	obj.SetResourceVersion(original.GetResourceVersion())
	for _, p := range [][]string{{"status", "phase"}, {"spec", "templateRef", "name"}} {
		copyProjection(obj, original, p)
	}
	count := access.Request{Action: "players.count", Operation: access.Projection("players.count")}
	if b.Snapshot.Decide(count, b.Server.Gates(ctx)).Status == access.Permitted {
		for _, key := range []string{"playersOnline", "playersMax"} {
			copyProjection(obj, original, []string{"status", "agent", key})
		}
	}
	for _, section := range []string{"general", "version", "resources", "networking", "security", "lifecycle", "placement", "game", "environment"} {
		action := "settings." + section + ".view"
		for _, id := range b.Server.SettingsFields(action) {
			r := b.Server.Request(action, sa.Selector{Field: id}, access.Projection(action))
			if b.Snapshot.Decide(r, b.Server.Gates(ctx)).Status != access.Permitted {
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
					v, found, _ := unstructured.NestedString(original.Object, path...)
					if found && v != "" {
						_ = unstructured.SetNestedField(obj.Object, configRedactedMarker, path...)
					}
					continue
				}
			}
			copyProjection(obj, original, path)
		}
	}
	return obj
}

func copyProjection(dst, src *unstructured.Unstructured, path []string) {
	value, found, err := unstructured.NestedFieldCopy(src.Object, path...)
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
func detailActions(ctx context.Context, b access.Binding) []string {
	gates := b.Server.Gates(ctx)
	permitted := map[string]bool{}
	check := func(id string, sel sa.Selector, op sa.Operation) {
		if !permitted[id] && b.Snapshot.Decide(b.Server.Request(id, sel, op), gates).Status == access.Permitted {
			permitted[id] = true
		}
	}
	for _, rq := range access.PreviewRequests(b.Snapshot, b.Snapshot) {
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
		if id == "version" {
			return []string{"spec", "version"}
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
