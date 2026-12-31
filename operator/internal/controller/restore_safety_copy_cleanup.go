package controller

import (
	"context"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/recorder"
)

// SafetyCopyCleanupReconciler deletes a staging claim kept with a server's old
// data after a failed roll-back (spec 048) once its keep-until time passed. A
// claim without that annotation is kept until an admin deletes it. Only a
// claim named like the staging claim of the Restore it names is deleted, so a
// label on any other claim deletes nothing.
type SafetyCopyCleanupReconciler struct {
	client.Client
	APIReader client.Reader
	// EventRecorder reports the deletion on the claim; nil records nothing.
	EventRecorder recorder.EventRecorder
}

func (r *SafetyCopyCleanupReconciler) reader() client.Reader {
	if r.APIReader != nil {
		return r.APIReader
	}
	return r.Client
}

// PVC deletes are granted by the namespace Roles (role_namespace.yaml and the
// chart), like the staging claims the RestoreReconciler deletes.
// +kubebuilder:rbac:groups=core,resources=persistentvolumeclaims,verbs=get;list;watch

func (r *SafetyCopyCleanupReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var pvc corev1.PersistentVolumeClaim
	if err := r.reader().Get(ctx, req.NamespacedName, &pvc); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !keptSafetyCopyClaim(&pvc) || !pvc.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}
	until := keptUntil(&pvc)
	if until == nil {
		return ctrl.Result{}, nil // kept for good
	}
	if wait := time.Until(until.Time); wait > 0 {
		return ctrl.Result{RequeueAfter: wait}, nil
	}
	if err := r.Delete(ctx, &pvc, client.Preconditions{UID: &pvc.UID, ResourceVersion: &pvc.ResourceVersion}); err != nil && !apierrors.IsNotFound(err) {
		return ctrl.Result{}, fmt.Errorf("delete kept staging claim %s: %w", pvc.Name, err)
	}
	if r.EventRecorder != nil {
		r.EventRecorder.Eventf(&pvc, nil, corev1.EventTypeNormal, "SafetyCopyRemoved", "SafetyCopyRemoved", "%s",
			"the old data kept after a failed restore reached the end of its keep window and is deleted")
	}
	return ctrl.Result{}, nil
}

// keptSafetyCopyClaim reports whether pvc is a staging claim the
// RestoreReconciler kept: labelled, owned by nothing, and named after the
// Restore its annotations name.
func keptSafetyCopyClaim(pvc *corev1.PersistentVolumeClaim) bool {
	restore := pvc.Annotations[recoveryPointRestoreNameAnnotation]
	return pvc.Labels[safetyCopyKeptLabel] == "true" &&
		len(pvc.OwnerReferences) == 0 &&
		restore != "" && pvc.Annotations[recoveryPointRestoreUIDAnnotation] != "" &&
		pvc.Name == truncateDNS(restore+uploadStagingSuffix, 63)
}

func (r *SafetyCopyCleanupReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.APIReader == nil {
		r.APIReader = mgr.GetAPIReader()
	}
	return ctrl.NewControllerManagedBy(mgr).
		Named("safetycopycleanup").
		For(&corev1.PersistentVolumeClaim{}, builder.WithPredicates(predicate.NewPredicateFuncs(func(o client.Object) bool {
			return o.GetLabels()[safetyCopyKeptLabel] == "true"
		}))).
		Complete(r)
}
