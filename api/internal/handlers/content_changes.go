package handlers

import (
	"context"
	"net/http"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/registry"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

type packDestination struct{ name, uid string }

const (
	packDestinationName = "gameplane.local/modpack-backup-destination-name"
	packDestinationUID  = "gameplane.local/modpack-backup-destination-uid"
)

func (p packDestination) stamp(server *unstructured.Unstructured) {
	a := server.GetAnnotations()
	if a == nil {
		a = map[string]string{}
	}
	delete(a, packDestinationName)
	delete(a, packDestinationUID)
	if p.uid != "" {
		a[packDestinationName], a[packDestinationUID] = p.name, p.uid
	}
	server.SetAnnotations(a)
}

func (h *registryHandler) admitPack(req *http.Request, t *modTarget, id string, backup bool, op sa.Operation) (packDestination, bool) {
	var destination packDestination
	b, bound := access.ServerFrom(req.Context())
	if !bound {
		return destination, true
	}
	if access.ContentDecision(req.Context(), b, id, op, true, []access.Request{{Action: "power.restart", Operation: access.Projection("power.restart")}}).Status != access.Permitted {
		return destination, false
	}
	if !backup {
		return destination, true
	}
	name := h.backupDestinationName(req, t)
	if name == "" {
		return destination, false
	}
	job := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"strategy": "restic-snapshot", "repoRef": map[string]any{"name": name}}}}
	uid, ok := approvedRepository(req.Context(), t.k, b, job)
	if !ok || uid == "" || !recoveryAllowed(req.Context(), b, "backups.create", access.Projection("backups.create"), job) {
		return destination, false
	}
	return packDestination{name, uid}, true
}

// Registry calls and Kubernetes conflict retries can outlive the permissions
// under which the pack was selected. Recheck all effects and the originally
// admitted repository UID immediately before each attempted update.
func (h *registryHandler) pinPack(req *http.Request, t *modTarget, id string, backup bool, op sa.Operation, expected packDestination, changeVersion string) {
	t.approve = func(ctx context.Context, live access.Binding) bool {
		check := req.WithContext(access.WithBinding(ctx, live))
		current, ok := h.admitPack(check, t, id, backup, op)
		if !ok || current != expected {
			return false
		}
		if changeVersion != "" {
			const action = "settings.version.edit"
			selection := live.Server.Request(action, sa.Selector{Field: "version"}, access.Projection(action))
			if settingDecision(check, live, selection, changeVersion).Status != access.Permitted {
				return false
			}
		}
		return true
	}
}

func (h *registryHandler) admitPackVersion(req *http.Request, prov providerCfg, body *modpackInstallBody, entry map[string]any) bool {
	if _, bound := access.ServerFrom(req.Context()); !bound {
		return true
	}
	p, ok := h.providerFor(req.Context(), prov)
	if !ok {
		return false
	}
	loader, gv := loaderGameVersion(entry)
	versions, err := p.Versions(req.Context(), body.Project, registry.Filter{Loader: loader, GameVersion: gv, ProjectType: "modpack"})
	if err != nil {
		return false
	}
	if body.Version == "" && len(versions) > 0 {
		body.Version = versions[0].ID
	}
	_, unique := catalogVersion(versions, body.Version)
	return validProjectID(body.Version) && modpackVersionRe.MatchString(body.Version) && unique
}

func changedModIDs(before, after []ModID) ([]string, bool) {
	index := func(ids []ModID) (map[string]string, bool) {
		m := map[string]string{}
		for _, item := range ids {
			if item.ID == "" {
				return nil, false
			}
			if _, dup := m[item.ID]; dup {
				return nil, false
			}
			m[item.ID] = item.Name
		}
		return m, true
	}
	a, ok := index(before)
	if !ok {
		return nil, false
	}
	b, ok := index(after)
	if !ok {
		return nil, false
	}
	added, changed, removed := false, false, false
	var oldCommon, newCommon []string
	for _, item := range before {
		if _, found := b[item.ID]; !found {
			removed = true
		} else {
			oldCommon = append(oldCommon, item.ID)
		}
	}
	for _, item := range after {
		label, found := a[item.ID]
		if !found {
			added = true
		} else {
			newCommon = append(newCommon, item.ID)
			changed = changed || label != item.Name
		}
	}
	changed = changed || !slices.Equal(oldCommon, newCommon)
	var actions []string
	for _, pair := range []struct {
		id     string
		needed bool
	}{{"content.install", added}, {"content.update", changed}, {"content.remove", removed}} {
		if pair.needed {
			actions = append(actions, pair.id)
		}
	}
	return actions, true
}

func permitModIDs(req *http.Request, b access.Binding, before, after []ModID, op sa.Operation) bool {
	ids, ok := changedModIDs(before, after)
	if !ok {
		return false
	}
	if len(ids) == 0 {
		return b.Snapshot.Decide(access.Request{Action: "content.view", Operation: access.Projection("content.view")}, b.Server.Gates(req.Context())).Status == access.Permitted
	}
	for _, id := range ids {
		if access.ContentDecision(req.Context(), b, id, op, true, []access.Request{{Action: "power.restart", Operation: access.Projection("power.restart")}}).Status != access.Permitted {
			return false
		}
	}
	return true
}
