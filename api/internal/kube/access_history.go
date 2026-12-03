package kube

import (
	"context"
	"encoding/json"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// AccessDepartures loads the committed history only for the definitions in
// use. Other shards and past versions are irrelevant to the current decision.
func (c *Client) AccessDepartures(ctx context.Context, gs *unstructured.Unstructured, templateUID string, defs map[string]string) (map[string]string, error) {
	raw := gs.GetAnnotations()[sa.HistoryAnnotation]
	if raw == "" {
		return nil, nil
	}
	h, err := sa.ReadHistory(raw)
	if err != nil {
		return nil, err
	}
	witnesses := map[string]string{}
	pages := map[string]map[string]string{}
	for id, def := range defs {
		key := sa.DefinitionKey(templateUID, id, def)
		if h.Active[id] != key {
			// A runtime input has changed. Wait for this server's reconciler
			// to commit the transition before exposing that declaration.
			delete(defs, id)
			continue
		}
		name := h.Pages[key[:2]]
		if name == "" {
			continue
		}
		if _, ok := pages[name]; !ok {
			cm, err := c.Typed.CoreV1().ConfigMaps(gs.GetNamespace()).Get(ctx, name, metav1.GetOptions{})
			if err != nil {
				return nil, err
			}
			owner := metav1.GetControllerOf(cm)
			data := cm.Data["departures"]
			if cm.Namespace != gs.GetNamespace() || owner == nil || owner.Kind != "GameServer" ||
				owner.APIVersion != "gameplane.local/v1alpha1" || owner.UID != gs.GetUID() || owner.Name != gs.GetName() ||
				cm.Immutable == nil || !*cm.Immutable || cm.DeletionTimestamp != nil || sa.HistoryPageName(string(gs.GetUID()), data) != name {
				return nil, fmt.Errorf("invalid server access history page")
			}
			var entries map[string]string
			if err := json.Unmarshal([]byte(data), &entries); err != nil || entries == nil {
				return nil, fmt.Errorf("invalid server access history entries")
			}
			pages[name] = entries
		}
		if marker := pages[name][key]; marker != "" {
			witnesses[id] = marker
		}
	}
	return witnesses, nil
}
