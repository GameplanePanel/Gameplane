package controller

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func TestArchiveWorkersRefuseAndPreserveUnrelatedResources(t *testing.T) {
	ctx := t.Context()
	for _, kind := range []string{"Restore", "BackupExport"} {
		for _, state := range []string{"owned", "orphan", "predecessor", "shared"} {
			t.Run(kind+"/"+state, func(t *testing.T) {
				var parent client.Object = exportTestExport(nil)
				name := parent.GetName()
				if kind == "Restore" {
					rs := lifecycleRestore("restore", "restore-uid")
					parent = rs
					name = uploadObjectName(rs, uploadReceiverSuffix)
				}
				meta := metav1.ObjectMeta{Name: name, Namespace: parent.GetNamespace(), UID: "worker", OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(parent, gp.GroupVersion.WithKind(kind))}}
				switch state {
				case "orphan":
					meta.OwnerReferences = nil
				case "predecessor":
					meta.OwnerReferences[0].UID = "old"
				case "shared":
					meta.OwnerReferences = append(meta.OwnerReferences, metav1.OwnerReference{UID: "other"})
				}
				pod := &corev1.Pod{ObjectMeta: meta}
				sec := &corev1.Secret{ObjectMeta: *meta.DeepCopy()}
				sec.UID = "tls"
				c := exportTestClient(t, parent, pod, sec)
				key := client.ObjectKeyFromObject(pod)
				requested := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: key.Namespace}}
				var workerErr, tlsErr, deleteErr error
				switch obj := parent.(type) {
				case *gp.Restore:
					r := &RestoreReconciler{Client: c}
					workerErr = r.ensureUploadObject(ctx, obj, requested)
					tlsErr = r.ensureUploadTLS(ctx, obj, name)
					deleteErr = r.deleteReceiverObjects(ctx, obj)
				case *gp.BackupExport:
					r := &BackupExportReconciler{Client: c}
					workerErr = r.ensureOwned(ctx, obj, requested)
					tlsErr = r.ensureExportTLS(ctx, obj, 0)
					deleteErr = r.deleteExportWorker(ctx, obj)
				}
				owned := state == "owned"
				if (workerErr == nil) != owned || (tlsErr == nil) != owned || deleteErr != nil {
					t.Fatalf("worker=%v TLS=%v cleanup=%v", workerErr, tlsErr, deleteErr)
				}
				err := c.Get(ctx, key, &corev1.Pod{})
				if (owned && !apierrors.IsNotFound(err)) || (!owned && err != nil) {
					t.Fatalf("unexpected worker cleanup: %v", err)
				}
				if !owned {
					if err := c.Get(ctx, key, &corev1.Secret{}); err != nil {
						t.Fatalf("removed unrelated certificate: %v", err)
					}
				}
			})
		}
	}
}
