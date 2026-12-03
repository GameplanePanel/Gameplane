package kube

import (
	"context"
	"encoding/json"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// AccessDepartures retains verified definitions in defs. An unreadable shard
// makes its own definitions temporarily unavailable. A known semantic change
// is distinct from an unreadable shard when recording durable suspensions.
func (c *Client) AccessDepartures(ctx context.Context, gs *unstructured.Unstructured, templateUID string, defs map[string]string) (map[string]string, map[string]bool, error) {
	raw := gs.GetAnnotations()[sa.HistoryAnnotation]
	if raw == "" {
		return nil, nil, nil
	}
	h, err := sa.ReadHistory(raw)
	if err != nil {
		return nil, nil, err
	}
	witnesses := map[string]string{}
	var unavailable map[string]bool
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
		page, loaded := pages[name]
		if !loaded {
			page = c.verifiedHistoryPage(ctx, gs, name)
			pages[name] = page
		}
		if page == nil {
			if unavailable == nil {
				unavailable = map[string]bool{}
			}
			unavailable[id] = true
			delete(defs, id)
			continue
		}
		if marker := page[key]; marker != "" {
			witnesses[id] = marker
		}
	}
	return witnesses, unavailable, ctx.Err()
}

func (c *Client) verifiedHistoryPage(ctx context.Context, gs *unstructured.Unstructured, name string) map[string]string {
	cm, err := c.Typed.CoreV1().ConfigMaps(gs.GetNamespace()).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil
	}
	owner := metav1.GetControllerOf(cm)
	data := cm.Data["departures"]
	if cm.Namespace != gs.GetNamespace() || owner == nil || owner.Kind != "GameServer" ||
		owner.APIVersion != "gameplane.local/v1alpha1" || owner.UID != gs.GetUID() || owner.Name != gs.GetName() ||
		cm.Immutable == nil || !*cm.Immutable || cm.DeletionTimestamp != nil || sa.HistoryPageName(string(gs.GetUID()), data) != name {
		return nil
	}
	var entries map[string]string
	if json.Unmarshal([]byte(data), &entries) != nil {
		return nil
	}
	return entries
}
