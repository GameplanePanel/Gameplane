//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/intstr"
)

func featureNetworkFrps(t *testing.T) {
	t.Helper()
	envInstance.ApplyYAML(t, "frps.yaml")
	if out, err := envInstance.Kubectl(t.Context(), "-n", ocNS, "rollout", "status", "deployment/e2e-frps", "--timeout=3m"); err != nil {
		t.Fatalf("frps: %v\n%s", err, out)
	}
}

// featureNetworkRelayPolicies is what an administrator adds on Cilium for an
// in-cluster frps: no CIDR rule of the chart or operator matches a Pod there.
func featureNetworkRelayPolicies(t *testing.T, server string) {
	t.Helper()
	tunnel := metav1.LabelSelector{MatchLabels: map[string]string{
		"app.kubernetes.io/name": "gameplane-tunnel", "app.kubernetes.io/instance": server,
	}}
	port := func(n int32) []networkingv1.NetworkPolicyPort {
		p := intstr.FromInt32(n)
		return []networkingv1.NetworkPolicyPort{{Port: &p}}
	}
	policies := []*networkingv1.NetworkPolicy{
		{
			ObjectMeta: metav1.ObjectMeta{Name: server + "-to-frps"},
			Spec: networkingv1.NetworkPolicySpec{
				PodSelector: tunnel, PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
				Egress: []networkingv1.NetworkPolicyEgressRule{{Ports: port(7000), To: []networkingv1.NetworkPolicyPeer{{
					NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": ocNS}},
					PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"app.kubernetes.io/name": "e2e-frps"}},
				}}}},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: server + "-from-tunnel"},
			Spec: networkingv1.NetworkPolicySpec{
				PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{
					"app.kubernetes.io/name": "gameplane-game", "app.kubernetes.io/instance": server,
				}},
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
				Ingress: []networkingv1.NetworkPolicyIngressRule{{
					Ports: port(featureNetworkPort), From: []networkingv1.NetworkPolicyPeer{{PodSelector: &tunnel}},
				}},
			},
		},
	}
	api := envInstance.K8s.NetworkingV1().NetworkPolicies(featureNetworkNS)
	ctx := context.WithoutCancel(t.Context())
	for _, policy := range policies {
		if _, err := api.Create(t.Context(), policy, metav1.CreateOptions{}); err != nil {
			t.Fatalf("create NetworkPolicy %s: %v", policy.Name, err)
		}
		t.Cleanup(func() { _ = api.Delete(ctx, policy.Name, metav1.DeleteOptions{}) })
	}
}

// featureNetworkFRPSpec is an frp tunnel block that is still disabled.
func featureNetworkFRPSpec(remotePort int) map[string]any {
	return map[string]any{
		"enabled": false, "provider": "frp",
		"frp": map[string]any{
			"serverAddr":  ocFrpsAddr,
			"remotePorts": []any{map[string]any{"name": "game", "remotePort": int64(remotePort)}},
		},
	}
}

// featureNetworkEnableTunnel stores the token through the API, as the
// dashboard does, and turns the tunnel on.
func featureNetworkEnableTunnel(t *testing.T, admin *APIClient, server string) {
	t.Helper()
	path := "/servers/" + server + ":tunnel-credentials"
	credentials := map[string]any{"provider": "frp", "values": map[string]string{"token": ocFrpsToken}}
	// The API refuses a server that the operator changes during the request,
	// which happens while a new server settles.
	envInstance.Eventually(t, time.Minute, func() (bool, string) {
		status, body, err := featureStatus(admin, http.MethodPut, path, credentials)
		return err == nil && status == http.StatusNoContent, fmt.Sprintf("PUT %s: %d %v %s", path, status, err, body)
	})
	featureNetworkPatch(t, server, `{"spec":{"networking":{"tunnel":{"enabled":true}}}}`)
}

// featureNetworkRelayed fetches the game page through the frps remote port.
func featureNetworkRelayed(t *testing.T, remotePort int) {
	t.Helper()
	local, stop := detachedPortForward(t.Context(), t, ocNS, "deployment/e2e-frps", remotePort)
	t.Cleanup(stop)
	featureNetworkReachable(t, net.JoinHostPort("127.0.0.1", strconv.Itoa(local)))
}

func featureNetworkTunnelPod(t *testing.T, server string) (*corev1.Pod, string) {
	t.Helper()
	pods, err := envInstance.K8s.CoreV1().Pods(featureNetworkNS).List(t.Context(), metav1.ListOptions{
		LabelSelector: "app.kubernetes.io/name=gameplane-tunnel,app.kubernetes.io/instance=" + server,
	})
	if err != nil {
		return nil, err.Error()
	}
	if len(pods.Items) != 1 {
		return nil, fmt.Sprintf("%d tunnel pods, want 1", len(pods.Items))
	}
	cs, ok := ocContainer(&pods.Items[0], "tunnel")
	if !ok || !cs.Ready || cs.RestartCount != 0 {
		return nil, fmt.Sprintf("tunnel container ready=%v restarts=%d", cs.Ready, cs.RestartCount)
	}
	return &pods.Items[0], ""
}

func TestFeatureNetwork_TunnelWhileAsleep(t *testing.T) {
	t.Parallel()
	const remotePort = 30101
	admin := featureAdmin(t)
	featureNetworkFrps(t)
	tmpl, name := featureNetworkName("relay-tmpl"), featureNetworkName("relay")
	featureNetworkHTTPTemplate(t, tmpl)
	featureNetworkServer(t, name, tmpl, nil, map[string]any{
		"idle":       map[string]any{"enabled": true, "afterMinutes": int64(60)},
		"networking": map[string]any{"tunnel": featureNetworkFRPSpec(remotePort)},
	})
	featureNetworkRelayPolicies(t, name)
	uid := featureNetworkGet(t, name).GetUID()
	// The API answers 404 for a server whose template is not admitted yet.
	waitForAccessTemplate(t, featureNetworkNS, name, tmpl, uid)

	if !t.Run("PUT_tunnel-credentials_creates_an_owned_Secret", func(t *testing.T) {
		featureNetworkEnableTunnel(t, admin, name)
		secretName := name + "-tunnel-auth"
		secret, err := envInstance.K8s.CoreV1().Secrets(featureNetworkNS).Get(t.Context(), secretName, metav1.GetOptions{})
		if err != nil {
			t.Fatalf("get Secret %s: %v", secretName, err)
		}
		if string(secret.Data["token"]) != ocFrpsToken {
			t.Fatal("the Secret does not hold the token that was sent")
		}
		if len(secret.OwnerReferences) != 1 || secret.OwnerReferences[0].UID != uid {
			t.Fatalf("Secret owners = %+v, want the GameServer %s", secret.OwnerReferences, uid)
		}
		ref, _, _ := unstructured.NestedString(featureNetworkGet(t, name).Object, "spec", "networking", "tunnel", "credentialsSecretRef", "name")
		if ref != secretName {
			t.Fatalf("credentialsSecretRef = %q, want %q", ref, secretName)
		}
		// Turning the tunnel on makes the operator change the server again, and
		// the API answers 404 or 403 when that happens during the request.
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			status, body, err := featureStatus(admin, http.MethodGet, "/servers/"+name+":tunnel-credentials", nil)
			if strings.Contains(string(body), ocFrpsToken) {
				t.Fatalf("GET tunnel-credentials returns the token: %d", status)
			}
			if err == nil && status != http.StatusOK && status != http.StatusNotFound && status != http.StatusForbidden {
				t.Fatalf("GET tunnel-credentials: %d %s", status, body)
			}
			return err == nil && status == http.StatusOK, fmt.Sprintf("GET tunnel-credentials: %d %v %s", status, err, body)
		})
	}) {
		return
	}

	t.Run("the_tunnel_stays_connected_while_the_game_sleeps", func(t *testing.T) {
		featureNetworkRelayed(t, remotePort)
		dash, stop := detachedPortForward(t.Context(), t, ocNS, "svc/e2e-frps", 7500)
		t.Cleanup(stop)
		var session, podUID string
		envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
			online, start, detail := ocFrpsProxyStatus(t.Context(), t, dash, string(uid)+".game")
			pod, why := featureNetworkTunnelPod(t, name)
			if !online || start == "" || pod == nil {
				return false, why + " " + detail
			}
			session, podUID = start, string(pod.UID)
			return true, ""
		})

		parked, err := json.Marshal(time.Now().UTC().Format(time.RFC3339))
		if err != nil {
			t.Fatal(err)
		}
		featureNetworkPatch(t, name, `{"metadata":{"annotations":{"gameplane.local/idle-asleep-since":`+string(parked)+`}}}`)
		envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
			_, err := envInstance.K8s.CoreV1().Pods(featureNetworkNS).Get(t.Context(), name+"-0", metav1.GetOptions{})
			return apierrors.IsNotFound(err), fmt.Sprintf("game pod still present (err=%v)", err)
		})

		envInstance.Consistently(t, 45*time.Second, 5*time.Second, func() (bool, string) {
			pod, why := featureNetworkTunnelPod(t, name)
			if pod == nil || string(pod.UID) != podUID {
				return false, "tunnel pod replaced or not ready: " + why
			}
			online, start, detail := ocFrpsProxyStatus(t.Context(), t, dash, string(uid)+".game")
			return online && start == session, "relay session changed: " + detail
		})
		endpoints, _, _ := unstructured.NestedSlice(featureNetworkGet(t, name).Object, "status", "endpoints")
		if !slices.ContainsFunc(endpoints, func(e any) bool {
			m, ok := e.(map[string]any)
			return ok && m["host"] == ocFrpsAddr && m["port"] == int64(remotePort)
		}) {
			t.Fatalf("status.endpoints of the sleeping server = %v, want the frps address", endpoints)
		}
	})
}

func TestFeatureNetwork_SourceRanges(t *testing.T) {
	t.Parallel()
	const remotePort = 30102
	const elsewhere = "192.0.2.0/24"
	admin := featureAdmin(t)
	tmpl, name := featureNetworkName("ranges-tmpl"), featureNetworkName("ranges")
	featureNetworkHTTPTemplate(t, tmpl)
	featureNetworkServer(t, name, tmpl, nil, map[string]any{"networking": map[string]any{
		"expose": "LoadBalancer", "sourceRanges": []any{elsewhere}, "tunnel": featureNetworkFRPSpec(remotePort),
	}})
	ip := featureNetworkIngressIP(t, name, "")
	addr := net.JoinHostPort(ip, strconv.Itoa(featureNetworkPort))
	if got := featureNetworkService(t, name).Spec.LoadBalancerSourceRanges; !slices.Equal(got, []string{elsewhere}) {
		t.Fatalf("loadBalancerSourceRanges = %v, want %s", got, elsewhere)
	}
	// The address this test reaches the load balancer from.
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "udp", net.JoinHostPort(ip, "9"))
	if err != nil {
		t.Fatal(err)
	}
	local, _, err := net.SplitHostPort(conn.LocalAddr().String())
	_ = conn.Close()
	if err != nil {
		t.Fatal(err)
	}
	allow := func(cidr string) {
		featureNetworkPatch(t, name, `{"spec":{"networking":{"sourceRanges":["`+cidr+`"]}}}`)
	}

	if !t.Run("only_listed_sources_reach_the_Service_port", func(t *testing.T) {
		allow(local + "/32")
		featureNetworkReachable(t, addr)
		allow(elsewhere)
		featureNetworkRefused(t, addr)
	}) {
		return
	}

	t.Run("tunnel_traffic_is_not_gated", func(t *testing.T) {
		featureNetworkFrps(t)
		featureNetworkRelayPolicies(t, name)
		featureNetworkEnableTunnel(t, admin, name)
		featureNetworkRelayed(t, remotePort)
		// The list still refuses this direct source.
		featureNetworkRefused(t, addr)
	})
}
