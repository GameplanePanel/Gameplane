package handlers

import (
	"context"
	"encoding/json"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"
	"weak"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8srest "k8s.io/client-go/rest"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

type podCountEntry struct {
	client       weak.Pointer[kube.Client]
	registration string
	counts       map[string]int64
	exp          time.Time
}

// podCountCache is shared by every per-request copy of clusterHandler (held by pointer, so no lock is copied).
type podCountCache struct {
	mu      sync.Mutex
	entries map[string]podCountEntry // keyed by clusterID
}

// nodeUsage is one node's live CPU/memory consumption as reported by
// metrics-server, already converted to the same units resourcePair.Capacity
// uses (cores, bytes) so callers can assign it straight to `Used`.
type nodeUsage struct {
	cpuCores    float64
	memoryBytes float64
}

// metricsNodeList is the subset of the metrics.k8s.io/v1beta1 NodeMetrics
// list response this handler needs. Defined locally instead of importing
// k8s.io/metrics for one read-only GET.
type metricsNodeList struct {
	Items []struct {
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
		Usage struct {
			CPU    string `json:"cpu"`
			Memory string `json:"memory"`
		} `json:"usage"`
	} `json:"items"`
}

// fetchNodeUsage reads live per-node CPU/memory usage from the
// metrics.k8s.io aggregated API (metrics-server) through the existing typed
// client's raw REST path — this repo avoids adding k8s.io/metrics as a
// dependency for a single GET.
//
// Returns nil, never an error: a cluster without metrics-server installed
// is a normal, supported deployment (the operator doesn't require one), so
// any failure to reach or parse the endpoint — 404 because the API group
// isn't registered, a network error, a malformed body — must leave the
// caller with "no usage data" rather than fail the whole /cluster request.
// Logged at debug, not warn/error, since this is an expected steady state
// on many installs.
func (h *clusterHandler) fetchNodeUsage(ctx context.Context) map[string]nodeUsage {
	rc := h.k.Typed.CoreV1().RESTClient()
	// Guards against a typed-nil interface: fake Kubernetes clientsets
	// (used throughout this package's tests) return a nil *rest.RESTClient
	// wrapped in a non-nil rest.Interface, which would otherwise panic on
	// the first field access inside Get(). A real cluster's client never
	// returns nil here.
	if rc == nil {
		return nil
	}
	if typed, ok := rc.(*k8srest.RESTClient); ok && typed == nil {
		return nil
	}

	raw, err := rc.Get().AbsPath("/apis/metrics.k8s.io/v1beta1/nodes").DoRaw(ctx)
	if err != nil {
		slog.Debug("metrics-server unavailable, cluster CPU/memory usage omitted", "err", err)
		return nil
	}

	var parsed metricsNodeList
	if err := json.Unmarshal(raw, &parsed); err != nil {
		slog.Debug("metrics-server response unparsable, cluster CPU/memory usage omitted", "err", err)
		return nil
	}

	usage := make(map[string]nodeUsage, len(parsed.Items))
	for _, item := range parsed.Items {
		cpu, err := resource.ParseQuantity(item.Usage.CPU)
		if err != nil {
			continue
		}
		mem, err := resource.ParseQuantity(item.Usage.Memory)
		if err != nil {
			continue
		}
		// MilliValue() first (millicores), then down to cores: matches the
		// unit resourcePair.Capacity already uses for CPU while keeping
		// metrics-server's sub-core precision instead of rounding a small
		// usage figure up to a whole core.
		usage[item.Metadata.Name] = nodeUsage{
			cpuCores:    float64(cpu.MilliValue()) / 1000,
			memoryBytes: float64(mem.Value()),
		}
	}
	return usage
}

// countNodePods counts non-terminal pods (Pending and Running phases) per
// node name. Unscheduled pods (empty spec.nodeName) are ignored. It returns
// nil on any list error: pod counts are informational and the "used" value
// is simply omitted. Results are cached per cluster for ~15 seconds.
func (h *clusterHandler) countNodePods(ctx context.Context) map[string]int64 {
	const cacheTTL = 15 * time.Second
	registration := ""
	if h.read != nil {
		registration = h.read.id.RegistrationUID
	}
	// Never reuse a previous registration's counts or retain its credentials.
	if h.podCounts != nil {
		h.podCounts.mu.Lock()
		e, ok := h.podCounts.entries[h.clusterID]
		h.podCounts.mu.Unlock()
		if ok && e.client.Value() == h.k && e.registration == registration && time.Now().Before(e.exp) {
			return e.counts
		}
	}

	// Paginate: list 500 pods at a time.
	counts := make(map[string]int64)
	visited := map[string]bool{}
	opts := metav1.ListOptions{
		Limit:         500,
		FieldSelector: "status.phase!=Succeeded,status.phase!=Failed",
	}

	for {
		pods, err := h.k.Typed.CoreV1().Pods("").List(ctx, opts)
		if err != nil || pods == nil || unfinishedPage(pods) || visited[pods.Continue] {
			slog.Debug("count node pods: list failed", "err", err)
			return nil
		}

		// Process this page: count Pending and Running pods.
		for i := range pods.Items {
			pod := &pods.Items[i]
			if pod.Spec.NodeName == "" {
				continue
			}
			switch pod.Status.Phase {
			case corev1.PodPending, corev1.PodRunning:
				counts[pod.Spec.NodeName]++
			}
		}

		// Stop if no continue token.
		if pods.Continue == "" {
			break
		}
		visited[pods.Continue] = true
		opts.Continue = pods.Continue
	}

	// Cache the result.
	if h.podCounts != nil {
		h.podCounts.mu.Lock()
		h.podCounts.entries[h.clusterID] = podCountEntry{client: weak.Make(h.k), registration: registration, counts: counts, exp: time.Now().Add(cacheTTL)}
		h.podCounts.mu.Unlock()
	}
	return counts
}

// nodeStorageCapacity is the legacy node EPHEMERAL denominator, not a
// measurement of separate data pools. It is used only without pool references.
func nodeStorageCapacity(nodes []corev1.Node) int64 {
	var total int64
	for i := range nodes {
		q := nodes[i].Status.Capacity[corev1.ResourceEphemeralStorage]
		total += q.Value()
	}
	return total
}

// boundVolumeBytes sums the capacity of Bound PersistentVolumes. An unbound
// volume is spare capacity, not consumption.
func boundVolumeBytes(pvs []corev1.PersistentVolume) int64 {
	var used int64
	for i := range pvs {
		if pvs[i].Status.Phase != corev1.VolumeBound {
			continue
		}
		q := pvs[i].Spec.Capacity[corev1.ResourceStorage]
		used += q.Value()
	}
	return used
}

func mapNode(n *corev1.Node) clusterNode {
	out := clusterNode{
		Name:      n.Name,
		Roles:     nodeRoles(n),
		Status:    "NotReady",
		StartedAt: n.CreationTimestamp.UTC().Format("2006-01-02T15:04:05Z07:00"),
	}
	for _, c := range n.Status.Conditions {
		if c.Type == corev1.NodeReady && c.Status == corev1.ConditionTrue {
			out.Status = "Ready"
			break
		}
	}
	if cpu, ok := n.Status.Capacity[corev1.ResourceCPU]; ok {
		out.CPU = &resourcePair{Capacity: cpu.Value()}
	}
	if mem, ok := n.Status.Capacity[corev1.ResourceMemory]; ok {
		out.Memory = &resourcePair{Capacity: mem.Value()}
	}
	if pods, ok := n.Status.Capacity[corev1.ResourcePods]; ok {
		out.Pods = &resourcePair{Capacity: pods.Value()}
	}
	return out
}

// nodeRoles extracts roles from the standard node-role.kubernetes.io/<r>
// labels.
func nodeRoles(n *corev1.Node) []string {
	var roles []string
	const prefix = "node-role.kubernetes.io/"
	for k := range n.Labels {
		if strings.HasPrefix(k, prefix) {
			if r := strings.TrimPrefix(k, prefix); r != "" {
				roles = append(roles, r)
			}
		}
	}
	sort.Strings(roles)
	return roles
}
