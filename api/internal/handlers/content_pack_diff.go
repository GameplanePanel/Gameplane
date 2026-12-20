package handlers

import (
	"encoding/json"
	"net/http"
	"reflect"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func contentPackDiff(r *http.Request, b access.Binding, before, after, desired *unstructured.Unstructured, h *registryHandler) bool {
	old, had, err := unstructured.NestedMap(before.Object, "spec", "modpack")
	if err != nil {
		return false
	}
	next, has, err := unstructured.NestedMap(after.Object, "spec", "modpack")
	if err != nil {
		return false
	}
	if reflect.DeepEqual(old, next) {
		return true
	}
	visible := b.Snapshot.Decide(access.Request{Action: "content.view", Operation: access.Projection("content.view")}, b.Server.Gates(r.Context())).Status == access.Permitted
	if had && !has && !visible {
		if err := unstructured.SetNestedMap(desired.Object, old, "spec", "modpack"); err != nil {
			return false
		}
	} else {
		if h == nil || h.reg == nil || h.clients == nil || modpackChangeInProgress(before) {
			return false
		}
		t := b.Server.Target
		k, ok := h.clients.Get(t.Cluster)
		if !ok || k == nil {
			return false
		}
		target := &modTarget{cluster: t.Cluster, k: k, namespace: t.Namespace, server: b.Server.Object, template: b.Server.ContentTemplate()}
		op := sa.Operation{Transport: "HTTP", Name: "PUT /servers/{name}"}
		if has {
			body, valid := genericPackBody(next, old)
			if !valid {
				return false
			}
			action := "content.packInstall"
			if currentModpack(before) != nil {
				action = "content.packReplace"
			}
			destination, ok := h.admitPack(r, target, action, body.BackupFirst, op)
			if !ok {
				return false
			}
			prov, ok := pickProvider(target.template, body.Provider)
			if !ok || prov.modpacks == nil || prov.modpacks.refEnv == "" {
				return false
			}
			version, valid := access.SelectedVersion(desired)
			if !valid {
				return false
			}
			entry := serverVersionEntry(target.template, desired)
			run := *target
			run.server = desired
			if h.blockedReasonFor(r.Context(), &run, prov, entry) != "" || h.admitPackVersion(r, prov, &body, entry) != nil {
				return false
			}
			var changeVersion *string
			if current, _ := access.SelectedVersion(target.server); current != version {
				changeVersion = &version
			}
			h.pinPack(r, target, action, body.BackupFirst, op, destination, changeVersion)
			if !target.approved(r.Context()) {
				return false
			}
			spec := modpackSpecFrom(prov.provider, body)
			id, err := newModpackRequestID()
			if err != nil {
				return false
			}
			spec["requestId"] = id
			if err := unstructured.SetNestedMap(desired.Object, spec, "spec", "modpack"); err != nil {
				return false
			}
			destination.stamp(desired)
			a := desired.GetAnnotations()
			delete(a, modpackRemoveAnnotation)
			delete(a, modpackAdoptedAnnotation)
			desired.SetAnnotations(a)
		} else {
			destination, ok := h.admitPack(r, target, "content.packRemove", false, op)
			if !ok {
				return false
			}
			h.pinPack(r, target, "content.packRemove", false, op, destination, nil)
			if !target.approved(r.Context()) {
				return false
			}
			id, err := newModpackRequestID()
			if err != nil {
				return false
			}
			marker, err := json.Marshal(modpackRemoveRequest{RequestID: id})
			if err != nil {
				return false
			}
			destination.stamp(desired)
			a := desired.GetAnnotations()
			a[modpackRemoveAnnotation] = string(marker)
			desired.SetAnnotations(a)
		}
	}
	unstructured.RemoveNestedField(before.Object, "spec", "modpack")
	unstructured.RemoveNestedField(after.Object, "spec", "modpack")
	return true
}

func genericPackBody(next, old map[string]any) (modpackInstallBody, bool) {
	var b modpackInstallBody
	for k, v := range next {
		if k == "requestId" {
			previous, ok := old[k].(string)
			id, valid := v.(string)
			if !ok || !valid || previous != id {
				return b, false
			}
			continue
		}
		if k == "backupFirst" {
			backup, ok := v.(bool)
			if !ok {
				return b, false
			}
			b.BackupFirst = backup
			continue
		}
		s, ok := v.(string)
		if !ok {
			return b, false
		}
		switch k {
		case "provider":
			b.Provider = s
		case "project":
			b.Project = s
		case "version":
			b.Version = s
		case "title":
			b.Title = s
		case "versionName":
			b.VersionName = s
		default:
			return b, false
		}
	}
	return b, b.Provider != "" && validProjectID(b.Project) && modpackProjectRe.MatchString(b.Project) && validProjectID(b.Version) && modpackVersionRe.MatchString(b.Version)
}
