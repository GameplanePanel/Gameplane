package controller

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

type serverRBAC struct {
	account, role, binding string
	resource               string
	verbs                  []string
}

// Kubernetes binds Roles and ServiceAccounts by name. Check all three
// objects before creating any grant so a foreign binding cannot inherit a
// newly created Role. Each write uses Create or the observed resourceVersion.
func (r *GameServerReconciler) reconcileServerRBAC(ctx context.Context, gs *gp.GameServer, grant serverRBAC, needed bool) error {
	meta := func(name string) metav1.ObjectMeta { return metav1.ObjectMeta{Name: name, Namespace: gs.Namespace} }
	account := &corev1.ServiceAccount{ObjectMeta: meta(grant.account)}
	role := &rbacv1.Role{ObjectMeta: meta(grant.role)}
	binding := &rbacv1.RoleBinding{ObjectMeta: meta(grant.binding)}
	if !needed {
		for _, obj := range []client.Object{binding, role, account} {
			if err := r.deleteIfControlledBy(ctx, gs, obj); err != nil {
				return fmt.Errorf("remove %T %s: %w", obj, client.ObjectKeyFromObject(obj), err)
			}
		}
		return nil
	}
	if gs.UID == "" || gs.DeletionTimestamp != nil {
		return fmt.Errorf("cannot grant permissions without a live GameServer identity")
	}
	objects := []client.Object{account, role, binding}
	original := make([]runtime.Object, len(objects))
	for i, obj := range objects {
		key := client.ObjectKeyFromObject(obj)
		err := r.Get(ctx, key, obj)
		if err == nil {
			if !ownedServerInput(obj, gs) || !metav1.IsControlledBy(obj, gs) || obj.GetResourceVersion() == "" {
				return fmt.Errorf("%T %s is not exclusively controlled by the current GameServer", obj, key)
			}
			original[i] = obj.DeepCopyObject()
		} else if !apierrors.IsNotFound(err) {
			return fmt.Errorf("read %T %s: %w", obj, key, err)
		}
		if err := controllerutil.SetControllerReference(gs, obj, r.Scheme); err != nil {
			return fmt.Errorf("set %T %s owner: %w", obj, key, err)
		}
	}
	role.Rules = []rbacv1.PolicyRule{{
		APIGroups: []string{gp.GroupVersion.Group}, Resources: []string{grant.resource}, ResourceNames: []string{gs.Name}, Verbs: grant.verbs,
	}}
	ref := rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: role.Name}
	if binding.ResourceVersion != "" && binding.RoleRef != ref {
		return fmt.Errorf("unexpected role reference on %s", client.ObjectKeyFromObject(binding))
	}
	binding.RoleRef = ref
	binding.Subjects = []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Name: account.Name, Namespace: gs.Namespace}}
	for i, obj := range objects {
		var err error
		if original[i] == nil {
			err = r.Create(ctx, obj)
		} else if !equality.Semantic.DeepEqual(original[i], obj) {
			err = r.Update(ctx, obj)
		}
		if err != nil {
			return fmt.Errorf("reconcile %T %s: %w", obj, client.ObjectKeyFromObject(obj), err)
		}
	}
	return nil
}
