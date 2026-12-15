package controller

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// Panel inputs may use a non-controller owner. The operator's own records
// require the controller flag too. Cluster-wide Modules own namespaced proofs.
func hasSoleOwner(o, owner metav1.Object, kind string) bool {
	refs := o.GetOwnerReferences()
	return owner.GetName() != "" && owner.GetUID() != "" && len(refs) == 1 &&
		(owner.GetNamespace() == "" || o.GetNamespace() == owner.GetNamespace()) &&
		refs[0].APIVersion == gp.GroupVersion.String() && refs[0].Kind == kind &&
		refs[0].Name == owner.GetName() && refs[0].UID == owner.GetUID()
}

func hasSoleController(o, owner metav1.Object, kind string) bool {
	return hasSoleOwner(o, owner, kind) && metav1.IsControlledBy(o, owner)
}

func immutableRecord(cm *corev1.ConfigMap, owner metav1.Object, kind string) bool {
	return cm.DeletionTimestamp == nil && cm.Immutable != nil && *cm.Immutable &&
		hasSoleController(cm, owner, kind)
}
