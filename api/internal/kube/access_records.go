package kube

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	typedcorev1 "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/rest"
)

// Keep the client-go defaults of one small CLI client from starving
// registration and namespace rechecks on a shared dashboard client.
// Explicit limits, including a custom limiter, always take precedence.
func clientConfigs(cfg *rest.Config) (dashboard, records *rest.Config) {
	if cfg.RateLimiter != nil || cfg.QPS != 0 || cfg.Burst != 0 {
		return cfg, nil
	}
	dashboard = rest.CopyConfig(cfg)
	dashboard.QPS, dashboard.Burst = 30, 60
	records = rest.CopyConfig(cfg)
	records.QPS, records.Burst = 200, 100
	return dashboard, records
}

// Only exact ConfigMap reads for template snapshots, proofs and departure
// records use this pool. A snapshot is identified by server UID and revision,
// so one page of 200 pinned servers can require 200 distinct GETs. Use one
// bounded pool per workload client, never one limiter per incoming request.
type accessRecords struct {
	maps  typedcorev1.ConfigMapsGetter
	slots chan struct{}
}

func newAccessRecords(records *rest.Config, core typedcorev1.CoreV1Interface) (*accessRecords, error) {
	if records != nil {
		reader, err := typedcorev1.NewForConfig(records)
		if err != nil {
			return nil, fmt.Errorf("build template record client: %w", err)
		}
		core = reader
	}
	return &accessRecords{maps: core, slots: make(chan struct{}, 16)}, nil
}

func (c *Client) getAccessRecord(ctx context.Context, ns, name string) (*corev1.ConfigMap, error) {
	pool := c.records
	if pool == nil {
		// A client with an injected typed implementation has no rest.Config.
		return c.Typed.CoreV1().ConfigMaps(ns).Get(ctx, name, metav1.GetOptions{})
	}
	select {
	case pool.slots <- struct{}{}:
		defer func() { <-pool.slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return pool.maps.ConfigMaps(ns).Get(ctx, name, metav1.GetOptions{})
}
