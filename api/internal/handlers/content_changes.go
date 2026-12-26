package handlers

import (
	"context"
	"net/http"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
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

func canRequestPack(ctx context.Context, b access.Binding, id string, op sa.Operation) bool {
	restart := []access.Request{{Action: "power.restart", Operation: access.Projection("power.restart")}}
	return contentSelectionSafe(b, sa.PackAlias) && access.ContentDecision(ctx, b, id, op, true, restart).Status == access.Permitted
}

// The scoped status view can offer the backup option only for a pack
// change available on this exact server. The final provider, version and
// requested effects still need approval when the user submits the change.
func canOfferPackBackup(ctx context.Context, b access.Binding) bool {
	if modpackChangeInProgress(b.Server.Object) {
		return false
	}
	change := sa.Operation{Transport: "HTTP", Name: "POST /servers/{name}/modpack"}
	if currentModpack(b.Server.Object) == nil {
		return canRequestPack(ctx, b, "content.packInstall", change)
	}
	remove := sa.Operation{Transport: "HTTP", Name: "DELETE /servers/{name}/modpack"}
	return canRequestPack(ctx, b, "content.packReplace", change) || canRequestPack(ctx, b, "content.packRemove", remove)
}

func (h *registryHandler) admitPack(req *http.Request, t *modTarget, id string, backup bool, op sa.Operation) (packDestination, bool) {
	destination, status := packApproval(req, t, id, backup, op)
	return destination, status == http.StatusOK
}

// Only callers who can see the complete destination state should learn
// that a backup is unavailable. All scoped denials look alike.
func requirePackApproval(w http.ResponseWriter, req *http.Request, t *modTarget, id string, backup bool, op sa.Operation) (packDestination, bool) {
	destination, status := packApproval(req, t, id, backup, op)
	if status == http.StatusOK && destinationIdentityMatches(req, destination.uid) {
		return destination, true
	}
	if status == http.StatusBadRequest {
		httperr.WriteMessage(w, req, messages.New("server.modpack.backup_unavailable", nil))
	} else {
		http.Error(w, "modpack change forbidden", http.StatusForbidden)
	}
	return packDestination{}, false
}

func packApproval(req *http.Request, t *modTarget, id string, backup bool, op sa.Operation) (packDestination, int) {
	var destination packDestination
	b, bound := access.ServerFrom(req.Context())
	if !bound || !canRequestPack(req.Context(), b, id, op) {
		return destination, http.StatusForbidden
	}
	if !backup {
		return destination, http.StatusOK
	}
	name, uid := recoveryPointDestination(req.Context(), t.k, b)
	if name == "" || uid == "" {
		if detailedPackView(b) {
			if live, ok := t.currentBinding(req.Context()); ok && detailedPackView(live) && canRequestPack(req.Context(), live, id, op) {
				return destination, http.StatusBadRequest
			}
		}
		return destination, http.StatusForbidden
	}
	if !canUsePackDestination(req.Context(), b, name) {
		return destination, http.StatusForbidden
	}
	return packDestination{name, uid}, http.StatusOK
}

func canUsePackDestination(ctx context.Context, b access.Binding, name string) bool {
	job := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"strategy": "restic-snapshot", "repoRef": map[string]any{"name": name}}}}
	return recoveryAllowed(ctx, b, "backups.create", access.Projection("backups.create"), job)
}

// Registry calls and Kubernetes conflict retries can outlive the permissions
// under which the pack was selected. Recheck all effects and the originally
// admitted repository UID immediately before each attempted update.
func (h *registryHandler) pinPack(req *http.Request, t *modTarget, id string, backup bool, op sa.Operation, expected packDestination, changeVersion *string) {
	t.approve = func(ctx context.Context, live access.Binding) bool {
		check := req.WithContext(access.WithBinding(ctx, live))
		current, ok := h.admitPack(check, t, id, backup, op)
		if !ok || current != expected {
			return false
		}
		return changeVersion == nil || canSelectPackVersion(check, live, *changeVersion)
	}
}

func (h *registryHandler) admitPackVersion(req *http.Request, prov providerCfg, body *modpackInstallBody, entry map[string]any) error {
	b, bound := access.ServerFrom(req.Context())
	if !bound {
		return errNoRegistry
	}
	p, ok := h.providerFor(req.Context(), prov)
	if !ok {
		return errNoRegistry
	}
	loader, gv := loaderGameVersion(entry)
	versions, err := p.Versions(req.Context(), body.Project, registry.Filter{Loader: loader, GameVersion: gv, ProjectType: "modpack"})
	if err != nil {
		return err
	}
	if body.Version == "" && len(versions) > 0 {
		body.Version = versions[0].ID
	}
	if !validProjectID(body.Version) || !modpackVersionRe.MatchString(body.Version) {
		return errServerVersionMismatch
	}
	v, unique := catalogVersion(versions, body.Version)
	if unique && matchesRuntime(v, loader, gv) {
		return nil
	}
	if !unique && slices.ContainsFunc(versions, func(v registry.Version) bool { return v.ID == body.Version }) {
		return errServerVersionMismatch // Ambiguous IDs cannot become unique in a second response.
	}
	if gv == "" || loader == "" || isCustomEntry(entry) {
		return errServerVersionMismatch
	}
	// Spec 035 allows a version unavailable for the exact game release on
	// a compatible runtime. The candidate must still have the same loader.
	versions, err = p.Versions(req.Context(), body.Project, registry.Filter{Loader: loader, ProjectType: "modpack"})
	if err != nil {
		return err
	}
	v, unique = catalogVersion(versions, body.Version)
	if !unique || !entryRunsClosest(b.Server.ContentTemplate(), entry, v) {
		return errServerVersionMismatch
	}
	return nil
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
	if !contentSelectionSafe(b, sa.IDAlias) {
		return false
	}
	for _, id := range ids {
		if access.ContentDecision(req.Context(), b, id, op, true, []access.Request{{Action: "power.restart", Operation: access.Projection("power.restart")}}).Status != access.Permitted {
			return false
		}
	}
	return true
}
