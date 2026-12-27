package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"github.com/GameplanePanel/gameplane/gp-module/pkg/validator"
	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// templateAccessSpec uses the same JSON shapes as the panel's unstructured
// template. Never derive access rules from serialized object metadata.
func templateAccessSpec(tmpl *gp.GameTemplate) (map[string]any, error) {
	raw, err := json.Marshal(tmpl.Spec)
	if err != nil {
		return nil, fmt.Errorf("encode template access inputs: %w", err)
	}
	var spec map[string]any
	if err := json.Unmarshal(raw, &spec); err != nil {
		return nil, fmt.Errorf("decode template access inputs: %w", err)
	}
	return spec, nil
}

// Invalid declarations have no usable definitions. Other server operations
// and the rollout that removes a broken declaration remain available.
func activeDefinitions(gs *gp.GameServer, tmpl *gp.GameTemplate) map[string]string {
	if tmpl == nil || tmpl.UID == "" {
		return nil
	}
	installed := tmpl.DeletionTimestamp == nil && templateModuleController(tmpl) != nil
	if tmpl.Spec.ServerAccess == nil && (!installed || tmpl.Spec.Capabilities == nil || len(tmpl.Spec.Capabilities.Actions) == 0) {
		return nil
	}
	version, err := resolveVersion(gs, tmpl)
	if err != nil {
		return nil
	}
	spec, err := templateAccessSpec(tmpl)
	if err != nil {
		return nil
	}
	candidate, _ := validator.EffectiveTemplateAccess(string(tmpl.UID), spec, resolveImage(gs, tmpl, version), effectiveMountPath(tmpl), installed)
	current := map[string]string{}
	for _, p := range candidate.AllPermissions() {
		current[p.ID] = sa.DefinitionKey(string(tmpl.UID), p.ID, p.Definition)
	}
	return current
}

func (r *GameServerReconciler) readHistoryPage(ctx context.Context, gs *gp.GameServer, name, shard string) (map[string]string, error) {
	if name == "" {
		return map[string]string{}, nil
	}
	var cm corev1.ConfigMap
	if err := r.wipeReader().Get(ctx, client.ObjectKey{Namespace: gs.Namespace, Name: name}, &cm); err != nil {
		return nil, err
	}
	if !immutableRecord(&cm, gs, "GameServer") || cm.Name != name {
		return nil, fmt.Errorf("invalid server access history page")
	}
	return sa.ReadHistoryPage(string(gs.UID), name, cm.Data["departures"], shard)
}

// Write new pages first and publish their heads with the effective revision in
// the caller's resource-versioned update. A canceled or conflicted update
// cannot publish a departure. Old heads remain valid for in-flight readers.
func (r *GameServerReconciler) recordAccessTransition(ctx context.Context, gs *gp.GameServer, previous, next *gp.GameTemplate) (bool, error) {
	raw, present := gs.Annotations[sa.HistoryAnnotation]
	if present && raw == "" {
		return false, fmt.Errorf("empty access history")
	}
	history, err := sa.ReadHistory(raw)
	if err != nil {
		return false, err
	}
	if raw == "" {
		history.Active = activeDefinitions(gs, previous)
	}
	current := activeDefinitions(gs, next)
	if maps.Equal(current, history.Active) && (raw != "" || len(current) == 0) {
		return false, nil
	}
	changed := map[string]map[string]string{}
	for id, old := range history.Active {
		if current[id] == old {
			continue
		}
		if len(old) != 64 || gs.ResourceVersion == "" {
			return false, fmt.Errorf("incomplete access transition identity")
		}
		shard := old[:2]
		if changed[shard] == nil {
			changed[shard], err = r.readHistoryPage(ctx, gs, history.Pages[shard], shard)
			if err != nil {
				return false, err
			}
		}
		changed[shard][old] = gs.ResourceVersion
	}
	if history.Pages == nil {
		history.Pages = map[string]string{}
	}
	for shard, entries := range changed {
		data, err := json.Marshal(entries)
		if err != nil {
			return false, err
		}
		name := sa.HistoryPageName(string(gs.UID), string(data))
		immutable := true
		cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: gs.Namespace}, Immutable: &immutable, Data: map[string]string{"departures": string(data)}}
		if err := controllerutil.SetControllerReference(gs, cm, r.Scheme); err != nil {
			return false, err
		}
		if err := r.Create(ctx, cm); err != nil {
			if !apierrors.IsAlreadyExists(err) {
				return false, err
			}
			if _, err := r.readHistoryPage(ctx, gs, name, shard); err != nil {
				return false, err
			}
		}
		history.Pages[shard] = name
	}
	history.Active = current
	data, err := json.Marshal(history)
	if err != nil {
		return false, err
	}
	if gs.Annotations == nil {
		gs.Annotations = map[string]string{}
	}
	gs.Annotations[sa.HistoryAnnotation] = string(data)
	return true, nil
}
