package kube

import (
	"context"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// AccessDepartures retains verified definitions in defs. An unreadable shard
// makes its own definitions temporarily unavailable. A known semantic change
// is distinct from an unreadable shard when recording durable suspensions.
func (c *Client) AccessDepartures(ctx context.Context, gs *unstructured.Unstructured, templateUID string, defs map[string]string) (map[string]string, map[string]bool, error) {
	if gs == nil {
		return nil, nil, fmt.Errorf("missing server for access history")
	}
	raw, declared, err := unstructured.NestedString(gs.Object, "metadata", "annotations", sa.HistoryAnnotation)
	if err != nil || (declared && raw == "") {
		return nil, nil, fmt.Errorf("invalid server access history annotation")
	}
	if !declared {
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
		shard := key[:2]
		name := h.Pages[shard]
		if name == "" {
			continue
		}
		page, loaded := pages[shard]
		if !loaded {
			page = c.verifiedHistoryPage(ctx, gs, name, shard)
			pages[shard] = page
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

func (c *Client) verifiedHistoryPage(ctx context.Context, gs *unstructured.Unstructured, name, shard string) map[string]string {
	if c == nil || c.Typed == nil {
		return nil
	}
	cm, err := c.Typed.CoreV1().ConfigMaps(gs.GetNamespace()).Get(ctx, name, metav1.GetOptions{})
	if err != nil || !immutableServerRecord(cm, gs, name) {
		return nil
	}
	entries, err := sa.ReadHistoryPage(string(gs.GetUID()), name, cm.Data["departures"], shard)
	if err != nil {
		return nil
	}
	return entries
}
