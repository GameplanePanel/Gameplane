//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

const (
	featureNetworkNS     = "gameplane-games"
	featureNetworkMarker = "featurenet-ok"
	featureNetworkPort   = 8080
)

func featureNetworkName(prefix string) string {
	return fmt.Sprintf("e2e-fn-%s-%d", prefix, time.Now().UnixNano()%1_000_000_000_000)
}

func featureNetworkTemplate(t *testing.T, name string, spec map[string]any) {
	t.Helper()
	spec["displayName"] = "E2E network " + name
	spec["version"] = "1"
	if spec["game"] == nil {
		spec["game"] = "noop"
	}
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1", "kind": "GameTemplate",
		"metadata": map[string]any{"name": name}, "spec": spec,
	}}
	if _, err := envInstance.Dyn.Resource(gameTemplateGVR).Create(t.Context(), obj, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create template %s: %v", name, err)
	}
	ctx := context.WithoutCancel(t.Context())
	t.Cleanup(func() { _ = envInstance.Dyn.Resource(gameTemplateGVR).Delete(ctx, name, metav1.DeleteOptions{}) })
}

// featureNetworkHTTPTemplate is a game that serves one marker page on its advertised port.
func featureNetworkHTTPTemplate(t *testing.T, name string) {
	t.Helper()
	featureNetworkTemplate(t, name, map[string]any{
		"image": "busybox:1.36",
		"command": []any{"sh", "-c", fmt.Sprintf("mkdir -p /tmp/site; echo %s >/tmp/site/index.html; exec httpd -f -p %d -h /tmp/site",
			featureNetworkMarker, featureNetworkPort)},
		"ports": []any{map[string]any{"name": "game", "containerPort": int64(featureNetworkPort), "protocol": "TCP", "advertise": true}},
	})
}

// featureNetworkServer creates a GameServer and deletes it with the test.
func featureNetworkServer(t *testing.T, name, tmpl string, annotations, spec map[string]any) {
	t.Helper()
	spec["templateRef"] = map[string]any{"name": tmpl}
	meta := map[string]any{"name": name, "namespace": featureNetworkNS}
	if annotations != nil {
		meta["annotations"] = annotations
	}
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1", "kind": "GameServer", "metadata": meta, "spec": spec,
	}}
	servers := envInstance.Dyn.Resource(gameServerGVR).Namespace(featureNetworkNS)
	if _, err := servers.Create(t.Context(), obj, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create gameserver %s: %v", name, err)
	}
	ctx := context.WithoutCancel(t.Context())
	t.Cleanup(func() { _ = servers.Delete(ctx, name, metav1.DeleteOptions{}) })
}

func featureNetworkGet(t *testing.T, name string) *unstructured.Unstructured {
	t.Helper()
	obj, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(featureNetworkNS).Get(t.Context(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get gameserver %s: %v", name, err)
	}
	return obj
}

func featureNetworkPatch(t *testing.T, name, patch string) {
	t.Helper()
	if _, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(featureNetworkNS).
		Patch(t.Context(), name, types.MergePatchType, []byte(patch), metav1.PatchOptions{}); err != nil {
		t.Fatalf("patch gameserver %s with %s: %v", name, patch, err)
	}
}

// featureNetworkCondition returns status, reason and message of a condition.
func featureNetworkCondition(obj *unstructured.Unstructured, kind string) (string, string, string) {
	conds, _, _ := unstructured.NestedSlice(obj.Object, "status", "conditions")
	for _, c := range conds {
		if m, ok := c.(map[string]any); ok && m["type"] == kind {
			status, _ := m["status"].(string)
			reason, _ := m["reason"].(string)
			message, _ := m["message"].(string)
			return status, reason, message
		}
	}
	return "", "", ""
}

func featureNetworkWaitCondition(t *testing.T, name, kind, status, reason string) {
	t.Helper()
	envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
		gotStatus, gotReason, message := featureNetworkCondition(featureNetworkGet(t, name), kind)
		return gotStatus == status && gotReason == reason,
			fmt.Sprintf("%s=%q/%q (%s), want %s/%s", kind, gotStatus, gotReason, message, status, reason)
	})
}

func featureNetworkService(t *testing.T, name string) *corev1.Service {
	t.Helper()
	var svc *corev1.Service
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		got, err := envInstance.K8s.CoreV1().Services(featureNetworkNS).Get(t.Context(), name, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		svc = got
		return true, ""
	})
	return svc
}

// featureNetworkIngressIP waits for the Service's load-balancer address; an
// empty want accepts any.
func featureNetworkIngressIP(t *testing.T, name, want string) string {
	t.Helper()
	var ip string
	envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
		ingress := featureNetworkService(t, name).Status.LoadBalancer.Ingress
		if len(ingress) == 0 {
			return false, "Service " + name + " has no load-balancer address"
		}
		ip = ingress[0].IP
		return ip != "" && (want == "" || ip == want), fmt.Sprintf("Service %s address %q, want %q", name, ip, want)
	})
	return ip
}

// featureNetworkFetch gets the marker page on a fresh connection.
func featureNetworkFetch(ctx context.Context, addr string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/", nil)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("get %s: %w", addr, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read %s: %w", addr, err)
	}
	if !strings.Contains(string(body), featureNetworkMarker) {
		return fmt.Errorf("unexpected body from %s: %q", addr, body)
	}
	return nil
}

func featureNetworkReachable(t *testing.T, addr string) {
	t.Helper()
	envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
		err := featureNetworkFetch(t.Context(), addr)
		return err == nil, fmt.Sprint(err)
	})
}

// featureNetworkRefused waits for addr to stop answering and stay that way.
func featureNetworkRefused(t *testing.T, addr string) {
	t.Helper()
	envInstance.Eventually(t, time.Minute, func() (bool, string) {
		return featureNetworkFetch(t.Context(), addr) != nil, addr + " still answers"
	})
	envInstance.Consistently(t, 15*time.Second, time.Second, func() (bool, string) {
		return featureNetworkFetch(t.Context(), addr) != nil, addr + " answered"
	})
}

func TestFeatureNetwork_ClusterIPAndNodePort(t *testing.T) {
	t.Parallel()
	tmpl := featureNetworkName("ports")
	featureNetworkHTTPTemplate(t, tmpl)

	t.Run("a_server_without_expose_gets_a_ClusterIP_Service", func(t *testing.T) {
		t.Parallel()
		name := featureNetworkName("cip")
		featureNetworkServer(t, name, tmpl, nil, map[string]any{})
		svc := featureNetworkService(t, name)
		if svc.Spec.Type != corev1.ServiceTypeClusterIP {
			t.Fatalf("Service type = %s, want ClusterIP", svc.Spec.Type)
		}
		for _, p := range svc.Spec.Ports {
			if p.NodePort != 0 {
				t.Fatalf("port %s has node port %d on a ClusterIP Service", p.Name, p.NodePort)
			}
		}
		if len(svc.Spec.ExternalIPs) != 0 || len(svc.Status.LoadBalancer.Ingress) != 0 {
			t.Fatalf("ClusterIP Service has external addresses: %+v", svc)
		}
	})

	t.Run("a_pinned_node_port_is_used", func(t *testing.T) {
		t.Parallel()
		name := featureNetworkName("np")
		pinned := 32000 + time.Now().Nanosecond()%500
		featureNetworkServer(t, name, tmpl, nil, map[string]any{"networking": map[string]any{
			"expose":        "NodePort",
			"portOverrides": []any{map[string]any{"name": "game", "nodePort": int64(pinned)}},
		}})
		svc := featureNetworkService(t, name)
		if len(svc.Spec.Ports) != 1 || svc.Spec.Ports[0].NodePort != int32(pinned) {
			t.Fatalf("Service ports = %+v, want node port %d", svc.Spec.Ports, pinned)
		}
		featureNetworkReachable(t, net.JoinHostPort(featureNetworkNodeIP(t), strconv.Itoa(pinned)))
		envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
			eps, _, _ := unstructured.NestedSlice(featureNetworkGet(t, name).Object, "status", "endpoints")
			found := slices.ContainsFunc(eps, func(e any) bool {
				m, ok := e.(map[string]any)
				return ok && m["port"] == int64(pinned)
			})
			return found, fmt.Sprintf("status.endpoints = %v, want port %d", eps, pinned)
		})
	})

	t.Run("a_request_nobody_serves_is_AssignmentPending", func(t *testing.T) {
		t.Parallel()
		name := featureNetworkName("pending")
		featureNetworkServer(t, name, tmpl, nil, map[string]any{"networking": map[string]any{
			"expose": "LoadBalancer", "loadBalancerClass": "e2e.gameplane.local/nobody", "addressPool": "pool-us-east",
		}})
		featureNetworkWaitCondition(t, name, "AddressAssignment", "False", "AssignmentPending")
	})
}

func featureNetworkNodeIP(t *testing.T) string {
	t.Helper()
	nodes, err := envInstance.K8s.CoreV1().Nodes().List(t.Context(), metav1.ListOptions{})
	if err != nil {
		t.Fatalf("list nodes: %v", err)
	}
	for _, node := range nodes.Items {
		for _, a := range node.Status.Addresses {
			if a.Type == corev1.NodeInternalIP {
				return a.Address
			}
		}
	}
	t.Fatal("no node InternalIP")
	return ""
}

// featureNetworkCiliumLBIPAM makes Cilium's LB IPAM serve the
// io.cilium/l2-announcer class, which MetalLB ignores, so the two managers
// never fight over one Service.
func featureNetworkCiliumLBIPAM(t *testing.T) {
	t.Helper()
	ctx := context.WithoutCancel(t.Context())
	maps := envInstance.K8s.CoreV1().ConfigMaps("kube-system")
	cm, err := maps.Get(ctx, "cilium-config", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("this test needs the Cilium cluster (GAMEPLANE_E2E_CNI=cilium): %v", err)
	}
	set := func(patch string) {
		if _, err := maps.Patch(ctx, "cilium-config", types.MergePatchType, []byte(patch), metav1.PatchOptions{}); err != nil {
			t.Errorf("patch cilium-config: %v", err)
			return
		}
		for _, args := range [][]string{
			{"-n", "kube-system", "rollout", "restart", "deployment/cilium-operator"},
			{"-n", "kube-system", "rollout", "status", "deployment/cilium-operator", "--timeout=3m"},
		} {
			if out, err := envInstance.Kubectl(ctx, args...); err != nil {
				t.Errorf("kubectl %v: %v\n%s", args, err, out)
			}
		}
	}
	restore := `{"data":{"enable-l2-announcements":null}}`
	if old, ok := cm.Data["enable-l2-announcements"]; ok {
		restore = fmt.Sprintf(`{"data":{"enable-l2-announcements":%q}}`, old)
	}
	t.Cleanup(func() { set(restore) })
	set(`{"data":{"enable-l2-announcements":"true"}}`)
}

// Not parallel: both subtests change the operator's address manager.
func TestFeatureNetwork_AddressManagers(t *testing.T) {
	tmpl := featureNetworkName("pools")
	featureNetworkHTTPTemplate(t, tmpl)

	t.Run("without_a_manager_the_request_is_reported_unhonored", func(t *testing.T) {
		featureHelm(t, "--set", "operator.addressManager=none")
		name := featureNetworkName("nomgr")
		featureNetworkServer(t, name, tmpl, nil, map[string]any{"networking": map[string]any{
			"expose": "LoadBalancer", "addressPool": "pool-us-west",
		}})
		featureNetworkWaitCondition(t, name, "AddressAssignment", "False", "NoAddressManagerConfigured")
		svc := featureNetworkService(t, name)
		if got := svc.Annotations["metallb.io/address-pool"]; got != "" {
			t.Fatalf("Service asks MetalLB for pool %q with addressManager=none", got)
		}
		if got := svc.Labels["gameplane.local/lb-pool"]; got != "" {
			t.Fatalf("Service has Cilium pool label %q with addressManager=none", got)
		}
	})

	t.Run("a_Cilium_pool_preference_is_written_and_honored", func(t *testing.T) {
		featureNetworkCiliumLBIPAM(t)
		featureHelm(t, "--set", "operator.addressManager=cilium")
		pool := featureNetworkName("cil")
		// TEST-NET-2: only the assignment is checked, no traffic goes there.
		const first, pinned = "198.51.100.240", "198.51.100.245"
		pools := envInstance.Dyn.Resource(schema.GroupVersionResource{Group: "cilium.io", Version: "v2", Resource: "ciliumloadbalancerippools"})
		if _, err := pools.Create(t.Context(), &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "cilium.io/v2", "kind": "CiliumLoadBalancerIPPool", "metadata": map[string]any{"name": pool},
			"spec": map[string]any{
				"blocks":          []any{map[string]any{"cidr": first + "/28"}},
				"serviceSelector": map[string]any{"matchLabels": map[string]any{"gameplane.local/lb-pool": pool}},
			},
		}}, metav1.CreateOptions{}); err != nil {
			t.Fatalf("create Cilium pool: %v", err)
		}
		ctx := context.WithoutCancel(t.Context())
		t.Cleanup(func() { _ = pools.Delete(ctx, pool, metav1.DeleteOptions{}) })

		name := featureNetworkName("cilsrv")
		featureNetworkServer(t, name, tmpl, nil, map[string]any{"networking": map[string]any{
			"expose": "LoadBalancer", "loadBalancerClass": "io.cilium/l2-announcer", "addressPool": pool,
		}})
		ip := featureNetworkIngressIP(t, name, "")
		if !strings.HasPrefix(ip, "198.51.100.") {
			t.Fatalf("address %s is not from the requested pool", ip)
		}
		if got := featureNetworkService(t, name).Labels["gameplane.local/lb-pool"]; got != pool {
			t.Fatalf("Service pool label = %q, want %q", got, pool)
		}
		featureNetworkWaitCondition(t, name, "AddressAssignment", "True", "Assigned")

		featureNetworkPatch(t, name, `{"spec":{"networking":{"address":"`+pinned+`"}}}`)
		featureNetworkIngressIP(t, name, pinned)
		if got := featureNetworkService(t, name).Annotations["lbipam.cilium.io/ips"]; got != pinned {
			t.Fatalf("Service lbipam.cilium.io/ips = %q, want %q", got, pinned)
		}
	})
}
