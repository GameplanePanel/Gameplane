package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/util/retry"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/GameplanePanel/gameplane/api/internal/strictjson"
	"github.com/GameplanePanel/gameplane/api/internal/ws"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// modpackAdoptedAnnotation mirrors v1alpha1.ModpackAdoptedAnnotation.
const modpackAdoptedAnnotation = "gameplane.local/modpack-adopted"

// AdoptionManifestReader is intentionally separate from request file reads.
// Only the startup worker supplies a verified, pinned source.
type AdoptionManifestReader interface {
	ReadAdoptionManifest(ctx context.Context, source ws.AdoptionSource, name, uid, path string) ([]byte, error)
}

const adoptFileCap = ws.AdoptionManifestLimit - 1

type adoptPlan struct {
	provider    string
	project     string
	versionFile *adoptFileCfg
}

// legacyModpackPlan returns the adoption plan for a legacy server, or false.
func legacyModpackPlan(gs, tmpl *unstructured.Unstructured) (adoptPlan, bool) {
	if tmpl == nil || tmpl.GetDeletionTimestamp() != nil || gs == nil || gs.GetUID() == "" || gs.GetDeletionTimestamp() != nil {
		return adoptPlan{}, false
	}
	if _, has, _ := unstructured.NestedMap(gs.Object, "spec", "modpack"); has {
		return adoptPlan{}, false
	}
	if _, has, _ := unstructured.NestedMap(gs.Object, "status", "modpack"); has {
		return adoptPlan{}, false
	}
	spec, available := tmpl.Object["spec"].(map[string]any)
	credentials, _, valid := sa.TemplatePasswords(spec)
	if !available || !valid {
		return adoptPlan{}, false
	}
	env, _, _ := unstructured.NestedSlice(gs.Object, "spec", "env")
	for _, p := range registryProviders(tmpl) {
		if p.modpacks == nil || p.modpacks.refEnv == "" || credentials[p.modpacks.refEnv] {
			continue
		}
		for _, item := range env {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if name, _ := m["name"].(string); name != p.modpacks.refEnv {
				continue
			}
			if value, _ := m["value"].(string); validProjectID(value) && modpackProjectRe.MatchString(value) {
				return adoptPlan{provider: p.provider, project: value, versionFile: p.modpacks.adoptVersionFile}, true
			}
		}
	}
	return adoptPlan{}, false
}

// readAdoptedVersion reads the installed pack version the image recorded.
// "" when the server has no pod, the file is unreadable, not JSON, lacks the
// field or holds a value that is not a valid pin.
func readAdoptedVersion(ctx context.Context, files AdoptionManifestReader, source ws.AdoptionSource, gs *unstructured.Unstructured, f *adoptFileCfg) string {
	if files == nil || f == nil || gs == nil || gs.GetUID() == "" || gs.GetNamespace() != source.Workload.Namespace || !serverHasPod(gs) {
		return ""
	}
	data, err := files.ReadAdoptionManifest(ctx, source, gs.GetName(), string(gs.GetUID()), f.path)
	if err != nil || len(data) > adoptFileCap || !strictjson.UniqueFields(json.NewDecoder(bytes.NewReader(data))) {
		return ""
	}
	var doc map[string]any
	if json.Unmarshal(data, &doc) != nil {
		return ""
	}
	v, _ := doc[f.field].(string)
	if !validProjectID(v) || !modpackVersionRe.MatchString(v) {
		return ""
	}
	return v
}

// adoptLegacyModpack adopts gs when it is a legacy candidate and returns the
// server as stored afterwards (the input unchanged and adopted=false when it
// is not a candidate or someone else adopted it first). The write re-reads the
// server and retries on conflict, so concurrent API replicas are safe.
func adoptLegacyModpack(ctx context.Context, source ws.AdoptionSource, files AdoptionManifestReader,
	gs, tmpl *unstructured.Unstructured) (*unstructured.Unstructured, bool, error) {
	plan, ok := legacyModpackPlan(gs, tmpl)
	if !ok {
		return gs, false, nil
	}
	if gs.GetNamespace() != source.Workload.Namespace || !source.Current(ctx) {
		return gs, false, scope.ErrForbiddenCluster
	}
	k := source.Pin.Client()
	version := readAdoptedVersion(ctx, files, source, gs, plan.versionFile)
	res := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(gs.GetNamespace())
	out, adopted := gs, false
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		cur, err := res.Get(ctx, gs.GetName(), metav1.GetOptions{})
		if err != nil {
			return err
		}
		if cur.GetUID() != gs.GetUID() || cur.GetDeletionTimestamp() != nil {
			return apierrors.NewNotFound(kube.GVRs["servers"].GroupResource(), gs.GetName())
		}
		out = cur
		if !sameModState(gs, cur) || gs.GetAnnotations()[kube.EffectiveTemplateRevisionAnnotation] != cur.GetAnnotations()[kube.EffectiveTemplateRevisionAnnotation] {
			return nil
		}
		effective, err := k.EffectiveGameTemplate(ctx, cur)
		if err != nil {
			return err
		}
		check, still := legacyModpackPlan(cur, effective)
		if !still || !reflect.DeepEqual(check, plan) || tmpl.GetUID() != effective.GetUID() || !reflect.DeepEqual(tmpl.Object["spec"], effective.Object["spec"]) {
			return nil
		}
		spec := map[string]any{"provider": plan.provider, "project": plan.project}
		if version != "" {
			spec["version"] = version
		}
		if err := unstructured.SetNestedMap(cur.Object, spec, "spec", "modpack"); err != nil {
			return fmt.Errorf("set spec.modpack: %w", err)
		}
		ann := cur.GetAnnotations()
		if ann == nil {
			ann = map[string]string{}
		}
		ann[modpackAdoptedAnnotation] = "true"
		cur.SetAnnotations(ann)
		if !source.Current(ctx) {
			return scope.ErrForbiddenCluster
		}
		updated, err := res.Update(ctx, cur, metav1.UpdateOptions{})
		if err != nil {
			return err
		}
		out, adopted = updated, true
		return nil
	})
	if err != nil {
		return gs, false, fmt.Errorf("adopt modpack of %s/%s: %w", gs.GetNamespace(), gs.GetName(), err)
	}
	return out, adopted, nil
}

// RunModpackAdoptSweep migrates legacy servers once at startup on the leader.
// A GET never performs this migration. Repeated sweeps skip managed servers.
func RunModpackAdoptSweep(ctx context.Context, clients *kube.Registry, files AdoptionManifestReader, logger *slog.Logger) {
	for _, cluster := range clients.IDs() {
		pin := clients.PinWorkloadClient(cluster)
		k := pin.Client()
		if k == nil || k.Dynamic == nil {
			continue
		}
		for _, ns := range scope.AllowedNamespaces {
			id, err := clients.ResolveWorkloadScope(ctx, cluster, ns)
			if err != nil {
				if !apierrors.IsNotFound(err) {
					logger.Warn("modpack adoption sweep: verify scope", "cluster", cluster, "namespace", ns, "err", err)
				}
				continue
			}
			source := ws.AdoptionSource{Registry: clients, Pin: pin, Workload: id}
			if source.Current(ctx) {
				sweepModpackAdoption(ctx, source, files, logger)
			}
		}
	}
}

func sweepModpackAdoption(ctx context.Context, source ws.AdoptionSource, files AdoptionManifestReader, logger *slog.Logger) {
	k := source.Pin.Client()
	cluster, ns := source.Workload.Cluster, source.Workload.Namespace
	adopted, failed := 0, 0
	list, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		logger.Warn("modpack adoption sweep: list servers", "cluster", cluster, "namespace", ns, "err", err)
		return
	}
	for i := range list.Items {
		if ctx.Err() != nil {
			return
		}
		gs := &list.Items[i]
		name, _, _ := unstructured.NestedString(gs.Object, "spec", "templateRef", "name")
		if name == "" {
			continue
		}
		if _, present, _ := unstructured.NestedFieldNoCopy(gs.Object, "spec", "env"); !present {
			continue
		}
		tmpl, err := k.EffectiveGameTemplate(ctx, gs)
		if err != nil {
			if !apierrors.IsNotFound(err) {
				logger.Warn("modpack adoption sweep: get template", "cluster", cluster, "template", name, "err", err)
			}
			continue
		}
		_, did, err := adoptLegacyModpack(ctx, source, files, gs, tmpl)
		switch {
		case err != nil:
			failed++
			logger.Warn("modpack adoption sweep", "cluster", cluster, "server", gs.GetName(), "err", err)
		case did:
			adopted++
		}
	}
	if adopted > 0 || failed > 0 {
		logger.Info("modpack adoption sweep done", "cluster", cluster, "adopted", adopted, "failed", failed)
	}
}
