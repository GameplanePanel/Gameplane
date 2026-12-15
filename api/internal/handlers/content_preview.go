package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// These are entry points for choosing a job, not approval of any destination
// or effect. Share the empty proposal between the fleet and single-server UI.
func recoveryCreateActions(ctx context.Context, b access.Binding) []string {
	job := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{}}}
	allowed := []string{}
	for _, id := range []string{"backups.create", "schedules.create", "restores.applyExisting"} {
		if recoveryAllowed(ctx, b, id, access.Projection(id), job) {
			allowed = append(allowed, id)
		}
	}
	return allowed
}

func recoveryContentEntryPoints(ctx context.Context, b access.Binding, permitted map[string]bool) {
	job := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{}}}
	for _, id := range recoveryCreateActions(ctx, b) {
		permitted[id] = true
	}
	for _, id := range strings.Fields("restores.upload restores.createNew schedules.edit schedules.retention schedules.retarget schedules.pause schedules.resume") {
		if access.RecoveryDecision(ctx, b, id, access.Projection(id), job, true).Status == access.Permitted {
			permitted[id] = true
		}
	}
	restart := []access.Request{{Action: "power.restart", Operation: access.Projection("power.restart")}}
	ids := declaresIDList(b.Server.ContentTemplate())
	for _, id := range strings.Fields("content.install content.update content.remove content.packInstall content.packReplace content.packRemove") {
		var effects []access.Request
		op := sa.Operation{Transport: "HTTP", Name: "POST /servers/{name}/mods/install"}
		if strings.HasPrefix(id, "content.pack") {
			active := currentModpack(b.Server.Object) != nil
			if (id == "content.packInstall") == active {
				continue
			}
			effects = restart
			op.Name = "POST /servers/{name}/modpack"
			if id == "content.packRemove" {
				op.Name = "DELETE /servers/{name}/modpack"
			}
		} else if ids {
			effects = restart
			op.Name = "PUT /servers/{name}/mods/ids"
		} else if id == "content.remove" {
			op.Name = "DELETE /servers/{name}/mods"
		}
		if access.ContentDecision(ctx, b, id, op, true, effects).Status == access.Permitted {
			permitted[id] = true
		}
	}
}

func decodePreviewValue(value, to any) bool {
	if value == nil {
		return false
	}
	raw, err := json.Marshal(value)
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return err == nil && dec.Decode(to) == nil
}

func (h settingsAccess) previewContent(r *http.Request, b access.Binding, rq access.Request, value any) (access.Decision, bool) {
	if rq.Selector != (sa.Selector{}) || !strings.HasPrefix(rq.Action, "content.") {
		return access.Decision{}, false
	}
	ctx := r.Context()
	decide := func(ok bool, effects []access.Request) access.Decision {
		return access.ContentDecision(ctx, b, rq.Action, rq.Operation, ok, effects)
	}
	if rq.Operation.Transport != "HTTP" {
		return access.Decision{}, false
	}
	restart := []access.Request{{Action: "power.restart", Operation: access.Projection("power.restart")}}
	switch rq.Operation.Name {
	case "PUT /servers/{name}/mods/ids":
		if decision := decide(true, restart); decision.Status != access.Permitted {
			return decision, true
		}
		var ids []ModID
		ok := decodePreviewValue(value, &ids) && declaresIDList(b.Server.ContentTemplate()) && len(ids) <= modIDListMaxItems
		for _, item := range ids {
			ok = ok && modIDPattern.MatchString(item.ID) && len(item.Name) <= modIDNameMaxLen
		}
		old, _, err := unstructured.NestedMap(b.Server.Object.Object, "spec", "mods")
		ok = ok && err == nil && validIDList(old)
		before := readModIDs(b.Server.Object)
		diff, valid := changedModIDs(before, ids)
		return decide(ok && valid && slices.Contains(diff, rq.Action) && permitModIDs(r, b, before, ids, rq.Operation), restart), true
	case "POST /servers/{name}/mods/install":
		if rq.Action != "content.install" && rq.Action != "content.update" {
			return access.Decision{}, false
		}
		if decision := decide(true, nil); decision.Status != access.Permitted {
			return decision, true
		}
		var ref struct{ Provider, Project, Version, File string }
		ok := h.providers != nil && decodePreviewValue(value, &ref)
		if ok {
			_, err := ContentResolver(h.providers)(ctx, b.Server, ref.Provider, ref.Project, ref.Version, ref.File)
			ok = err == nil
		}
		return decide(ok, nil), true
	case "POST /servers/{name}/modpack", "DELETE /servers/{name}/modpack":
		if decision := decide(true, restart); decision.Status != access.Permitted {
			return decision, true
		}
		active := currentModpack(b.Server.Object) != nil
		id := "content.packInstall"
		if active {
			id = "content.packReplace"
		}
		if rq.Operation.Name == "DELETE /servers/{name}/modpack" {
			if !active {
				return decide(false, restart), true
			}
			id = "content.packRemove"
		}
		var body modpackInstallBody
		if rq.Action != id || h.reg == nil {
			return decide(false, restart), true
		}
		if id == "content.packRemove" {
			var removal struct {
				BackupFirst bool `json:"backupFirst"`
			}
			if !decodePreviewValue(value, &removal) {
				return decide(false, restart), true
			}
			body.BackupFirst = removal.BackupFirst
		} else if !decodePreviewValue(value, &body) || normalizeModpackBody(&body) != nil || body.Ref == "" && body.Version == "" {
			return decide(false, restart), true
		}
		k, ok := h.reg.Get(b.Server.Target.Cluster)
		if !ok {
			return decide(false, restart), true
		}
		target := &modTarget{server: b.Server.Object, template: b.Server.ContentTemplate(), cluster: b.Server.Target.Cluster, namespace: b.Server.Target.Namespace, k: k}
		_, hasSpec, _ := unstructured.NestedMap(b.Server.Object.Object, "spec", "modpack")
		removeRetry := id == "content.packRemove" && !hasSpec && b.Server.Object.GetAnnotations()[modpackRemoveAnnotation] != "" && modpackPhase(b.Server.Object) == modpackPhaseBackupFailed
		if modpackChangeInProgress(b.Server.Object) && !removeRetry {
			return decide(false, restart), true
		}
		rh := registryHandler{reg: h.providers, home: h.registryOptions.Home, controlNS: h.registryOptions.ControlNS}
		_, ok = rh.admitPack(r, target, id, body.BackupFirst, rq.Operation)
		if ok && id != "content.packRemove" {
			prov, found := pickProvider(target.template, body.Provider)
			if h.providers == nil || !found || prov.modpacks == nil || prov.modpacks.refEnv == "" {
				return decide(false, restart), true
			}
			current := currentServerVersionID(target)
			entry := activeVersionEntry(target.template, current)
			if body.ServerVersion != "" && body.ServerVersion != current {
				action := "settings.version.edit"
				vrq := b.Server.Request(action, sa.Selector{Field: "version"}, access.Projection(action))
				if settingDecision(r, b, vrq, body.ServerVersion).Status != access.Permitted {
					return decide(false, restart), true
				}
				var err error
				entry, err = rh.serverVersionTarget(ctx, target, prov, body)
				if err != nil {
					return decide(false, restart), true
				}
			}
			ok = rh.blockedReasonFor(ctx, target, prov, entry) == "" && rh.admitPackVersion(r, prov, &body, entry)
		}
		return decide(ok, restart), true
	}
	return access.Decision{}, false
}
