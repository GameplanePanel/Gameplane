package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/version"
	"k8s.io/client-go/rest"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
)

type inventorySections struct {
	View  map[string]any `json:"view"`
	Stats map[string]any `json:"stats"`
}

// Read just the sources needed by this section. Fleet inventory retains its
// bounded lists and deadline, including on clusters with missing metrics.
func (h *clusterHandler) inventorySections(ctx context.Context, allowed auth.ClusterInventory, path string, limit int64) (inventorySections, error) {
	out := inventorySections{View: map[string]any{}, Stats: map[string]any{}}
	fleet := path == "/fleet/inventory"
	view, stats := fleet || path == "/cluster", fleet || path == "/cluster/stats"
	if allowed.Health && (view || path == "/cluster/info") {
		v, err := h.inventoryVersion(ctx)
		if err != nil {
			return out, err
		}
		out.View["connected"] = true
		out.View["version"] = v
		if path == "/cluster/info" {
			out.View["clusterName"], out.View["gameplaneVersion"] = h.clusterName(ctx), h.gameplaneVersion
		} else {
			out.View["name"] = h.clusterName(ctx)
		}
	}
	needsNodeList := allowed.Nodes && (view || stats) || stats && (allowed.Usage || allowed.Storage)
	if !needsNodeList {
		return out, nil
	}
	opts := metav1.ListOptions{Limit: limit}
	nodes, err := h.k.Typed.CoreV1().Nodes().List(ctx, opts)
	if err != nil {
		return out, err
	}
	if limit > 0 && (nodes.GetContinue() != "" || int64(len(nodes.Items)) > limit) {
		return out, errors.New("inventory scope limit reached")
	}
	if stats && allowed.Storage {
		pvs, err := h.k.Typed.CoreV1().PersistentVolumes().List(ctx, opts)
		if err != nil {
			return out, err
		}
		if limit > 0 && (pvs.GetContinue() != "" || int64(len(pvs.Items)) > limit) {
			return out, errors.New("inventory scope limit reached")
		}
		s, err := resolveStorageInventory(ctx, h.k, nodes.Items, pvs.Items)
		if err != nil {
			return out, err
		}
		out.Stats["totalStorageBytes"], out.Stats["usedStorageBytes"], out.Stats["storageCapacitySource"] =
			s.TotalStorageBytes, s.UsedStorageBytes, s.StorageCapacitySource
	}
	if allowed.Nodes && stats {
		out.Stats["nodes"] = len(nodes.Items)
	}
	if allowed.Nodes && view {
		entries := make([]clusterNode, 0, len(nodes.Items))
		ready := 0
		for i := range nodes.Items {
			n := mapNode(&nodes.Items[i])
			n.Pods, n.CPU, n.Memory = nil, nil, nil
			if n.Status == "Ready" {
				ready++
			}
			entries = append(entries, n)
		}
		out.View["nodes"], out.View["total"], out.View["ready"] = entries, len(entries), ready
	}
	if allowed.Usage && stats {
		metrics, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		out.Stats["usage"] = aggregateClusterUsage(nodes.Items, h.fetchNodeUsage(metrics))
	}
	return out, nil
}

// /version accepts the fleet request's cancellation and per-cluster deadline.
func (h *clusterHandler) inventoryVersion(ctx context.Context) (string, error) {
	client := h.k.Typed.Discovery().RESTClient()
	if typed, ok := client.(*rest.RESTClient); client == nil || (ok && typed == nil) {
		return h.serverVersion()
	}
	raw, err := client.Get().AbsPath("/version").DoRaw(ctx)
	if err != nil {
		return "", err
	}
	var v version.Info
	if err := json.Unmarshal(raw, &v); err != nil {
		return "", err
	}
	if v.GitVersion == "" {
		return "", errors.New("cluster version unavailable")
	}
	return v.GitVersion, nil
}

type aggregateResource struct {
	Capacity         float64  `json:"capacity"`
	MeasuredCapacity float64  `json:"measuredCapacity"`
	Used             *float64 `json:"used,omitempty"`
}

// Show samples against their own measured capacity. Missing samples must not
// be counted as idle capacity. No node names or pod identities cross the API.
func aggregateClusterUsage(nodes []corev1.Node, samples map[string]nodeUsage) map[string]aggregateResource {
	var cpu, memory aggregateResource
	var usedCPU, usedMemory float64
	for i := range nodes {
		n := &nodes[i]
		cores := float64(n.Status.Capacity.Cpu().MilliValue()) / 1000
		bytes := float64(n.Status.Capacity.Memory().Value())
		cpu.Capacity += cores
		memory.Capacity += bytes
		if m, ok := samples[n.Name]; ok {
			if cores > 0 {
				cpu.MeasuredCapacity += cores
				usedCPU += m.cpuCores
				cpu.Used = &usedCPU
			}
			if bytes > 0 {
				memory.MeasuredCapacity += bytes
				usedMemory += m.memoryBytes
				memory.Used = &usedMemory
			}
		}
	}
	return map[string]aggregateResource{"cpu": cpu, "memory": memory}
}
