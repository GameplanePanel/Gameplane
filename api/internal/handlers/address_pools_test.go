package handlers

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// poolDynamic answers the pool kinds, which the shared fixtures don't know.
type poolDynamic struct {
	dynamic.Interface
	pools *dynamicfake.FakeDynamicClient
}

func (d poolDynamic) Resource(gvr schema.GroupVersionResource) dynamic.NamespaceableResourceInterface {
	if gvr.Group == metalLBPools.Group || gvr.Group == ciliumPools[0].Group {
		return d.pools.Resource(gvr)
	}
	return d.Interface.Resource(gvr)
}

func servePools(k *kube.Client, objs ...runtime.Object) *dynamicfake.FakeDynamicClient {
	pools := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		metalLBPools: "IPAddressPoolList", ciliumPools[0]: "CiliumLoadBalancerIPPoolList", ciliumPools[1]: "CiliumLoadBalancerIPPoolList",
	}, objs...)
	k.Dynamic = poolDynamic{k.Dynamic, pools}
	return pools
}

func poolObject(apiVersion, kind, ns, name string, spec map[string]any) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{Object: map[string]any{"apiVersion": apiVersion, "kind": kind, "spec": spec}}
	obj.SetName(name)
	obj.SetNamespace(ns)
	return obj
}

func metalLBPool(ns, name string, ranges ...any) *unstructured.Unstructured {
	return poolObject("metallb.io/v1beta1", "IPAddressPool", ns, name, map[string]any{"addresses": ranges})
}

func ciliumPool(version, name string, selector, extra map[string]any) *unstructured.Unstructured {
	spec := map[string]any{"serviceSelector": selector}
	for key, value := range extra {
		spec[key] = value
	}
	return poolObject("cilium.io/"+version, "CiliumLoadBalancerIPPool", "", name, spec)
}

func poolLabel(name string) map[string]any {
	return map[string]any{"matchLabels": map[string]any{ciliumPoolSelectorLabel: name}}
}

// setAddressManager writes the ConfigMap the chart renders.
func setAddressManager(t *testing.T, reg *kube.Registry, k *kube.Client, ns string, data map[string]string) {
	t.Helper()
	reg.SetControlPlaneNamespace(secSetNamespace)
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: addressManagerConfigMap, Namespace: ns}, Data: data}
	if _, err := k.Typed.CoreV1().ConfigMaps(ns).Create(t.Context(), cm, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
}

func readPools(t *testing.T, cl string, data map[string]string, prepare func(*dynamicfake.FakeDynamicClient), objs ...runtime.Object) addressPoolChoices {
	t.Helper()
	reg := bindingTestRegistry()
	k, _ := reg.Get(cl)
	pools := servePools(k, objs...)
	if prepare != nil {
		prepare(pools)
	}
	ns := secSetNamespace
	if cl != scope.DefaultCluster {
		ns = defaultRemoteControlPlaneNamespace
	}
	if data != nil {
		setAddressManager(t, reg, k, ns, data)
	}
	return addressPools(t.Context(), reg, k, scope.WorkloadIdentity{Cluster: cl, RegistrationUID: cl + "-generation", Namespace: scope.DefaultNamespace})
}

func TestMetalLBPoolsComeFromTheConfiguredNamespace(t *testing.T) {
	objs := []runtime.Object{
		metalLBPool("metallb-system", "public", "192.0.2.0/28", "2001:db8::/120"),
		metalLBPool("metallb-system", "lan", "10.0.0.10-10.0.0.20"),
		metalLBPool("elsewhere", "other", "203.0.113.0/28"),
	}
	for _, cl := range []string{scope.DefaultCluster, "remote"} {
		got := readPools(t, cl, map[string]string{"manager": "metallb"}, nil, objs...)
		if got.Manager != "metallb" || !got.Available || !slices.Equal(choiceNames(got.clusterChoices), []string{"lan", "public"}) || got.Items[1].Hint != "192.0.2.0/28, 2001:db8::/120" {
			t.Errorf("%s: %+v", cl, got)
		}
	}
	got := readPools(t, scope.DefaultCluster, map[string]string{"manager": "metallb", "metalLBNamespace": "elsewhere"}, nil, objs...)
	if !slices.Equal(choiceNames(got.clusterChoices), []string{"other"}) {
		t.Errorf("configured namespace: %+v", got)
	}
}

// The value a user picks is the label the pool selects, not the pool's name.
func TestCiliumPoolsListTheSelectedPreferences(t *testing.T) {
	in := map[string]any{"matchExpressions": []any{
		map[string]any{"key": ciliumPoolSelectorLabel, "operator": "In", "values": []any{"games", "voice"}},
		map[string]any{"key": ciliumPoolSelectorLabel, "operator": "NotIn", "values": []any{"excluded"}},
		map[string]any{"key": "other", "operator": "In", "values": []any{"foreign"}},
	}}
	got := readPools(t, scope.DefaultCluster, map[string]string{"manager": "cilium"}, nil,
		ciliumPool("v2", "pool-a", poolLabel("games"), map[string]any{"blocks": []any{map[string]any{"cidr": "192.0.2.0/28"}}}),
		ciliumPool("v2", "pool-b", in, map[string]any{"blocks": []any{map[string]any{"start": "198.51.100.5", "stop": "198.51.100.9"}, map[string]any{"start": "198.51.100.20"}}}),
		ciliumPool("v2", "pool-off", poolLabel("closed"), map[string]any{"disabled": true}),
		ciliumPool("v2", "pool-open", nil, nil),
		ciliumPool("v2", "pool-bad", poolLabel("Not A Name"), nil))
	if got.Manager != "cilium" || !got.Available || !slices.Equal(choiceNames(got.clusterChoices), []string{"games", "voice"}) {
		t.Fatalf("pools = %+v", got)
	}
	const second = "198.51.100.5-198.51.100.9, 198.51.100.20"
	if got.Items[0].Hint != "192.0.2.0/28, "+second || got.Items[1].Hint != second {
		t.Fatalf("ranges = %+v", got.Items)
	}
}

func failPools(version string, err error) func(*dynamicfake.FakeDynamicClient) {
	return func(pools *dynamicfake.FakeDynamicClient) {
		pools.PrependReactor("list", "*", func(action clienttesting.Action) (bool, runtime.Object, error) {
			return version == "" || action.GetResource().Version == version, nil, err
		})
	}
}

func TestCiliumPoolsFallBackToTheOlderVersion(t *testing.T) {
	missing := apierrors.NewNotFound(ciliumPools[0].GroupResource(), "")
	got := readPools(t, scope.DefaultCluster, map[string]string{"manager": "cilium"}, failPools("v2", missing), ciliumPool("v2alpha1", "old", poolLabel("games"), nil))
	if !got.Available || !slices.Equal(choiceNames(got.clusterChoices), []string{"games"}) {
		t.Fatalf("pools = %+v", got)
	}
}

func TestAddressPoolsExplainAMissingList(t *testing.T) {
	denied := apierrors.NewForbidden(metalLBPools.GroupResource(), "secret-pool", nil)
	for name, tt := range map[string]struct {
		data      map[string]string
		fail      error
		manager   string
		available bool
	}{
		"no address manager":   {map[string]string{"manager": "none"}, nil, "none", true},
		"no ConfigMap":         {nil, nil, "unknown", false},
		"unknown manager":      {map[string]string{"manager": "other"}, nil, "unknown", false},
		"invalid namespace":    {map[string]string{"manager": "metallb", "metalLBNamespace": "a/b"}, nil, "unknown", false},
		"MetalLB denied":       {map[string]string{"manager": "metallb"}, denied, "metallb", false},
		"Cilium not installed": {map[string]string{"manager": "cilium"}, apierrors.NewNotFound(ciliumPools[0].GroupResource(), ""), "cilium", false},
	} {
		t.Run(name, func(t *testing.T) {
			var prepare func(*dynamicfake.FakeDynamicClient)
			if tt.fail != nil {
				prepare = failPools("", tt.fail)
			}
			got := readPools(t, scope.DefaultCluster, tt.data, prepare)
			if got.Manager != tt.manager || got.Available != tt.available || got.Items == nil || len(got.Items) != 0 {
				t.Fatalf("pools = %+v", got)
			}
		})
	}
}

func choicePlacement(t *testing.T, grants ...string) (*access.Runtime, *auth.User) {
	t.Helper()
	rt, u, k, _ := inlineTestPlacement(t, grants...)
	servePools(k, metalLBPool("metallb-system", "public", "192.0.2.0/28"))
	setAddressManager(t, rt.Registry, k, secSetNamespace, map[string]string{"manager": "metallb"})
	return rt, u
}

func TestNewServerPoolsNeedTheRightToCreate(t *testing.T) {
	rt, writer := choicePlacement(t, "servers:read", "servers:write", "templates:read")
	seedRole(t, rt.Store, "choice-reader", "servers:read")
	reader := workloadTestActor(t, rt.Store, "choice-reader", "choice-reader")
	got, _ := getChoices(t, choiceRouter(rt, writer), "/address-pools", http.StatusOK)
	if got.Manager != "metallb" || !slices.Equal(choiceNames(got.clusterChoices), []string{"public"}) {
		t.Fatalf("pools = %+v", got)
	}
	// The role is bound to the home cluster only.
	getChoices(t, choiceRouter(rt, writer), "/address-pools?cluster=remote", http.StatusForbidden)
	if _, body := getChoices(t, choiceRouter(rt, reader), "/address-pools", http.StatusForbidden); strings.Contains(body, "public") {
		t.Fatal(body)
	}
}

func TestServerPoolsFollowTheAddressPoolSetting(t *testing.T) {
	rt, writer := choicePlacement(t, "servers:read", "servers:write", "templates:read")
	srv, err := rt.Resolve(t.Context(), "local", scope.DefaultNamespace, "arena")
	if err != nil {
		t.Fatal(err)
	}
	grant := func(action, field string) sa.Grant {
		return sa.Grant{Action: action, Selectors: []sa.Selector{srv.Request(action, sa.Selector{Field: field}, access.Projection(action)).Selector}}
	}
	const view, edit, path = "settings.networking.view", "settings.networking.edit", "/servers/arena/address-pools"
	editor := choiceMember(t, rt, "pool-editor", grant(view, "addressPool"), grant(edit, "addressPool"))
	for name, u := range map[string]*auth.User{"writer": writer, "editor": editor} {
		got, _ := getChoices(t, choiceRouter(rt, u), path, http.StatusOK)
		if !slices.Equal(choiceNames(got.clusterChoices), []string{"public"}) {
			t.Errorf("%s: %+v", name, got)
		}
	}
	viewer := choiceMember(t, rt, "pool-viewer", grant(view, "addressPool"))
	getChoices(t, choiceRouter(rt, viewer), path, http.StatusForbidden)
	sibling := choiceMember(t, rt, "hostname-editor", grant(view, "hostname"), grant(edit, "hostname"))
	getChoices(t, choiceRouter(rt, sibling), path, http.StatusForbidden)
	stranger := &auth.User{ID: seedUser(t, rt.Store, "stranger", assignedServersOnly, "")}
	getChoices(t, choiceRouter(rt, stranger), path, http.StatusNotFound)
	getChoices(t, choiceRouter(rt, writer), "/servers/absent/address-pools", http.StatusNotFound)
}
