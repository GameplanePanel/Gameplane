package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// The chart records the operator's address manager in this ConfigMap, next to
// the root policy one. The API only reads it.
const (
	addressManagerConfigMap = "gameplane-address-manager"
	addressManagerMetalLB   = "metallb"
	addressManagerCilium    = "cilium"
	addressManagerNone      = "none"
	addressManagerUnknown   = "unknown"
	defaultMetalLBNamespace = "metallb-system"

	// The operator writes the pool preference as this Service label, which a
	// Cilium pool must select (ciliumPoolLabel in the operator).
	ciliumPoolSelectorLabel = "gameplane.local/lb-pool"
)

var (
	metalLBPools = schema.GroupVersionResource{Group: "metallb.io", Version: "v1beta1", Resource: "ipaddresspools"}
	// Cilium 1.18 added v2; 1.17 and older serve only v2alpha1.
	ciliumPools = []schema.GroupVersionResource{
		{Group: "cilium.io", Version: "v2", Resource: "ciliumloadbalancerippools"},
		{Group: "cilium.io", Version: "v2alpha1", Resource: "ciliumloadbalancerippools"},
	}
)

type addressPoolChoices struct {
	Manager string `json:"manager"`
	clusterChoices
}

// MountAddressPools lists the pool names spec.networking.addressPool accepts:
// for a server about to be created, and for an existing one.
func MountAddressPools(r chi.Router, reg *kube.Registry) {
	r.Get("/address-pools", newServerPoolsHandler(reg))
	r.Get("/servers/{name}/address-pools", serverPoolsHandler(reg))
}

// newServerPoolsHandler serves callers who may create a server in the
// selected namespace.
func newServerPoolsHandler(reg *kube.Registry) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		cl := scope.RequestedCluster(req)
		ns, ok := resolveNS(w, req)
		if !ok {
			return
		}
		mayCreate := func(u *auth.User) bool {
			return u != nil && isPanelSession(ctx) && rbac.InfrastructureAllowed(u, cl, ns, "servers:create", "servers:write")
		}
		if !mayCreate(auth.UserFromContext(ctx)) {
			accountDenied(w, req)
			return
		}
		k, ok := resolveAccessCluster(w, req, reg)
		if !ok {
			return
		}
		target, ok := pinCreateScope(req, reg, k, ns)
		if !ok {
			accountDenied(w, req)
			return
		}
		out := addressPools(ctx, reg, k, target.target)
		// A slow list must not outlive the right to create a server.
		actor, err := currentWorkloadActor(ctx, access.RuntimeFrom(ctx), k, cl, ns)
		if err != nil || !mayCreate(actor) || !target.matches(ctx) {
			accountDenied(w, req)
			return
		}
		writeJSON(w, out)
	}
}

// serverPoolsHandler serves callers who may change this server's address pool.
func serverPoolsHandler(reg *kube.Registry) http.HandlerFunc {
	h := settingsAccess{reg: reg}
	return func(w http.ResponseWriter, req *http.Request) {
		ctx := req.Context()
		b, ok := h.boundServer(req)
		if !ok {
			http.NotFound(w, req)
			return
		}
		edit := b.Server.Request("settings.networking.edit", sa.Selector{Field: "addressPool"},
			sa.Operation{Transport: "HTTP", Name: "PUT /servers/{name}/settings/networking"})
		if !isPanelSession(ctx) || b.Snapshot.Decide(edit, b.Server.Gates(ctx)).Status != access.Permitted {
			accountDenied(w, req)
			return
		}
		t := b.Server.Target
		k, ok := reg.Get(t.Cluster)
		if !ok {
			http.NotFound(w, req)
			return
		}
		out := addressPools(ctx, reg, k, targetScope(t))
		if !h.settingsCurrent(req, b) {
			http.NotFound(w, req)
			return
		}
		writeJSON(w, out)
	}
}

// addressPools reads the pools of the address manager the cluster's operator
// is set up for. Every failure leaves an answer that lets the user type.
func addressPools(ctx context.Context, reg *kube.Registry, k *kube.Client, id scope.WorkloadIdentity) addressPoolChoices {
	ctx, cancel := context.WithTimeout(ctx, clusterChoiceTimeout)
	defer cancel()
	manager, poolNS, err := clusterAddressManager(ctx, reg, k, id)
	if err != nil {
		return addressPoolChoices{addressManagerUnknown, unavailableChoices(ctx, "address manager", err)}
	}
	var items []clusterChoice
	var partial bool
	switch manager {
	case addressManagerMetalLB:
		items, partial, err = metalLBChoices(ctx, k, poolNS)
	case addressManagerCilium:
		items, partial, err = ciliumChoices(ctx, k)
	}
	if err != nil {
		return addressPoolChoices{manager, unavailableChoices(ctx, "address pools", err)}
	}
	return addressPoolChoices{manager, listedChoices(items, partial)}
}

func clusterAddressManager(ctx context.Context, reg *kube.Registry, k *kube.Client, id scope.WorkloadIdentity) (manager, poolNS string, err error) {
	ns, err := securityNamespaceFor(ctx, reg, id.Cluster, id.RegistrationUID)
	if err != nil {
		return "", "", err
	}
	cm, err := k.Typed.CoreV1().ConfigMaps(ns).Get(ctx, addressManagerConfigMap, metav1.GetOptions{})
	if err != nil {
		return "", "", fmt.Errorf("read the address manager: %w", err)
	}
	manager, poolNS = cm.Data["manager"], cm.Data["metalLBNamespace"]
	if poolNS == "" {
		poolNS = defaultMetalLBNamespace
	}
	switch manager {
	case addressManagerMetalLB, addressManagerCilium, addressManagerNone:
	default:
		return "", "", errors.New("unknown address manager")
	}
	if len(validation.IsDNS1123Label(poolNS)) != 0 {
		return "", "", errors.New("invalid address pool namespace")
	}
	return manager, poolNS, nil
}

func listPools(ctx context.Context, k *kube.Client, gvr schema.GroupVersionResource, ns string) ([]unstructured.Unstructured, bool, error) {
	list, err := k.Dynamic.Resource(gvr).Namespace(ns).List(ctx, metav1.ListOptions{Limit: clusterChoiceLimit})
	if err != nil {
		return nil, false, fmt.Errorf("list %s: %w", gvr.GroupResource(), err)
	}
	return list.Items, list.GetContinue() != "", nil
}

func metalLBChoices(ctx context.Context, k *kube.Client, ns string) ([]clusterChoice, bool, error) {
	pools, partial, err := listPools(ctx, k, metalLBPools, ns)
	if err != nil {
		return nil, false, err
	}
	items := make([]clusterChoice, 0, len(pools))
	for i := range pools {
		name := pools[i].GetName()
		if !validNetworkingSetting(nil, "addressPool", name) {
			continue
		}
		ranges, _, _ := unstructured.NestedStringSlice(pools[i].Object, "spec", "addresses")
		items = append(items, clusterChoice{Name: name, Hint: joinHints(ranges...)})
	}
	return items, partial, nil
}

func ciliumChoices(ctx context.Context, k *kube.Client) ([]clusterChoice, bool, error) {
	var pools []unstructured.Unstructured
	var partial bool
	var err error
	for _, gvr := range ciliumPools {
		pools, partial, err = listPools(ctx, k, gvr, "")
		if !apierrors.IsNotFound(err) && !meta.IsNoMatchError(err) {
			break
		}
	}
	if err != nil {
		return nil, false, err
	}
	var items []clusterChoice
	for i := range pools {
		// A disabled pool hands out no new address.
		if off, _, _ := unstructured.NestedBool(pools[i].Object, "spec", "disabled"); off {
			continue
		}
		hint := ciliumRanges(&pools[i])
		for _, name := range ciliumPoolNames(&pools[i]) {
			if validNetworkingSetting(nil, "addressPool", name) {
				items = append(items, clusterChoice{Name: name, Hint: hint})
			}
		}
	}
	return items, partial, nil
}

// ciliumPoolNames returns the preferences the pool's service selector matches.
// They can differ from the pool's own name.
func ciliumPoolNames(pool *unstructured.Unstructured) []string {
	var names []string
	if name, ok, _ := unstructured.NestedString(pool.Object, "spec", "serviceSelector", "matchLabels", ciliumPoolSelectorLabel); ok {
		names = append(names, name)
	}
	rules, _, _ := unstructured.NestedSlice(pool.Object, "spec", "serviceSelector", "matchExpressions")
	for _, entry := range rules {
		rule, ok := entry.(map[string]any)
		if !ok || rule["key"] != ciliumPoolSelectorLabel || rule["operator"] != string(metav1.LabelSelectorOpIn) {
			continue
		}
		values, _, _ := unstructured.NestedStringSlice(rule, "values")
		names = append(names, values...)
	}
	return names
}

func ciliumRanges(pool *unstructured.Unstructured) string {
	blocks, _, _ := unstructured.NestedSlice(pool.Object, "spec", "blocks")
	ranges := make([]string, 0, len(blocks))
	for _, entry := range blocks {
		block, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		cidr, _ := block["cidr"].(string)
		start, _ := block["start"].(string)
		stop, _ := block["stop"].(string)
		if cidr == "" && start != "" {
			cidr = start
			if stop != "" && stop != start {
				cidr += "-" + stop
			}
		}
		ranges = append(ranges, cidr)
	}
	return joinHints(ranges...)
}
