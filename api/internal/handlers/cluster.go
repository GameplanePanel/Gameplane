package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// MountCluster exposes read-only cluster observability the dashboard's
// Cluster page and header rely on. Everything here reads live Kubernetes
// state via the selected cluster's client — no caching, no side effects —
// keeping the operator authoritative. All routes are GETs (viewer+ under
// the RBAC rules in api/internal/rbac).
func MountCluster(r chi.Router, reg *kube.Registry, store *db.Store, gameplaneVersion string, clusterOps bool, updateChannel string) {
	h := &clusterHandler{reg: reg, store: store, gameplaneVersion: gameplaneVersion, clusterOps: clusterOps, updateChannel: updateChannel, podCounts: &podCountCache{entries: map[string]podCountEntry{}}}
	r.Get("/cluster", h.inventoryRoute(h.view))
	r.Get("/cluster/info", h.inventoryRoute(h.info))
	r.Get("/cluster/stats", h.inventoryRoute(h.stats))
}

func (h *clusterHandler) inventoryRoute(full http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		actor := auth.UserFromContext(req.Context())
		if actor == nil {
			http.Error(w, "unauthenticated", http.StatusUnauthorized)
			return
		}
		allowed := actor.InventoryOn(scope.RequestedCluster(req))
		if !allowed.Allows(req.URL.Path) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if allowed.Full {
			full(w, req)
			return
		}
		h, ok := h.forRequest(w, req)
		if !ok {
			return
		}
		out, err := h.inventorySections(req.Context(), allowed, req.URL.Path, 0)
		if err != nil {
			h.writeError(w, req, err)
			return
		}
		if req.URL.Path == "/cluster/stats" {
			h.writeInventory(w, req, out.Stats)
			return
		}
		h.writeInventory(w, req, out.View)
	}
}

type clusterHandler struct {
	reg              *kube.Registry
	k                *kube.Client
	clusterID        string
	store            *db.Store
	gameplaneVersion string
	clusterOps       bool
	updateChannel    string
	podCounts        *podCountCache
	read             *collectionRead
}

func (h *clusterHandler) forRequest(w http.ResponseWriter, req *http.Request) (*clusterHandler, bool) {
	id := scope.RequestedCluster(req)
	if !dnsLabelRE.MatchString(id) {
		httperr.Write(w, req, scope.ErrForbiddenCluster)
		return nil, false
	}
	rt := access.RuntimeFrom(req.Context())
	if !accessRuntimeReady(rt) || rt.Registry != h.reg || h.store != nil && h.store != rt.Store {
		accountDenied(w, req)
		return nil, false
	}
	if !collectionAuthorized(w, req, h.reg, rt.Store) {
		return nil, false
	}
	k, ok := h.reg.Get(id)
	if !ok {
		// Registration metadata lives centrally, but inventory never does.
		// Keep a disconnected registration distinguishable from an unknown ID.
		if id != h.reg.DefaultID() {
			home := h.reg.Management()
			if home != nil && home.Clusters() != nil {
				_, err := home.Clusters().Get(req.Context(), id, metav1.GetOptions{})
				if apierrors.IsNotFound(err) {
					httperr.Write(w, req, scope.ErrForbiddenCluster)
					return nil, false
				}
				if err != nil {
					httperr.WriteCode(w, req, http.StatusServiceUnavailable, err)
					return nil, false
				}
			} else {
				httperr.Write(w, req, scope.ErrForbiddenCluster)
				return nil, false
			}
		}
		httperr.WriteCode(w, req, http.StatusServiceUnavailable, errors.New("selected cluster client unavailable"))
		return nil, false
	}
	if k == nil || k.Typed == nil {
		httperr.WriteCode(w, req, http.StatusServiceUnavailable, errors.New("selected cluster client unavailable"))
		return nil, false
	}
	selected := *h
	selected.k, selected.clusterID = k, id
	selected.read = beginTypedCollection(req.Context(), rt, k, id, "*")
	if selected.read == nil {
		httperr.Write(w, req, scope.ErrForbiddenCluster)
		return nil, false
	}
	if !selected.inventoryCurrent(req) {
		accountDenied(w, req)
		return nil, false
	}
	if id != h.reg.DefaultID() {
		selected.clusterOps = false
		selected.updateChannel = ""
	}
	return &selected, true
}

func (h *clusterHandler) inventoryCurrent(req *http.Request) bool {
	before := auth.UserFromContext(req.Context())
	live, ok := h.read.current(req.Context())
	return ok && before != nil && live.InventoryOn(h.clusterID) == before.InventoryOn(h.clusterID) &&
		live.InventoryOn(h.clusterID).Allows(req.URL.Path)
}

func (h *clusterHandler) writeInventory(w http.ResponseWriter, req *http.Request, payload any) {
	if !h.inventoryCurrent(req) {
		accountDenied(w, req)
		return
	}
	writeJSON(w, payload)
}

func (h *clusterHandler) writeError(w http.ResponseWriter, req *http.Request, err error) {
	if !h.inventoryCurrent(req) {
		accountDenied(w, req)
		return
	}
	if h.clusterID != h.reg.DefaultID() && !apierrors.IsForbidden(err) && !apierrors.IsUnauthorized(err) && !apierrors.IsNotFound(err) {
		httperr.WriteCode(w, req, http.StatusServiceUnavailable, err)
		return
	}
	httperr.Write(w, req, err)
}

type clusterNode struct {
	Name      string        `json:"name"`
	Roles     []string      `json:"roles,omitempty"`
	Status    string        `json:"status"`
	StartedAt string        `json:"startedAt,omitempty"`
	Pods      *resourcePair `json:"pods,omitempty"`
	CPU       *resourcePair `json:"cpu,omitempty"`
	Memory    *resourcePair `json:"memory,omitempty"`
}

// resourcePair mirrors the dashboard's {used?, capacity?} shape. `used` is
// populated from metrics-server (the metrics.k8s.io aggregated API) when
// it's installed and reachable; it's omitted — not zero — when unknown, so
// the UI can tell "measured idle" apart from "no metrics pipeline" instead
// of rendering a false 0% bar either way. Capacity and used always share a
// unit per resource: CPU is whole/fractional cores (matching how capacity
// was already rendered — "N cores" — so used can carry metrics-server's
// sub-core precision without a wider unit change rippling through the
// dashboard), memory is bytes, pods is a plain count.
type resourcePair struct {
	Used     *float64 `json:"used,omitempty"`
	Capacity int64    `json:"capacity"`
}

type clusterView struct {
	Nodes   []clusterNode `json:"nodes"`
	Version string        `json:"version,omitempty"`
	Name    string        `json:"name,omitempty"`
	Ready   int           `json:"ready"`
	Total   int           `json:"total"`
}

type clusterInfo struct {
	ClusterName      string `json:"clusterName,omitempty"`
	Version          string `json:"version,omitempty"`          // Kubernetes server version
	GameplaneVersion string `json:"gameplaneVersion,omitempty"` // Gameplane control-plane build
	// ClusterOps mirrors the --cluster-ops flag so the dashboard can
	// grey out node-join / kubeconfig actions instead of letting every
	// click run into the handlers' 501. Never omitted: the client must
	// distinguish "off" from "server too old to report it".
	ClusterOps bool `json:"clusterOps"`
	// UpdateChannel is the chart's informational updates.channel label.
	// Nothing consumes it server-side — upgrades happen via Helm — it
	// exists so the dashboard can show which channel this install tracks.
	UpdateChannel string `json:"updateChannel,omitempty"`
}

type clusterStats struct {
	Nodes                 int    `json:"nodes"`
	StorageCapacitySource string `json:"storageCapacitySource"`
	// TotalStorageBytes is configured pool capacity, or legacy node EPHEMERAL
	// capacity when no storage-pool annotation is present.
	TotalStorageBytes int64 `json:"totalStorageBytes"`
	// UsedStorageBytes is NOT disk usage — Kubernetes exposes no such
	// metric without a metrics/monitoring pipeline. It is storage
	// *provisioned*: Bound PV capacity in the reported storage scope, i.e. what has
	// been handed out to workloads regardless of how full those volumes
	// actually are. With networked storage (Ceph, EBS, …) PVs don't come
	// off node disk, so this can legitimately exceed TotalStorageBytes —
	// an honest overcommit signal, not a bug. The JSON field name stays
	// "usedStorageBytes" for API compatibility; the web client is
	// responsible for labeling it "provisioned" and presenting the
	// overcommit case explicitly rather than as a >100% bar.
	UsedStorageBytes int64 `json:"usedStorageBytes"`
}

func (h *clusterHandler) view(w http.ResponseWriter, req *http.Request) {
	h, ok := h.forRequest(w, req)
	if !ok {
		return
	}
	nodes, err := h.k.Typed.CoreV1().Nodes().List(req.Context(), metav1.ListOptions{})
	if err != nil {
		h.writeError(w, req, err)
		return
	}
	if nodes == nil || incompleteInventory(nodes, len(nodes.Items), 0) {
		h.writeError(w, req, errors.New("incomplete inventory"))
		return
	}
	usage := h.fetchNodeUsage(req.Context())
	podCounts := h.countNodePods(req.Context())
	version, _ := h.inventoryVersion(req.Context())
	out := clusterView{
		Nodes:   make([]clusterNode, 0, len(nodes.Items)),
		Version: version,
		Name:    h.clusterName(req.Context()),
		Total:   len(nodes.Items),
	}
	for i := range nodes.Items {
		n := mapNode(&nodes.Items[i])
		if u, ok := usage[n.Name]; ok {
			if n.CPU != nil {
				cpuUsed := u.cpuCores
				n.CPU.Used = &cpuUsed
			}
			if n.Memory != nil {
				memUsed := u.memoryBytes
				n.Memory.Used = &memUsed
			}
		}
		if n.Pods != nil && podCounts != nil {
			podsUsed := float64(podCounts[n.Name])
			n.Pods.Used = &podsUsed
		}
		if n.Status == "Ready" {
			out.Ready++
		}
		out.Nodes = append(out.Nodes, n)
	}
	h.writeInventory(w, req, out)
}

func (h *clusterHandler) info(w http.ResponseWriter, req *http.Request) {
	h, ok := h.forRequest(w, req)
	if !ok {
		return
	}
	version, err := h.inventoryVersion(req.Context())
	if err != nil && h.clusterID != h.reg.DefaultID() {
		h.writeError(w, req, err)
		return
	}
	h.writeInventory(w, req, clusterInfo{
		ClusterName:      h.clusterName(req.Context()),
		Version:          version,
		GameplaneVersion: h.gameplaneVersion,
		ClusterOps:       h.clusterOps,
		UpdateChannel:    h.updateChannel,
	})
}

func (h *clusterHandler) stats(w http.ResponseWriter, req *http.Request) {
	h, ok := h.forRequest(w, req)
	if !ok {
		return
	}
	nodes, err := h.k.Typed.CoreV1().Nodes().List(req.Context(), metav1.ListOptions{})
	if err != nil {
		h.writeError(w, req, err)
		return
	}
	if nodes == nil || incompleteInventory(nodes, len(nodes.Items), 0) {
		h.writeError(w, req, errors.New("incomplete inventory"))
		return
	}
	pvs, err := h.k.Typed.CoreV1().PersistentVolumes().List(req.Context(), metav1.ListOptions{})
	if err != nil {
		h.writeError(w, req, err)
		return
	}
	if pvs == nil || incompleteInventory(pvs, len(pvs.Items), 0) {
		h.writeError(w, req, errors.New("incomplete inventory"))
		return
	}
	stats, err := resolveStorageInventory(req.Context(), h.k, nodes.Items, pvs.Items)
	if err != nil {
		h.writeError(w, req, err)
		return
	}
	h.writeInventory(w, req, stats)
}

// serverVersion returns the selected cluster's Kubernetes version. The view
// tolerates unavailable discovery as partial metadata; remote /cluster/info
// propagates the failure rather than reporting a healthy-looking empty result.
func (h *clusterHandler) serverVersion() (string, error) {
	v, err := h.k.Typed.Discovery().ServerVersion()
	if err != nil {
		return "", err
	}
	if v == nil {
		return "", errors.New("cluster version unavailable")
	}
	return v.GitVersion, nil
}

// clusterName uses the remote registration ID, or the configured local instance
// name when reading the home cluster. Remote display labels come from /clusters.
func (h *clusterHandler) clusterName(ctx context.Context) string {
	if h.clusterID != h.reg.DefaultID() {
		return h.clusterID
	}
	if h.store == nil {
		return ""
	}
	raw, ok, err := h.store.ConfigValue(ctx, "general")
	if err != nil || !ok {
		return ""
	}
	var g struct {
		InstanceName string `json:"instanceName"`
	}
	if err := json.Unmarshal([]byte(raw), &g); err != nil {
		return ""
	}
	return g.InstanceName
}
