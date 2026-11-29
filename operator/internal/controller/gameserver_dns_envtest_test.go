//go:build envtest

package controller

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// withGameServerReconcilerDNS is withGameServerReconciler with DNSEnabled set,
// so the operator builds DNSRecordSets for game servers (spec 046).
func withGameServerReconcilerDNS(t *testing.T, ns string) setupReconciler {
	t.Helper()
	seedAgentCA(t, ns, "agent-ca")
	return func(mgr manager.Manager) error {
		return (&GameServerReconciler{
			Client:                 mgr.GetClient(),
			APIReader:              mgr.GetAPIReader(),
			Scheme:                 mgr.GetScheme(),
			AgentImage:             "ghcr.io/gameplanepanel/gameplane/agent:test",
			AgentCASecretName:      "agent-ca",
			AgentCASecretNamespace: ns,
			DNSEnabled:             true,
		}).SetupWithManager(mgr)
	}
}

// dnsEnvtestTemplate creates a template that declares one SRV record for its
// advertised "game" port.
func dnsEnvtestTemplate(t *testing.T) *gameplanev1alpha1.GameTemplate {
	t.Helper()
	tmpl := buildGameTemplate(uniqueName("minecraft"))
	tmpl.Spec.SRV = []gameplanev1alpha1.GameTemplateSRV{{Service: "minecraft", Protocol: "tcp", Port: "game"}}
	if err := k8sClient.Create(context.Background(), tmpl); err != nil {
		t.Fatalf("create template: %v", err)
	}
	deleteCleanup(t, tmpl)
	return tmpl
}

// dnsEnvtestSetLoadBalancerIP stands in for the cloud load balancer, which
// envtest does not run: it writes an ingress IP into the Service status.
func dnsEnvtestSetLoadBalancerIP(t *testing.T, key types.NamespacedName, ip string) {
	t.Helper()
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var svc corev1.Service
		if err := k8sClient.Get(context.Background(), key, &svc); err != nil {
			return err
		}
		svc.Status.LoadBalancer.Ingress = []corev1.LoadBalancerIngress{{IP: ip}}
		return k8sClient.Status().Update(context.Background(), &svc)
	}); err != nil {
		t.Fatalf("set load balancer ingress: %v", err)
	}
}

// dnsEnvtestRecordValue returns the values of the record of the given name and
// type in a DNSRecordSet spec, or nil.
func dnsEnvtestRecordValue(rs *gameplanev1alpha1.DNSRecordSet, name string, typ gameplanev1alpha1.DNSRecordType) []string {
	for _, r := range rs.Spec.Records {
		if r.Name == name && r.Type == typ {
			return r.Values
		}
	}
	return nil
}

// TestGameServer_DNSRecordSetPublishesLoadBalancer — a LoadBalancer server with
// a hostname gets a DNSRecordSet (owned by the GameServer) with an A record at
// the hostname and an SRV record for the template's SRV entry, and the
// ExternalDNS hostname hint stays on the Service.
func TestGameServer_DNSRecordSetPublishesLoadBalancer(t *testing.T) {
	ns := newNamespace(t)
	startMgr(t, ns, withGameServerReconcilerDNS(t, ns))

	tmpl := dnsEnvtestTemplate(t)
	gs := buildGameServer(ns, "smp", tmpl.Name)
	gs.Spec.Networking = gameplanev1alpha1.GameServerNetworking{
		Expose:   "LoadBalancer",
		Hostname: "play.example.com",
	}
	if err := k8sClient.Create(context.Background(), gs); err != nil {
		t.Fatalf("create gameserver: %v", err)
	}

	key := types.NamespacedName{Namespace: ns, Name: "smp"}
	eventually(t, func() (bool, string) {
		var svc corev1.Service
		if err := k8sClient.Get(context.Background(), key, &svc); err != nil {
			return false, err.Error()
		}
		if svc.Spec.Type != corev1.ServiceTypeLoadBalancer {
			return false, "not a LoadBalancer yet"
		}
		return true, ""
	})
	dnsEnvtestSetLoadBalancerIP(t, key, "203.0.113.5")

	eventually(t, func() (bool, string) {
		var rs gameplanev1alpha1.DNSRecordSet
		if err := k8sClient.Get(context.Background(), key, &rs); err != nil {
			return false, err.Error()
		}
		if got := dnsEnvtestRecordValue(&rs, "play.example.com", gameplanev1alpha1.DNSRecordTypeA); len(got) != 1 || got[0] != "203.0.113.5" {
			return false, "A record not set yet"
		}
		if got := dnsEnvtestRecordValue(&rs, "_minecraft._tcp.play.example.com", gameplanev1alpha1.DNSRecordTypeSRV); len(got) != 1 || got[0] != "0 0 25565 play.example.com." {
			return false, "SRV record not set yet"
		}
		if len(rs.OwnerReferences) != 1 || rs.OwnerReferences[0].Kind != "GameServer" ||
			rs.OwnerReferences[0].Name != "smp" || rs.OwnerReferences[0].Controller == nil || !*rs.OwnerReferences[0].Controller {
			return false, "owner reference to the GameServer missing"
		}
		return true, ""
	})

	var svc corev1.Service
	if err := k8sClient.Get(context.Background(), key, &svc); err != nil {
		t.Fatalf("get service: %v", err)
	}
	if got := svc.Annotations[externalDNSHostnameAnnotation]; got != "play.example.com" {
		t.Errorf("ExternalDNS hostname annotation = %q, want play.example.com", got)
	}
}

// TestGameServer_DNSRecordSetFollowsPortOverride — a port override changes the
// Service port, so the SRV record follows the new public port.
func TestGameServer_DNSRecordSetFollowsPortOverride(t *testing.T) {
	ns := newNamespace(t)
	startMgr(t, ns, withGameServerReconcilerDNS(t, ns))

	tmpl := dnsEnvtestTemplate(t)
	gs := buildGameServer(ns, "smp", tmpl.Name)
	gs.Spec.Networking = gameplanev1alpha1.GameServerNetworking{
		Expose:   "LoadBalancer",
		Hostname: "play.example.com",
	}
	if err := k8sClient.Create(context.Background(), gs); err != nil {
		t.Fatalf("create gameserver: %v", err)
	}

	key := types.NamespacedName{Namespace: ns, Name: "smp"}
	eventually(t, func() (bool, string) {
		var svc corev1.Service
		if err := k8sClient.Get(context.Background(), key, &svc); err != nil {
			return false, err.Error()
		}
		return true, ""
	})
	dnsEnvtestSetLoadBalancerIP(t, key, "203.0.113.5")

	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var cur gameplanev1alpha1.GameServer
		if err := k8sClient.Get(context.Background(), key, &cur); err != nil {
			return err
		}
		cur.Spec.Networking.PortOverrides = []gameplanev1alpha1.PortOverride{{Name: "game", ServicePort: 25570}}
		return k8sClient.Update(context.Background(), &cur)
	}); err != nil {
		t.Fatalf("update port override: %v", err)
	}

	eventually(t, func() (bool, string) {
		var rs gameplanev1alpha1.DNSRecordSet
		if err := k8sClient.Get(context.Background(), key, &rs); err != nil {
			return false, err.Error()
		}
		if got := dnsEnvtestRecordValue(&rs, "_minecraft._tcp.play.example.com", gameplanev1alpha1.DNSRecordTypeSRV); len(got) != 1 || got[0] != "0 0 25570 play.example.com." {
			return false, "SRV port not updated yet"
		}
		return true, ""
	})
}

// TestGameServer_DNSRecordSetDeletedWhenPublishIsFalse — turning publish off
// withdraws the DNSRecordSet.
func TestGameServer_DNSRecordSetDeletedWhenPublishIsFalse(t *testing.T) {
	ns := newNamespace(t)
	startMgr(t, ns, withGameServerReconcilerDNS(t, ns))

	tmpl := dnsEnvtestTemplate(t)
	gs := buildGameServer(ns, "smp", tmpl.Name)
	gs.Spec.Networking = gameplanev1alpha1.GameServerNetworking{
		Expose:   "LoadBalancer",
		Hostname: "play.example.com",
	}
	if err := k8sClient.Create(context.Background(), gs); err != nil {
		t.Fatalf("create gameserver: %v", err)
	}

	key := types.NamespacedName{Namespace: ns, Name: "smp"}
	eventually(t, func() (bool, string) {
		var svc corev1.Service
		if err := k8sClient.Get(context.Background(), key, &svc); err != nil {
			return false, err.Error()
		}
		return true, ""
	})
	dnsEnvtestSetLoadBalancerIP(t, key, "203.0.113.5")
	eventually(t, func() (bool, string) {
		var rs gameplanev1alpha1.DNSRecordSet
		if err := k8sClient.Get(context.Background(), key, &rs); err != nil {
			return false, err.Error()
		}
		return true, ""
	})

	publish := false
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var cur gameplanev1alpha1.GameServer
		if err := k8sClient.Get(context.Background(), key, &cur); err != nil {
			return err
		}
		cur.Spec.Networking.DNS = &gameplanev1alpha1.GameServerDNS{Publish: &publish}
		return k8sClient.Update(context.Background(), &cur)
	}); err != nil {
		t.Fatalf("set publish=false: %v", err)
	}

	eventually(t, func() (bool, string) {
		var rs gameplanev1alpha1.DNSRecordSet
		err := k8sClient.Get(context.Background(), key, &rs)
		if apierrors.IsNotFound(err) {
			return true, ""
		}
		if err != nil {
			return false, err.Error()
		}
		return false, "DNSRecordSet still present"
	})
}
