package controller

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// newVolumeStorageClass returns the StorageClass a server's new PVC is created
// with, or nil for the cluster default. The order is: the GameServer's own
// class, dataClass, the template's class, the install-time default.
//
// dataClass is the class of the server's data PVC. Extra and mod volumes pass
// it, so a volume added later lands next to the data even after a default
// changed. The data PVC itself passes "".
func (r *GameServerReconciler) newVolumeStorageClass(
	gs *gameplanev1alpha1.GameServer, tmpl *gameplanev1alpha1.GameTemplate, dataClass string,
) *string {
	switch {
	case gs.Spec.Storage != nil && gs.Spec.Storage.StorageClassName != nil:
		return gs.Spec.Storage.StorageClassName
	case dataClass != "":
		return ptr.To(dataClass)
	case tmpl.Spec.Storage.StorageClassName != nil:
		return tmpl.Spec.Storage.StorageClassName
	case r.DefaultStorageClassName != "":
		return ptr.To(r.DefaultStorageClassName)
	}
	return nil
}

// dataVolumeStorageClass returns the StorageClass of gs's own data PVC. It is
// empty when the PVC is missing, belongs to something else or has no class.
func dataVolumeStorageClass(
	ctx context.Context, r client.Reader, gs *gameplanev1alpha1.GameServer,
) (string, error) {
	var pvc corev1.PersistentVolumeClaim
	key := types.NamespacedName{Name: gs.Name + "-data", Namespace: gs.Namespace}
	if err := r.Get(ctx, key, &pvc); err != nil {
		if apierrors.IsNotFound(err) {
			return "", nil
		}
		return "", fmt.Errorf("read data PVC %s: %w", key, err)
	}
	if !hasSoleController(&pvc, gs, "GameServer") {
		return "", nil
	}
	return ptr.Deref(pvc.Spec.StorageClassName, ""), nil
}
