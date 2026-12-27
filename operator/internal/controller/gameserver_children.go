package controller

import (
	"context"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// reconcileServerChild only assigns ownership on create. SetControllerReference
// alone can claim an orphan or silently replace a predecessor's UID. Check the
// object read by CreateOrUpdate before even a stop-only or baseline mutation.
// The data claim's explicit reattachment goes through dataClaimAdoption.
func (r *GameServerReconciler) reconcileServerChild(ctx context.Context, gs *gp.GameServer, child client.Object, mutate func() error) error {
	key := client.ObjectKeyFromObject(child)
	if gs.UID == "" || gs.Name == "" || gs.Namespace == "" || gs.DeletionTimestamp != nil || key.Namespace != gs.Namespace || key.Name == "" {
		return fmt.Errorf("cannot manage %T %s without a live GameServer identity", child, key)
	}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, child, func() error {
		if client.ObjectKeyFromObject(child) != key || child.GetDeletionTimestamp() != nil {
			return fmt.Errorf("%T %s changed identity or is being deleted", child, key)
		}
		if !newOrControlledBy(child, gs, "GameServer") {
			return fmt.Errorf("%T %s is not exclusively controlled by the current GameServer", child, key)
		}
		if child.GetResourceVersion() == "" {
			if err := controllerutil.SetControllerReference(gs, child, r.Scheme); err != nil {
				return fmt.Errorf("set controller of %T %s: %w", child, key, err)
			}
		}
		return mutate()
	})
	return err
}

func currentServerWorkload(ss *appsv1.StatefulSet, gs *gp.GameServer) bool {
	return ss.Name == gs.Name && ownedServerInput(ss, gs) && metav1.IsControlledBy(ss, gs)
}

// Pod and ReplicaSet controllers belong to apps/v1, unlike the GameServer
// owner above. An additional owner would outlive the expected controller.
func soleWorkloadController(child, parent metav1.Object, kind string) bool {
	return soleController(child, parent, appsv1.SchemeGroupVersion.WithKind(kind))
}
