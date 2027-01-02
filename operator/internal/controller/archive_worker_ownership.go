package controller

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

// Receivers, their staging volumes, and export workers use predictable
// names. A name collision is never proof of the current operation.
func archiveChildReady(obj, parent client.Object, kind string) error {
	if obj.GetDeletionTimestamp() != nil || obj.GetUID() == "" || obj.GetResourceVersion() == "" || !hasSoleController(obj, parent, kind) {
		return fmt.Errorf("%T %s is not a live child of %s %s", obj, client.ObjectKeyFromObject(obj), kind, parent.GetName())
	}
	return nil
}

func ensureArchiveChild(ctx context.Context, c client.Client, reader client.Reader, parent client.Object, kind string, obj client.Object) error {
	key := client.ObjectKeyFromObject(obj)
	if parent.GetUID() == "" || parent.GetNamespace() != key.Namespace || parent.GetDeletionTimestamp() != nil {
		return fmt.Errorf("no live %s identity for %T %s", kind, obj, key)
	}
	existing, ok := obj.DeepCopyObject().(client.Object)
	if !ok {
		return fmt.Errorf("copy of %T is not a client.Object", obj)
	}
	err := reader.Get(ctx, key, existing)
	if err == nil {
		return archiveChildReady(existing, parent, kind)
	}
	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("get %T %s: %w", obj, key, err)
	}
	if err := controllerutil.SetControllerReference(parent, obj, c.Scheme()); err != nil {
		return fmt.Errorf("set owner of %T %s: %w", obj, key, err)
	}
	// An AlreadyExists race must return to the live ownership check.
	if err := c.Create(ctx, obj); err != nil {
		return fmt.Errorf("create %T %s: %w", obj, key, err)
	}
	return nil
}

func deleteArchiveChild(ctx context.Context, c client.Client, reader client.Reader, parent client.Object, kind string, obj client.Object) error {
	key := client.ObjectKeyFromObject(obj)
	if err := reader.Get(ctx, key, obj); err != nil {
		return client.IgnoreNotFound(err)
	}
	if !hasSoleController(obj, parent, kind) || obj.GetDeletionTimestamp() != nil {
		return nil
	}
	uid, rv := obj.GetUID(), obj.GetResourceVersion()
	if uid == "" || rv == "" {
		return fmt.Errorf("cannot verify %T %s identity for deletion", obj, key)
	}
	return client.IgnoreNotFound(c.Delete(ctx, obj, client.Preconditions{UID: &uid, ResourceVersion: &rv}))
}

// archiveChildNotReadyReason is archiveChildReady as a failure reason: empty
// when obj is ready for use by parent.
func archiveChildNotReadyReason(obj, parent client.Object, kind string) string {
	if err := archiveChildReady(obj, parent, kind); err != nil {
		return err.Error()
	}
	return ""
}
