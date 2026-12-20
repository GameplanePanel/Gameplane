package controller

import (
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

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
	return soleController(o, owner, gp.GroupVersion.WithKind(kind))
}

func soleController(child, parent metav1.Object, gvk schema.GroupVersionKind) bool {
	ref := metav1.GetControllerOf(child)
	return ref != nil && len(child.GetOwnerReferences()) == 1 && parent.GetUID() != "" && parent.GetName() != "" &&
		ref.APIVersion == gvk.GroupVersion().String() && ref.Kind == gvk.Kind &&
		ref.Name == parent.GetName() && ref.UID == parent.GetUID() &&
		(parent.GetNamespace() == "" || child.GetNamespace() == parent.GetNamespace())
}

func soleJobController(pod *corev1.Pod, job *batchv1.Job) bool {
	return soleController(pod, job, batchv1.SchemeGroupVersion.WithKind("Job"))
}

// A CreateOrUpdate callback sees a bare object on create and the API
// response on update. Never take over an orphan, including one without
// a creation timestamp, or attach a controller during deletion.
func newOrControlledBy(child, owner metav1.Object, kind string) bool {
	if owner.GetUID() == "" || owner.GetName() == "" || child.GetDeletionTimestamp() != nil ||
		owner.GetNamespace() != "" && owner.GetNamespace() != child.GetNamespace() {
		return false
	}
	if child.GetResourceVersion() == "" {
		return child.GetUID() == "" && len(child.GetOwnerReferences()) == 0 && child.GetCreationTimestamp().Time.IsZero()
	}
	return hasSoleController(child, owner, kind)
}

func immutableRecord(cm *corev1.ConfigMap, owner metav1.Object, kind string) bool {
	return cm.DeletionTimestamp == nil && cm.Immutable != nil && *cm.Immutable &&
		hasSoleController(cm, owner, kind)
}
