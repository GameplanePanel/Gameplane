package controller

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	snapshotv1 "github.com/kubernetes-csi/external-snapshotter/client/v8/apis/volumesnapshot/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	v1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

type orphanBackupAgent struct {
	*guardQuiescer
	pausedPod string
}

func (a *orphanBackupAgent) QuiescePod(ctx context.Context, namespace, server, podUID string) error {
	if err := a.guardQuiescer.QuiescePod(ctx, namespace, server, podUID); err != nil {
		return err
	}
	a.pausedPod = podUID
	return nil
}

func (a *orphanBackupAgent) UnquiescePod(ctx context.Context, namespace, server, podUID string) error {
	if err := a.guardQuiescer.UnquiescePod(ctx, namespace, server, podUID); err != nil {
		return err
	}
	if podUID != a.pausedPod {
		return errors.New("save-on reached a different pod")
	}
	a.pausedPod = ""
	return nil
}

func TestGameServerResumesAbandonedBackupWhenAgentReturns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := guardBackup("capture")
		b.Spec.Strategy = "volume-snapshot"
		r, base := guardFixture(t, b)
		agent := &orphanBackupAgent{guardQuiescer: base}
		r.AgentClient = agent
		guardPass(t, r, b.Name)
		if agent.pausedPod != "game-pod-uid" {
			t.Fatalf("capture left original pod %q paused", agent.pausedPod)
		}
		agent.unquiesceErr = errors.New("agent disconnected")
		var snapshot snapshotv1.VolumeSnapshot
		if err := r.Get(t.Context(), client.ObjectKeyFromObject(b), &snapshot); err != nil {
			t.Fatal(err)
		}
		snapshot.Status = &snapshotv1.VolumeSnapshotStatus{ReadyToUse: ptrTo(true)}
		if err := r.Status().Update(t.Context(), &snapshot); err != nil {
			t.Fatal(err)
		}
		guardPass(t, r, b.Name)
		b = guardGetBackup(t, r, b.Name)
		if err := r.Delete(t.Context(), b); err != nil {
			t.Fatal(err)
		}
		guardPass(t, r, b.Name)
		if b = guardGetBackup(t, r, b.Name); b.Annotations[annoUnquiesceRetryFirstFailedAt] == "" {
			t.Fatal("deletion did not start its bounded save-on retry")
		}
		time.Sleep(maxUnquiesceFinalizeRetry + time.Second)
		guardPass(t, r, b.Name)
		if err := r.Get(t.Context(), client.ObjectKeyFromObject(b), b); !apierrors.IsNotFound(err) {
			t.Fatalf("bounded deletion did not finish: %v", err)
		}

		gs := readOrphanGameServer(t, r)
		op, held, err := lifecycleOwner(gs)
		if err != nil || !held || op.StoppedBackup != nil || !op.NeedsUnquiesce || op.QuiescePodUID != "game-pod-uid" || op.QuiesceContainerID != backupRunningGameStatus().ContainerID {
			t.Fatalf("finalization lost original process identity: %+v %v", op, err)
		}
		gs.Spec.Suspend = true // The user changed power intent after capture.
		if err := r.Update(t.Context(), gs); err != nil {
			t.Fatal(err)
		}
		for range 3 {
			retryOrphanGameServer(t, r)
		}
		gs = readOrphanGameServer(t, r)
		if !meta.IsStatusConditionTrue(gs.Status.Conditions, "RecoveryIntervention") || gs.Annotations[lifecycleOperationAnnotation] == "" || agent.pausedPod == "" {
			t.Fatalf("agent outage lost the recovery obligation: %+v", gs)
		}
		assertOrphanBackupFence(t, r, true)

		agent.unquiesceErr = nil
		before := agent.unquiesced
		finishOrphanGameServer(t, r)
		if agent.unquiesced != before+1 || agent.pausedPod != "" || !readOrphanGameServer(t, r).Spec.Suspend {
			t.Fatalf("restart did not restore autosave and preserve user power intent: calls=%d paused=%q", agent.unquiesced-before, agent.pausedPod)
		}
	})
}

func TestGameServerDrainsOrphanWorkersBeforeResolvingGameIdentity(t *testing.T) {
	for _, state := range []string{"pod-absent", "container-replaced", "identity-unavailable", "historical-owner"} {
		t.Run(state, func(t *testing.T) {
			b := guardBackup("copy")
			r, agent := guardFixtureWorkers(t, false, b)
			budgetPass(t, r, b.Name)
			worker := budgetReadyWorker(t, r, b.Name, "copy-worker")
			budgetPass(t, r, b.Name)
			gateKey := client.ObjectKey{Namespace: b.Namespace, Name: backupStartConfigMapName(b)}
			var gate corev1.ConfigMap
			if err := r.Get(t.Context(), gateKey, &gate); err != nil || gate.Data[backupStartTokenKey] == "" || agent.quiesced != 1 {
				t.Fatalf("fixture did not admit a quiesced worker: gate=%v error=%v", gate.Data, err)
			}
			forceDeleteGuardBackup(t, r, b.Name)
			// A same-name replacement must not block cleanup by UID. Give the
			// competing successor a distinct Job name so it reaches admission.
			newBackup := guardBackup(b.Name)
			if state == "historical-owner" {
				newBackup = guardBackup("successor")
			}
			newBackup.UID = "new-backup-uid"
			if err := r.Create(t.Context(), newBackup); err != nil {
				t.Fatal(err)
			}
			if state == "historical-owner" {
				gs := readOrphanGameServer(t, r)
				op, held, err := lifecycleOwner(gs)
				if err != nil || !held || op.QuiescePodUID != "game-pod-uid" || op.QuiesceRestartCount == nil {
					t.Fatalf("missing fixture process identity: %+v %v", op, err)
				}
				// Model an older operator that retained the pod UID and restart
				// count but did not persist the paused game container ID.
				op.QuiesceContainerID = ""
				gs.Annotations[lifecycleOperationAnnotation] = lifecycleOperationJSON(op)
				if err := r.Update(t.Context(), gs); err != nil {
					t.Fatal(err)
				}
				guardPass(t, r, newBackup.Name)
				if gs := readOrphanGameServer(t, r); gs.Annotations[backupGuardAnnotation] != backupIdentityJSON(b.Name, b.UID) || agent.unquiesced != 0 {
					t.Fatalf("successor took over an unidentified process: owner=%v agent=%+v", gs.Annotations, agent)
				}
			}
			for range 3 {
				retryOrphanGameServer(t, r)
			}
			if err := r.Get(t.Context(), gateKey, &gate); err != nil || gate.Data[backupStartTokenKey] != "" || agent.unquiesced != 0 {
				t.Fatalf("live orphan worker retained authorization or saving resumed before drain: gate=%v agent=%+v error=%v", gate.Data, agent, err)
			}
			assertOrphanBackupFence(t, r, true)
			if err := r.Delete(t.Context(), worker); err != nil {
				t.Fatal(err)
			}
			switch state {
			case "pod-absent":
				if err := r.Delete(t.Context(), &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: b.Namespace, Name: "server-0"}}); err != nil {
					t.Fatal(err)
				}
			case "identity-unavailable", "historical-owner":
				if state == "identity-unavailable" {
					changeBackupGamePod(t, r, backupGameChanges()["missing-status"])
				}
				for range 3 {
					retryOrphanGameServer(t, r)
				}
				gs := readOrphanGameServer(t, r)
				if !meta.IsStatusConditionTrue(gs.Status.Conditions, "RecoveryIntervention") || gs.Annotations[lifecycleOperationAnnotation] == "" || agent.unquiesced != 0 {
					t.Fatalf("missing identity lost protection or sent save-on: server=%+v agent=%+v", gs, agent)
				}
				assertOrphanBackupFence(t, r, true)
				changeBackupGamePod(t, r, func(p *corev1.Pod) {
					replacement := backupRunningGameStatus()
					replacement.ContainerID = "containerd://restarted-game"
					replacement.RestartCount++
					p.Status.ContainerStatuses = []corev1.ContainerStatus{replacement}
				})
			case "container-replaced":
				changeBackupGamePod(t, r, backupGameChanges()["container-id"])
			}
			finishOrphanGameServer(t, r)
			if agent.unquiesced != 0 {
				t.Fatal("orphan cleanup sent save-on after the original process exited")
			}
			if err := r.Get(t.Context(), client.ObjectKeyFromObject(newBackup), newBackup); err != nil || newBackup.UID != "new-backup-uid" || newBackup.GetDeletionTimestamp() != nil {
				t.Fatalf("cleanup altered the unrelated Backup: %+v %v", newBackup, err)
			}
		})
	}
}

func TestGameServerOrphanRecoveryExcludesSuccessorBackup(t *testing.T) {
	b := guardBackup("first")
	r, agent := guardFixture(t, b)
	guardPass(t, r, b.Name)
	forceDeleteGuardBackup(t, r, b.Name)
	agent.unquiesceErr = errors.New("agent disconnected")
	for range 3 {
		retryOrphanGameServer(t, r)
	}
	next := guardBackup("second")
	if err := r.Create(t.Context(), next); err != nil {
		t.Fatal(err)
	}
	guardPass(t, r, next.Name)
	gs := readOrphanGameServer(t, r)
	if gs.Annotations[backupGuardAnnotation] != backupIdentityJSON(b.Name, b.UID) || agent.quiesced != 1 || guardGetBackup(t, r, next.Name).Annotations[backupAuthorizedWorkerAnnotation] != "" {
		t.Fatalf("successor acquired copy authority during autonomous recovery: owner=%v agent=%+v", gs.Annotations, agent)
	}
	before := agent.unquiesced
	agent.unquiesceErr = nil
	finishOrphanGameServer(t, r)
	guardPass(t, r, next.Name)
	if got := guardGetBackup(t, r, next.Name); got.Annotations[backupAuthorizedWorkerAnnotation] == "" || agent.unquiesced != before+1 || agent.quiesced != 2 {
		t.Fatalf("successor never acquired a fresh pause after recovery: next=%v agent=%+v", got.Annotations, agent)
	}
	if _, err := reconcileOrphanGameServer(t, r); err != nil {
		t.Fatal(err)
	}
	if gs := readOrphanGameServer(t, r); gs.Annotations[backupGuardAnnotation] != backupIdentityJSON(next.Name, next.UID) || agent.unquiesced != before+1 {
		t.Fatalf("GameServer resumed a live successor: owner=%v agent=%+v", gs.Annotations, agent)
	}
}

func TestGameServerLosingOrphanRecoveryRaceLeavesSuccessorPaused(t *testing.T) {
	old, next := guardBackup("first"), guardBackup("second")
	r, agent := guardFixture(t, old, next)
	guardPass(t, r, old.Name)
	forceDeleteGuardBackup(t, r, old.Name)
	acquired := false
	reader := interceptor.NewClient(r.Client.(client.WithWatch), interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
		err := c.Get(ctx, key, obj, opts...)
		if _, backup := obj.(*v1.Backup); backup && key == client.ObjectKeyFromObject(old) && apierrors.IsNotFound(err) && !acquired {
			// The GameServer already read the old owner. Let the successor
			// finish predecessor cleanup and issue its own save-off before the
			// GameServer receives the result of its orphan check.
			guardPassContext(ctx, t, r, next.Name)
			if err := r.Get(ctx, client.ObjectKeyFromObject(next), next); err != nil {
				t.Fatal(err)
			}
			if next.Annotations[backupAuthorizedWorkerAnnotation] == "" {
				t.Fatal("successor never reached copy authorization in the race")
			}
			acquired = true
		}
		return err
	}})
	gr := &GameServerReconciler{Client: r.Client, APIReader: reader, Scheme: r.Scheme, OperationQuiescer: agent}
	if _, err := gr.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKey{Namespace: "ns", Name: "server"}}); err != nil && !apierrors.IsConflict(err) {
		t.Fatal(err)
	}
	gs := readOrphanGameServer(t, r)
	if !acquired || agent.unquiesced != 1 || agent.quiesced != 2 || gs.Annotations[backupGuardAnnotation] != backupIdentityJSON(next.Name, next.UID) {
		t.Fatalf("stale GameServer recovery interfered with the successor: acquired=%t owner=%v agent=%+v", acquired, gs.Annotations, agent)
	}
	assertOrphanBackupFence(t, r, true)
}

func readOrphanGameServer(t *testing.T, r *BackupReconciler) *v1.GameServer {
	t.Helper()
	var gs v1.GameServer
	if err := r.Get(t.Context(), client.ObjectKey{Namespace: "ns", Name: "server"}, &gs); err != nil {
		t.Fatal(err)
	}
	return &gs
}

func reconcileOrphanGameServer(t *testing.T, r *BackupReconciler) (ctrl.Result, error) {
	t.Helper()
	// Every pass starts a new reconciler. Only Kubernetes state and the
	// original game process survive the operator restart.
	gr := &GameServerReconciler{Client: r.Client, APIReader: r.Client, Scheme: r.Scheme, OperationQuiescer: r.AgentClient}
	return gr.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKey{Namespace: "ns", Name: "server"}})
}

func retryOrphanGameServer(t *testing.T, r *BackupReconciler) {
	t.Helper()
	result, err := reconcileOrphanGameServer(t, r)
	if err == nil && result.RequeueAfter <= 0 {
		t.Fatal("orphan cleanup paused without scheduling another attempt")
	}
}

func assertOrphanBackupFence(t *testing.T, r *BackupReconciler, held bool) {
	t.Helper()
	var ss appsv1.StatefulSet
	if err := r.Get(t.Context(), client.ObjectKey{Namespace: "ns", Name: "server"}, &ss); err != nil {
		t.Fatal(err)
	}
	if (ss.Annotations[lifecycleOperationAnnotation] != "") != held {
		t.Fatalf("want workload fence held=%t, got %q", held, ss.Annotations[lifecycleOperationAnnotation])
	}
}

func finishOrphanGameServer(t *testing.T, r *BackupReconciler) {
	t.Helper()
	for range 5 {
		if _, err := reconcileOrphanGameServer(t, r); err != nil {
			t.Fatal(err)
		}
		gs := readOrphanGameServer(t, r)
		if gs.Annotations[lifecycleOperationAnnotation] == "" && gs.Annotations[backupGuardAnnotation] == "" && !meta.IsStatusConditionTrue(gs.Status.Conditions, "RecoveryIntervention") {
			assertOrphanBackupFence(t, r, false)
			return
		}
	}
	t.Fatalf("orphan recovery did not release lifecycle ownership: %+v", readOrphanGameServer(t, r))
}
