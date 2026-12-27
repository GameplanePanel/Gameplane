package handlers

import (
	"context"
	"net/netip"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

// The operator's pending LoadBalancer host is the Service ClusterIP. An
// assigned ingress may also be a private IP. Resolve the owned Service once,
// only for ambiguous numeric native endpoints, before the final access check.
func shareLoadBalancer(ctx context.Context, k *kube.Client, game *unstructured.Unstructured) *corev1.Service {
	expose, _, _ := unstructured.NestedString(game.Object, "spec", "networking", "expose")
	if expose != "LoadBalancer" {
		return nil
	}
	raw, _, _ := unstructured.NestedFieldNoCopy(game.Object, "status", "endpoints")
	endpoints, _ := raw.([]any)
	for _, item := range endpoints {
		ep, _ := item.(map[string]any)
		host, _ := ep["host"].(string)
		if _, err := netip.ParseAddr(strings.Trim(host, "[]")); err != nil {
			continue
		}
		private, _, err := unstructured.NestedBool(ep, "private")
		if err != nil || private {
			continue
		}
		provider, _, err := unstructured.NestedString(ep, "tunnelProvider")
		if err != nil || provider != "" {
			continue
		}
		svc, err := k.Typed.CoreV1().Services(game.GetNamespace()).Get(ctx, game.GetName(), metav1.GetOptions{})
		if err != nil || svc == nil || svc.Name != game.GetName() || svc.Namespace != game.GetNamespace() ||
			svc.DeletionTimestamp != nil || svc.Spec.Type != corev1.ServiceTypeLoadBalancer || len(svc.OwnerReferences) != 1 {
			return nil
		}
		owner := metav1.GetControllerOf(svc)
		if owner == nil || owner.APIVersion != game.GetAPIVersion() || owner.Kind != "GameServer" ||
			owner.Name != game.GetName() || owner.UID == "" || owner.UID != game.GetUID() {
			return nil
		}
		return svc
	}
	return nil
}

func shareIngressMatches(svc *corev1.Service, addr netip.Addr, port int32, ep map[string]any) bool {
	if svc == nil || len(svc.Status.LoadBalancer.Ingress) == 0 {
		return false
	}
	// Match the operator's first-ingress selection. A hostname, when
	// present, takes precedence over the IP.
	ingress := svc.Status.LoadBalancer.Ingress[0]
	ip, err := netip.ParseAddr(ingress.IP)
	if err != nil || ingress.Hostname != "" || ip != addr || ingress.IP == svc.Spec.ClusterIP {
		return false
	}
	name, _ := ep["name"].(string)
	protocol, _ := ep["protocol"].(string)
	for _, p := range svc.Spec.Ports {
		if p.Name == name && p.Port == port && string(p.Protocol) == protocol {
			return true
		}
	}
	return false
}
