package controller

import (
	"context"
	"errors"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func TestLegacyQuiesceRecoveryRequiresProcessExitProof(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"orphan", "lifecycle", "compatibility", "backup-cleanup"} {
		for _, state := range []string{"running-replacement", "unready", "terminating", "read-error", "absent", "failed", "succeeded"} {
			t.Run(path+"/"+state, func(t *testing.T) {
				b := guardBackup("next")
				r, q := guardFixture(t, b)
				var gs gameplanev1alpha1.GameServer
				if err := r.Get(t.Context(), client.ObjectKey{Namespace: "ns", Name: "server"}, &gs); err != nil {
					t.Fatal(err)
				}
				if path == "orphan" || path == "lifecycle" {
					gs.Annotations = map[string]string{backupGuardAnnotation: backupIdentityJSON("deleted", "deleted-uid")}
					if path == "lifecycle" {
						// A previous controller may already have admitted a successor
						// and recorded the unidentified process as its predecessor.
						old, _, err := lifecycleOwner(&gs)
						if err != nil {
							t.Fatal(err)
						}
						op := lifecycleOperation{lifecycleIdentity: backupLifecycleIdentity(&gs, b, false), Recovery: []lifecycleIdentity{old.lifecycleIdentity}}
						gs.Annotations[lifecycleOperationAnnotation] = lifecycleOperationJSON(op)
						gs.Annotations[backupGuardAnnotation] = backupIdentityJSON(b.Name, b.UID)
					}
					if err := r.Update(t.Context(), &gs); err != nil {
						t.Fatal(err)
					}
				} else {
					if claimed, err := r.claimBackupTarget(t.Context(), b); err != nil || !claimed {
						t.Fatalf("claim: %t %v", claimed, err)
					}
					if path == "compatibility" {
						b.Annotations[backupRecoveryAnnotation] = backupIdentityJSON("deleted", "deleted-uid")
					} else {
						b.Annotations[annoQuiesceAttempted] = "true"
					}
					if err := r.Update(t.Context(), b); err != nil {
						t.Fatal(err)
					}
				}
				readErr := errors.New("pod observation unavailable")
				r.APIReader = interceptor.NewClient(r.Client.(client.WithWatch), interceptor.Funcs{
					Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
						pod, isPod := obj.(*corev1.Pod)
						if isPod && key.Name == "server-0" {
							switch state {
							case "absent":
								return apierrors.NewNotFound(corev1.Resource("pods"), key.Name)
							case "read-error":
								return readErr
							}
						}
						if err := c.Get(ctx, key, obj, opts...); err != nil {
							return err
						}
						if !isPod || key.Name != "server-0" {
							return nil
						}
						pod.UID = "replacement-with-unknown-predecessor"
						switch state {
						case "unready":
							pod.Status.Phase = corev1.PodPending
						case "terminating":
							now := metav1.Now()
							pod.DeletionTimestamp = &now
							pod.Status.Phase = corev1.PodFailed
						case "failed":
							pod.Status.Phase = corev1.PodFailed
						case "succeeded":
							pod.Status.Phase = corev1.PodSucceeded
						}
						return nil
					},
				})
				var ready bool
				var err error
				wantReady := state == "absent" || state == "failed" || state == "succeeded"
				switch path {
				case "orphan":
					// Fresh successors must wait for GameServer-owned cleanup of a
					// legacy fence. The GameServer records observation failures in status.
					if claimed, err := r.claimBackupTarget(t.Context(), b); err != nil || claimed {
						t.Fatalf("legacy guard was taken before exit proof: %t %v", claimed, err)
					}
					gr := &GameServerReconciler{Client: r.Client, APIReader: r.APIReader, Scheme: r.Scheme, OperationQuiescer: q}
					for range 3 {
						if err := r.Get(t.Context(), client.ObjectKeyFromObject(&gs), &gs); err != nil {
							t.Fatal(err)
						}
						if _, err := gr.recoverOrphanBackupOwner(t.Context(), &gs); err != nil {
							t.Fatal(err)
						}
					}
					condition := meta.FindStatusCondition(gs.Status.Conditions, "RecoveryIntervention")
					if !wantReady && (condition == nil || condition.Status != metav1.ConditionTrue || gs.Annotations[backupGuardAnnotation] != backupIdentityJSON("deleted", "deleted-uid")) {
						t.Fatalf("ambiguous legacy process lost its guard or diagnosis: %+v", gs)
					}
					if state == "read-error" && !strings.Contains(condition.Message, readErr.Error()) {
						t.Fatalf("pod read failure missing from status: %s", condition.Message)
					}
					ready, err = r.claimBackupTarget(t.Context(), b)
					if err != nil || ready != wantReady || q.quiesced != 0 || q.unquiesced != 0 {
						t.Fatalf("legacy cleanup ready=%t err=%v agent=%+v; want ready=%t", ready, err, q, wantReady)
					}
					return
				case "lifecycle":
					ready, err = r.claimBackupTarget(t.Context(), b)
				case "compatibility":
					ready, err = r.recoverBackupTarget(t.Context(), b)
				case "backup-cleanup":
					err = r.maybeUnquiesce(t.Context(), b)
					ready = err == nil
				}
				if ready != wantReady || (err == nil) != wantReady {
					t.Fatalf("recovery ready=%t err=%v; want ready=%t", ready, err, wantReady)
				}
				if state == "read-error" && !errors.Is(err, readErr) {
					t.Fatalf("pod read error was not preserved: %v", err)
				}
				if q.quiesced != 0 || q.unquiesced != 0 {
					t.Fatalf("legacy recovery called an unbound agent: %+v", q)
				}
				if err := r.Get(t.Context(), client.ObjectKeyFromObject(&gs), &gs); err != nil {
					t.Fatal(err)
				}
				op, held, parseErr := lifecycleOwner(&gs)
				if parseErr != nil || !held || op.UID != b.UID {
					t.Fatalf("lost durable owner: %+v %v", op, parseErr)
				}
				if path == "lifecycle" && (len(op.Recovery) != 0) == wantReady {
					t.Fatalf("recovery lineage changed without exit proof: %+v", op.Recovery)
				}
				stored := guardGetBackup(t, r, b.Name)
				if path == "compatibility" && (stored.Annotations[backupRecoveryAnnotation] == "") != wantReady {
					t.Fatal("legacy recovery marker did not follow exit proof")
				}
				if path == "backup-cleanup" && (stored.Annotations[annoUnquiescedAt] != "") != wantReady {
					t.Fatal("cleanup completion did not follow exit proof")
				}
			})
		}
	}
}
