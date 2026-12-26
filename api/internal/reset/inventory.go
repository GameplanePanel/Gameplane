package reset

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// Observe inventories the local cluster and, when enabled, all registrations.
// It never writes a workload, registration, status or credential.
func Observe(ctx context.Context, reg *kube.Registry, secretNamespace string, remoteClusters bool) ([]Scope, error) {
	return observe(ctx, reg, secretNamespace, "", remoteClusters)
}

// ObserveCluster collects the same live UID evidence as the cutover for a single returning registration.
func ObserveCluster(ctx context.Context, reg *kube.Registry, secretNamespace, cluster string) ([]Scope, error) {
	if cluster == "" {
		return nil, errors.New("missing registration name")
	}
	return observe(ctx, reg, secretNamespace, cluster, cluster != reg.DefaultID())
}

func observe(ctx context.Context, reg *kube.Registry, secretNamespace, only string, remoteClusters bool) ([]Scope, error) {
	home := reg.Management()
	if home == nil || (remoteClusters && home.Clusters() == nil) {
		return nil, errors.New("registration inventory unavailable")
	}
	regs := map[string]string{}
	if !home.IsStandalone() {
		regs[reg.DefaultID()] = ""
	}
	if remoteClusters {
		complete, err := kube.WalkInventory(ctx, "", 200, home.Clusters().List, func(entry *unstructured.Unstructured) bool {
			if entry.GetUID() == "" || entry.GetName() == reg.DefaultID() {
				return false
			}
			regs[entry.GetName()] = string(entry.GetUID())
			return true
		})
		if err != nil {
			return nil, fmt.Errorf("list registrations for access reset: %w", err)
		}
		if !complete {
			return nil, errors.New("invalid registration identity in access reset inventory")
		}
	}
	out := []Scope{}
	for cluster, uid := range regs {
		if only != "" && cluster != only {
			continue
		}
		if cluster != reg.DefaultID() {
			read, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := kube.RefreshRegisteredCluster(read, home, reg, secretNamespace, cluster, types.UID(uid))
			cancel()
			if err != nil {
				out = append(out, Scope{Cluster: cluster, Registration: uid, Namespace: "*", Unknown: true})
				continue
			}
		}
		for _, ns := range scope.AllowedNamespaces {
			read, cancel := context.WithTimeout(ctx, 5*time.Second)
			item := observeNamespace(read, reg, cluster, ns, uid)
			cancel()
			out = append(out, item)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Cluster != out[j].Cluster {
			return out[i].Cluster < out[j].Cluster
		}
		return out[i].Namespace < out[j].Namespace
	})
	return out, ctx.Err()
}

func observeNamespace(ctx context.Context, reg *kube.Registry, cluster, ns, registration string) Scope {
	item := Scope{Cluster: cluster, Registration: registration, Namespace: ns, Unknown: true}
	id, err := reg.ResolveWorkloadScope(ctx, cluster, ns)
	if err != nil {
		return item
	}
	item.Registration, item.NamespaceUID = id.RegistrationUID, id.NamespaceUID
	servers, err := reg.ListServers(ctx, cluster, ns)
	if err != nil {
		return item
	}
	next, err := reg.ResolveWorkloadScope(ctx, cluster, ns)
	if err != nil || next != id {
		return item
	}
	item.Unknown = false
	item.Servers = []Server{}
	for _, obj := range servers {
		if obj.GetUID() == "" {
			item.Unknown = true
			continue
		}
		ann := obj.GetAnnotations()
		s := Server{Name: obj.GetName(), UID: string(obj.GetUID()), Owner: ann["gameplane.local/owner-id"]}
		if history := ann[sa.HistoryAnnotation]; history != "" {
			digest := sha256.Sum256([]byte(history))
			s.HistoryDigest = hex.EncodeToString(digest[:])
		}
		if raw := ann["gameplane.local/collaborators"]; raw != "" {
			s.Collaborators = strings.Split(raw, ",")
			slices.Sort(s.Collaborators)
		}
		item.Servers = append(item.Servers, s)
	}
	sort.Slice(item.Servers, func(i, j int) bool { return item.Servers[i].UID < item.Servers[j].UID })
	return item
}
