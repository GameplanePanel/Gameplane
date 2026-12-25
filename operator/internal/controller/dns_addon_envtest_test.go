//go:build envtest

package controller

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	"github.com/GameplanePanel/gameplane/addon"
	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

const dnsAddonTestVersion = "0.7.0"

// dnsAddonInstalled returns a reader that has seen the DNS add-on's record.
func dnsAddonInstalled(t *testing.T) AddonReader {
	t.Helper()
	dir := t.TempDir()
	writeAddonRecord(t, dir, addon.DNS, map[string]string{"version": dnsAddonTestVersion, "schema": "1"})
	reader := NewAddonReader(dir, dnsAddonTestVersion, logr.Discard())
	reader.Refresh()
	return reader
}

// TestGameServer_DNSFollowsTheAddon — the operator publishes records for a
// server that already runs once the DNS add-on is installed, and stops when it
// is removed, without a restart and without an edit of the server. The record
// set stays, so nothing is withdrawn at the provider (spec 058, SC-003).
func TestGameServer_DNSFollowsTheAddon(t *testing.T) {
	ns := newNamespace(t)
	seedAgentCA(t, ns, "agent-ca")
	dir := t.TempDir()
	reader := NewAddonReader(dir, dnsAddonTestVersion, logr.Discard())
	reader.SetInterval(50 * time.Millisecond)
	startMgr(t, ns, func(mgr manager.Manager) error {
		if err := mgr.Add(reader); err != nil {
			return err
		}
		return (&GameServerReconciler{
			Client:                 mgr.GetClient(),
			APIReader:              mgr.GetAPIReader(),
			Scheme:                 mgr.GetScheme(),
			AgentImage:             "ghcr.io/gameplanepanel/gameplane/agent:test",
			AgentCASecretName:      "agent-ca",
			AgentCASecretNamespace: ns,
			Addons:                 reader,
		}).SetupWithManager(mgr)
	})

	tmpl := dnsEnvtestTemplate(t)
	gs := buildGameServer(ns, "smp", tmpl.Name)
	gs.Spec.Networking = gameplanev1alpha1.GameServerNetworking{Expose: "LoadBalancer", Hostname: "play.example.com"}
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
		var cur gameplanev1alpha1.GameServer
		if err := k8sClient.Get(context.Background(), key, &cur); err != nil {
			return false, err.Error()
		}
		return len(cur.Status.Endpoints) > 0, "the server has no endpoint yet"
	})
	var rs gameplanev1alpha1.DNSRecordSet
	if err := k8sClient.Get(context.Background(), key, &rs); !apierrors.IsNotFound(err) {
		t.Fatalf("get DNSRecordSet without the add-on: %v, want not found", err)
	}

	writeAddonRecord(t, dir, addon.DNS, map[string]string{"version": dnsAddonTestVersion, "schema": "1"})
	eventually(t, func() (bool, string) {
		if err := k8sClient.Get(context.Background(), key, &rs); err != nil {
			return false, err.Error()
		}
		got := dnsEnvtestRecordValue(&rs, "play.example.com", gameplanev1alpha1.DNSRecordTypeA)
		if len(got) != 1 || got[0] != "203.0.113.5" {
			return false, "A record not set yet"
		}
		var cur gameplanev1alpha1.GameServer
		if err := k8sClient.Get(context.Background(), key, &cur); err != nil {
			return false, err.Error()
		}
		return cur.Status.DNS != nil, "status.dns not set yet"
	})

	if err := os.RemoveAll(filepath.Join(dir, string(addon.DNS))); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() (bool, string) {
		var cur gameplanev1alpha1.GameServer
		if err := k8sClient.Get(context.Background(), key, &cur); err != nil {
			return false, err.Error()
		}
		return cur.Status.DNS == nil, "status.dns still set after the add-on went"
	})
	var kept gameplanev1alpha1.DNSRecordSet
	if err := k8sClient.Get(context.Background(), client.ObjectKeyFromObject(&rs), &kept); err != nil {
		t.Fatalf("get DNSRecordSet after the add-on went: %v, want it kept", err)
	}
	if kept.UID != rs.UID || kept.DeletionTimestamp != nil {
		t.Fatalf("DNSRecordSet = uid %s deletion %v, want the same one, uid %s", kept.UID, kept.DeletionTimestamp, rs.UID)
	}
}
