package handlers

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

const (
	defaultStorageClassAnnotation = "storageclass.kubernetes.io/is-default-class"
	// The dashboard gives up after 5 seconds, so an unreachable cluster has to
	// answer before that.
	storageClassListTimeout = 4 * time.Second

	storageDefaultInstall = "install"
	storageDefaultCluster = "cluster"
	storageDefaultNone    = "none"
	storageDefaultUnknown = "unknown"
)

// storageClassChoice is one StorageClass. Its parameters, reclaim policy and
// annotations stay in the cluster.
type storageClassChoice struct {
	Name           string `json:"name"`
	Provisioner    string `json:"provisioner"`
	ClusterDefault bool   `json:"clusterDefault"`
}

// storageClassList is the body of GET /storage-classes.
type storageClassList struct {
	// Available is false when the cluster refused or failed the read.
	Available bool `json:"available"`
	// DefaultName is the class a server gets when neither it nor its template
	// names one. DefaultSource says where that name comes from.
	DefaultName   string               `json:"defaultName"`
	DefaultSource string               `json:"defaultSource"`
	Items         []storageClassChoice `json:"items"`
}

type storageClassesHandler struct {
	reg *kube.Registry
	// installDefault is the Helm value for game data on the panel's own cluster.
	installDefault string
}

// MountStorageClasses exposes GET /storage-classes: the storage a new server
// can be placed on. The rule table asks for servers:write in the selected
// cluster and namespace, the permission that lets a caller name a class.
func MountStorageClasses(r chi.Router, reg *kube.Registry, installDefault string) {
	h := &storageClassesHandler{reg: reg, installDefault: installDefault}
	r.Get("/storage-classes", h.list)
}

func (h *storageClassesHandler) list(w http.ResponseWriter, req *http.Request) {
	ns, ok := resolveNS(w, req)
	if !ok {
		return
	}
	k, ok := resolveAccessCluster(w, req, h.reg)
	if !ok {
		return
	}
	ctx := req.Context()
	cluster := scope.RequestedCluster(req)
	initial, err := h.reg.ResolveWorkloadScope(ctx, cluster, ns)
	if err != nil || !initial.Verified() {
		accountDenied(w, req)
		return
	}

	classes, err := readStorageClasses(ctx, k)
	if err != nil {
		slog.WarnContext(ctx, "list storage classes", "cluster", cluster, "err", err)
	}
	installDefault := ""
	home := cluster == h.reg.DefaultID()
	if home {
		installDefault = h.installDefault
	}
	out := storageClassChoices(classes, err == nil, home, installDefault)

	// The list can be slow. Do not answer a caller who lost the permission or
	// whose cluster was registered again meanwhile.
	actor, err := currentWorkloadRead(ctx, access.RuntimeFrom(ctx), k, cluster, ns, workloadReadCheck{
		verify: func(live scope.WorkloadIdentity, _ db.Reader) error {
			if live != initial {
				return errScopeChanged
			}
			return nil
		},
	})
	if err != nil || actor == nil || !actor.Can("servers:write", true, cluster, ns) {
		accountDenied(w, req)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, out)
}

func readStorageClasses(ctx context.Context, k *kube.Client) ([]storagev1.StorageClass, error) {
	ctx, cancel := context.WithTimeout(ctx, storageClassListTimeout)
	defer cancel()
	list, err := k.Typed.StorageV1().StorageClasses().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	return list.Items, nil
}

// storageClassChoices builds the answer. Only the panel's own cluster has a
// known default: the operator of a registered cluster has its own install value,
// which this API cannot see.
func storageClassChoices(classes []storagev1.StorageClass, available, home bool, installDefault string) storageClassList {
	out := storageClassList{Available: available, DefaultSource: storageDefaultUnknown, Items: []storageClassChoice{}}
	var newest *storagev1.StorageClass
	for i := range classes {
		c := &classes[i]
		isDefault := c.Annotations[defaultStorageClassAnnotation] == "true"
		out.Items = append(out.Items, storageClassChoice{Name: c.Name, Provisioner: c.Provisioner, ClusterDefault: isDefault})
		if isDefault && (newest == nil || newerDefaultClass(c, newest)) {
			newest = c
		}
	}
	slices.SortFunc(out.Items, func(a, b storageClassChoice) int { return strings.Compare(a.Name, b.Name) })
	switch {
	case !home:
	case installDefault != "":
		out.DefaultName, out.DefaultSource = installDefault, storageDefaultInstall
	case !available:
	case newest != nil:
		out.DefaultName, out.DefaultSource = newest.Name, storageDefaultCluster
	default:
		out.DefaultSource = storageDefaultNone
	}
	return out
}

// newerDefaultClass picks between two default classes the way Kubernetes does:
// the newest wins, then the first by name.
func newerDefaultClass(a, b *storagev1.StorageClass) bool {
	if a.CreationTimestamp.Equal(&b.CreationTimestamp) {
		return a.Name < b.Name
	}
	return b.CreationTimestamp.Before(&a.CreationTimestamp)
}
