//go:build envtest

package controller

import (
	"context"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// withGameServerReconcilerEvents is withGameServerReconciler plus an event
// recorder, so tests can assert on the DataClaim* events.
func withGameServerReconcilerEvents(t *testing.T, ns string, rec *events.FakeRecorder) setupReconciler {
	t.Helper()
	seedAgentCA(t, ns, "agent-ca")
	return func(mgr manager.Manager) error {
		return (&GameServerReconciler{
			Client:                 mgr.GetClient(),
			APIReader:              mgr.GetAPIReader(),
			Scheme:                 mgr.GetScheme(),
			EventRecorder:          rec,
			AgentImage:             "ghcr.io/gameplanepanel/gameplane/agent:test",
			AgentCASecretName:      "agent-ca",
			AgentCASecretNamespace: ns,
		}).SetupWithManager(mgr)
	}
}

// seedRetainedDataClaim creates an unowned <server>-data claim, as left behind
// by an orphan-cascade delete or created by hand.
func seedRetainedDataClaim(t *testing.T, ns, server string, annotations map[string]string) *corev1.PersistentVolumeClaim {
	t.Helper()
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: server + "-data", Namespace: ns, Annotations: annotations},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{
				corev1.ResourceStorage: resource.MustParse("1Gi"),
			}},
		},
	}
	if err := k8sClient.Create(context.Background(), pvc); err != nil {
		t.Fatalf("create retained claim: %v", err)
	}
	deleteCleanup(t, pvc)
	return pvc
}

func getDataClaim(t *testing.T, ns, server string) *corev1.PersistentVolumeClaim {
	t.Helper()
	var pvc corev1.PersistentVolumeClaim
	if err := k8sClient.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: server + "-data"}, &pvc); err != nil {
		t.Fatalf("get data claim: %v", err)
	}
	return &pvc
}

func createDataClaimServer(t *testing.T, ns, name string) *gameplanev1alpha1.GameServer {
	t.Helper()
	tmpl := buildGameTemplate(uniqueName("plain"))
	if err := k8sClient.Create(context.Background(), tmpl); err != nil {
		t.Fatalf("create template: %v", err)
	}
	deleteCleanup(t, tmpl)
	gs := buildGameServer(ns, name, tmpl.Name)
	if err := k8sClient.Create(context.Background(), gs); err != nil {
		t.Fatalf("create gameserver: %v", err)
	}
	deleteCleanup(t, gs)
	return gs
}

// dataClaimBlocked reports whether gs shows Ready=False/DataClaimNotOwned.
func dataClaimBlocked(gs *gameplanev1alpha1.GameServer) (bool, string) {
	c := meta.FindStatusCondition(gs.Status.Conditions, "Ready")
	if c == nil {
		return false, "no Ready condition yet"
	}
	return c.Status == metav1.ConditionFalse && c.Reason == GameServerConditionReasonDataClaimNotOwned, c.Reason + ": " + c.Message
}

// TestGameServer_DataClaimNotAdoptedWhenUnowned proves DI-4: an existing,
// unowned <server>-data claim is never adopted (no ownerReference is ever
// added, so garbage collection cannot delete it with the GameServer), the
// GameServer reports Ready=False/DataClaimNotOwned with a Warning event, and
// the claim is still present after the GameServer is deleted.
func TestGameServer_DataClaimNotAdoptedWhenUnowned(t *testing.T) {
	ns := newNamespace(t)
	rec := events.NewFakeRecorder(64)
	startMgr(t, ns, withGameServerReconcilerEvents(t, ns, rec))
	seedRetainedDataClaim(t, ns, "smp", nil)
	gs := createDataClaimServer(t, ns, "smp")

	// The blocked condition is reported, with the specific reason.
	eventually(t, func() (bool, string) { return dataClaimBlocked(getGameServer(t, ns, "smp")) })
	if got := getGameServer(t, ns, "smp").Status.Phase; got != gameplanev1alpha1.GameServerPhasePending {
		t.Errorf("phase = %q, want Pending", got)
	}
	waitEventPrefix(t, rec, "Warning DataClaimNotOwned")

	// Several passes later the claim is still untouched: no owner, spec intact.
	consistently(t, 3*time.Second, func() (bool, string) {
		pvc := getDataClaim(t, ns, "smp")
		if len(pvc.OwnerReferences) != 0 {
			return false, "claim was given an ownerReference"
		}
		if ok, msg := dataClaimBlocked(getGameServer(t, ns, "smp")); !ok {
			return false, "block was lifted: " + msg
		}
		return true, ""
	})

	// Deleting the GameServer leaves the claim behind.
	if err := k8sClient.Delete(context.Background(), gs); err != nil {
		t.Fatalf("delete gameserver: %v", err)
	}
	eventually(t, func() (bool, string) {
		err := k8sClient.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: "smp"}, &gameplanev1alpha1.GameServer{})
		return err != nil, "gameserver still present"
	})
	if pvc := getDataClaim(t, ns, "smp"); len(pvc.OwnerReferences) != 0 || !pvc.DeletionTimestamp.IsZero() {
		t.Errorf("claim must survive untouched, got owners=%v deletionTimestamp=%v", pvc.OwnerReferences, pvc.DeletionTimestamp)
	}
}

// TestGameServer_DataClaimReattachedByAnnotation proves a claim carrying
// gameplane.local/reattach-to=<this server> is adopted on purpose: the
// GameServer becomes its controller, the blocked condition clears, and a
// DataClaimReattached event is recorded.
func TestGameServer_DataClaimReattachedByAnnotation(t *testing.T) {
	ns := newNamespace(t)
	rec := events.NewFakeRecorder(64)
	startMgr(t, ns, withGameServerReconcilerEvents(t, ns, rec))
	seedRetainedDataClaim(t, ns, "smp", map[string]string{dataClaimReattachAnnotation: "smp"})
	createDataClaimServer(t, ns, "smp")

	eventually(t, func() (bool, string) {
		pvc := getDataClaim(t, ns, "smp")
		got := getGameServer(t, ns, "smp")
		if !metav1.IsControlledBy(pvc, got) {
			return false, "claim not yet controlled by the gameserver"
		}
		return true, ""
	})
	waitEventPrefix(t, rec, "Normal DataClaimReattached")
	if ok, _ := dataClaimBlocked(getGameServer(t, ns, "smp")); ok {
		t.Error("adopted claim must not leave the server blocked")
	}
}

// TestGameServer_DataClaimAnnotationOnLaterPassAdopts proves the block is not
// terminal: annotating a refused claim lets the next requeue adopt it.
func TestGameServer_DataClaimAnnotationOnLaterPassAdopts(t *testing.T) {
	ns := newNamespace(t)
	startMgr(t, ns, withGameServerReconciler(t, ns))
	seedRetainedDataClaim(t, ns, "smp", nil)
	createDataClaimServer(t, ns, "smp")
	eventually(t, func() (bool, string) { return dataClaimBlocked(getGameServer(t, ns, "smp")) })

	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		pvc := getDataClaim(t, ns, "smp")
		if pvc.Annotations == nil {
			pvc.Annotations = map[string]string{}
		}
		pvc.Annotations[dataClaimReattachAnnotation] = "smp"
		return k8sClient.Update(context.Background(), pvc)
	})
	if err != nil {
		t.Fatalf("annotate claim: %v", err)
	}
	eventuallyWith(t, 30*time.Second, func() (bool, string) {
		return metav1.IsControlledBy(getDataClaim(t, ns, "smp"), getGameServer(t, ns, "smp")), "claim not adopted after annotation"
	})
}

// TestGameServer_DataClaimAnnotationForOtherServerRefused proves a claim whose
// reattach-to value names a different server is not adopted by this one and
// the message names both servers.
func TestGameServer_DataClaimAnnotationForOtherServerRefused(t *testing.T) {
	ns := newNamespace(t)
	startMgr(t, ns, withGameServerReconciler(t, ns))
	seedRetainedDataClaim(t, ns, "smp", map[string]string{dataClaimReattachAnnotation: "other"})
	createDataClaimServer(t, ns, "smp")

	eventually(t, func() (bool, string) { return dataClaimBlocked(getGameServer(t, ns, "smp")) })
	consistently(t, 3*time.Second, func() (bool, string) {
		if pvc := getDataClaim(t, ns, "smp"); len(pvc.OwnerReferences) != 0 {
			return false, "claim marked for another server was adopted"
		}
		return true, ""
	})
	c := meta.FindStatusCondition(getGameServer(t, ns, "smp").Status.Conditions, "Ready")
	if c == nil || !strings.Contains(c.Message, `"other"`) || !strings.Contains(c.Message, `"smp"`) {
		t.Errorf("message should name both servers, got %+v", c)
	}
}
