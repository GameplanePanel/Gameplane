package handlers

import (
	"context"
	"net/http"
	"reflect"
	"strconv"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

func recoveryOp(method, path string) sa.Operation {
	return sa.Operation{Transport: "HTTP", Name: method + " " + path}
}
func recoveryAllowed(ctx context.Context, b access.Binding, id string, op sa.Operation, job *unstructured.Unstructured) bool {
	return access.RecoveryDecision(ctx, b, id, op, job, true).Status == access.Permitted
}

func projectRecovery(ctx context.Context, rt *access.Runtime, actor int64, cl, ns, kind string, obj *unstructured.Unstructured, op sa.Operation) (*unstructured.Unstructured, bool) {
	return projectRecoveryRow(ctx, rt, actor, cl, ns, kind, obj, op, nil)
}

func projectRecoveryRow(ctx context.Context, rt *access.Runtime, actor int64, cl, ns, kind string, obj *unstructured.Unstructured, op sa.Operation, read *collectionRead) (*unstructured.Unstructured, bool) {
	b, err := rt.ChildBinding(ctx, actor, cl, ns, kind, obj)
	if err != nil && kind == "restores" && op == recoveryOp("GET", "/fleet/restores") {
		snap, ok := rt.FailedRestoreSnapshot(ctx, actor, cl, ns, obj)
		if !ok || !read.record(obj, snap) {
			return nil, false
		}
		// No target, backup name or diagnostic message from an unavailable server.
		history := &unstructured.Unstructured{Object: map[string]any{}}
		history.SetName(obj.GetName())
		history.SetNamespace(ns)
		history.SetUID(obj.GetUID())
		copyProjection(history, obj, []string{"status", "phase"})
		copyProjection(history, obj, []string{"status", "completionTime"})
		return history, true
	}
	if err != nil || !recoveryAllowed(ctx, b, kind+".view", op, nil) || !read.record(obj, b.Snapshot) {
		return nil, false
	}
	out := &unstructured.Unstructured{Object: map[string]any{}}
	out.SetAPIVersion(obj.GetAPIVersion())
	out.SetKind(obj.GetKind())
	out.SetName(obj.GetName())
	out.SetNamespace(ns)
	out.SetUID(obj.GetUID())
	out.SetResourceVersion(obj.GetResourceVersion())
	out.SetGeneration(obj.GetGeneration())
	out.SetCreationTimestamp(obj.GetCreationTimestamp())
	for _, p := range [][]string{{"status", "phase"}, {"spec", "strategy"}} {
		copyProjection(out, obj, p)
	}
	if b.Server.Target.Name == strAt(obj, "spec", "serverRef", "name") {
		copyProjection(out, obj, []string{"spec", "serverRef", "name"})
	}
	out.Object["accessTarget"] = map[string]any{"name": b.Server.Target.Name, "uid": b.Server.Target.UID}
	switch kind {
	case "backups":
		if op == recoveryOp("GET", "/fleet/backups") {
			k, ok := rt.Registry.Get(cl)
			out.Object["canDownload"] = ok && recoveryAllowed(ctx, b, "backups.download", recoveryOp("GET", "/backups/{name}:download"), nil) && downloadableBackup(ctx, k, obj)
		}
		// Expose readiness without disclosing the repository snapshot identifier.
		_ = unstructured.SetNestedField(out.Object, strAt(obj, "status", "snapshotID") != "", "status", "snapshotReady")
		for _, key := range []string{"startTime", "completionTime", "size", "dataSize", "bytesAdded"} {
			copyProjection(out, obj, []string{"status", key})
		}
	case "schedules":
		if serverOwnedSchedule(obj) {
			out.Object["serverManaged"] = true
		}
		if owner := metav1.GetControllerOf(obj); owner != nil && owner.Kind == "GameServer" && string(owner.UID) == b.Server.Target.UID {
			out.SetOwnerReferences([]metav1.OwnerReference{*owner})
		}
		for _, key := range []string{"nextScheduleTime", "lastSuccessfulTime"} {
			copyProjection(out, obj, []string{"status", key})
		}
		for _, key := range []string{"schedule", "suspend", "startingDeadlineSeconds", "powerPolicy", "volumePolicy", "quiesce", "retention", "concurrencyPolicy"} {
			copyProjection(out, obj, []string{"spec", key})
		}
	case "restores":
		for _, p := range [][]string{{"status", "upload", "kind"}, {"status", "upload", "topFolder"}, {"spec", "upload", "confirmed"}, {"spec", "upload", "format"}} {
			copyProjection(out, obj, p)
		}
	}
	return out, true
}

func strAt(obj *unstructured.Unstructured, path ...string) string {
	s, _, _ := unstructured.NestedString(obj.Object, path...)
	return s
}

func stampRecovery(obj *unstructured.Unstructured, key, value string) {
	if value == "" {
		return
	}
	a := obj.GetAnnotations()
	if a == nil {
		a = map[string]string{}
	}
	a[key] = value
	obj.SetAnnotations(a)
}

func approvedRepository(ctx context.Context, k *kube.Client, b access.Binding, obj *unstructured.Unstructured) (string, bool) {
	strategy, _, err := unstructured.NestedString(obj.Object, "spec", "strategy")
	if err != nil {
		return "", false
	}
	if strategy == "volume-snapshot" {
		_, present, err := unstructured.NestedFieldNoCopy(obj.Object, "spec", "repoRef")
		return "", err == nil && !present
	}
	if strategy != "" && strategy != "restic-snapshot" || k.Typed == nil {
		return "", false
	}
	ref := strAt(obj, "spec", "repoRef", "name")
	if ref == "" {
		return "", false
	}
	options, allowed, err := recoveryDestinations(ctx, k, b, ref)
	uid := options[ref]
	if err != nil || uid == "" {
		return "", false
	}
	if ref == allowed || managesRepositories(b.Snapshot) {
		return uid, true
	}
	target := b.Server.Target
	selected, err := selectedUIDs(ctx, access.RuntimeFrom(ctx), auth.UserFromContext(ctx), target.Cluster, target.Namespace, "destinations:use")
	return uid, err == nil && selected[uid]
}

// Authorize a fresh selection or verify the existing admission pin. An edit
// or resume cannot silently retarget a job to a same-named replacement Secret.
func approvedScheduleRepository(ctx context.Context, k *kube.Client, b access.Binding, job *unstructured.Unstructured, previous string, live *unstructured.Unstructured) (string, bool) {
	uid, ok := approvedRepository(ctx, k, b, job)
	if live != nil && previous == strAt(job, "spec", "repoRef", "name") {
		pin, pinned, err := unstructured.NestedString(live.Object, "metadata", "annotations", access.RecoveryDestinationUID)
		if err != nil || pinned && (pin == "" || pin != uid) {
			return "", false
		}
	}
	return uid, ok
}

// preserveScheduleInputs retains hidden values when a caller submits a projected schedule.
func preserveScheduleInputs(obj, live *unstructured.Unstructured) {
	if live == nil {
		return
	}
	key := "repoRef"
	if strAt(obj, "spec", "strategy") == "volume-snapshot" {
		key = "volumeSnapshotClassName"
	}
	if _, found, err := unstructured.NestedFieldNoCopy(obj.Object, "spec", key); err != nil || found {
		return
	}
	if old, found, err := unstructured.NestedFieldCopy(live.Object, "spec", key); err == nil && found {
		_ = unstructured.SetNestedField(obj.Object, old, "spec", key)
	}
}

// The GameServer owns the desired state of an inline policy. Check the
// persisted owner, including legacy schedules without admission annotations.
func serverOwnedSchedule(obj *unstructured.Unstructured) bool {
	for _, owner := range obj.GetOwnerReferences() {
		if owner.Kind == "GameServer" {
			return true
		}
	}
	return false
}

// admitRecovery checks every effect before writing a child and rebuilds its pins from live reads.
func admitRecovery(r *http.Request, k *kube.Client, kind string, obj, live *unstructured.Unstructured, content *registryHandler) bool {
	ctx := r.Context()
	rt := access.RuntimeFrom(ctx)
	if rt == nil || kind == "" {
		return true
	}
	u := auth.UserFromContext(ctx)
	ns, err := scope.Resolve(r)
	if u == nil || err != nil {
		return false
	}
	cl := scope.RequestedCluster(r)
	if r.Method == "PUT" && (live == nil || live.GetDeletionTimestamp() != nil || live.GetUID() == "" || obj.GetResourceVersion() == "" || live.GetResourceVersion() != obj.GetResourceVersion()) {
		return false
	}
	if live != nil {
		if kind == "schedules" {
			if serverOwnedSchedule(live) {
				return false
			}
			preserveScheduleInputs(obj, live)
		}
		if (kind == "restores" || obj.GetUID() != "") && obj.GetUID() != live.GetUID() {
			return false
		}
		obj.SetUID(live.GetUID())
		obj.SetAnnotations(live.GetAnnotations())
		obj.SetLabels(live.GetLabels())
	} else {
		obj.SetAnnotations(nil)
		obj.SetLabels(nil)
	}
	unstructured.RemoveNestedField(obj.Object, "status")
	for _, key := range []string{"accessTarget", "serverManaged", "canDownload"} {
		delete(obj.Object, key)
	}
	target := strAt(obj, "spec", "serverRef", "name")
	if !validServerName(target) {
		return false
	}
	if kind == "restores" {
		return admitStoredRestore(r, k, rt, u.ID, ns, cl, target, obj, live, content)
	}
	if kind == "backups" && live != nil {
		return false
	}
	request := recoveryOp("POST", "/"+kind)
	var old access.Binding
	if live != nil {
		old, err = rt.ChildBinding(ctx, u.ID, cl, ns, kind, live)
		if err != nil || !recoveryIdentityMatches(r, "X-Gameplane-Server-UID", old.Server.Target.UID) {
			return false
		}
		request = recoveryOp("PUT", "/"+kind+"/{name}")
	}
	next, err := rt.RecoveryBinding(ctx, u.ID, cl, ns, target, "")
	if err != nil || (live == nil && !recoveryIdentityMatches(r, "X-Gameplane-Server-UID", next.Server.Target.UID)) {
		return false
	}
	if live != nil && target == old.Server.Target.Name && next.Server.Target.UID != old.Server.Target.UID {
		return false
	}
	var ids []string
	if kind == "schedules" {
		var before map[string]any
		if live != nil {
			before, _, _ = unstructured.NestedMap(live.Object, "spec")
		}
		after, _, _ := unstructured.NestedMap(obj.Object, "spec")
		var ok bool
		ids, ok = access.ScheduleChanges(before, after)
		if !ok || len(ids) == 0 || (!pauseOnly(ids) && !validBackupSchedule(strAt(obj, "spec", "schedule"))) {
			return false
		}
	} else {
		ids = []string{"backups.create"}
	}
	for _, id := range ids {
		checkOp := request
		// The initial destructive policy is checked alongside schedule creation.
		if id == "schedules.retention" && live == nil {
			checkOp = access.Projection(id)
		}
		if !recoveryAllowed(ctx, next, id, checkOp, obj) {
			return false
		}
		if id == "schedules.retarget" && !recoveryAllowed(ctx, old, id, request, obj) {
			return false
		}
	}
	var selectedUID string
	if !pauseOnly(ids) {
		var previous string
		if live != nil {
			previous = strAt(live, "spec", "repoRef", "name")
		}
		uid, ok := approvedScheduleRepository(ctx, k, next, obj, previous, live)
		if !ok {
			return false
		}
		a := obj.GetAnnotations()
		delete(a, access.RecoveryDestinationUID)
		obj.SetAnnotations(a)
		stampRecovery(obj, access.RecoveryDestinationUID, uid)
		selectedUID = uid
	}
	stampRecovery(obj, access.RecoveryServerUID, next.Server.Target.UID)
	return destinationIdentityMatches(r, selectedUID)
}

// A restore exposes the stored bytes even when CSI never exports an archive.
// Check download (including backups.view) on the verified source, independently
// of the caller's rights on the destination or a client-uploaded archive.
func storedRestoreSource(ctx context.Context, rt *access.Runtime, actor int64, cl, ns string, backup *unstructured.Unstructured) (access.Binding, bool) {
	src, err := rt.ChildBinding(ctx, actor, cl, ns, "backups", backup)
	return src, err == nil && recoveryAllowed(ctx, src, "backups.download", access.Projection("backups.download"), nil)
}

func admitStoredRestore(r *http.Request, k *kube.Client, rt *access.Runtime, actor int64, ns, cl, target string, obj, live *unstructured.Unstructured, content *registryHandler) bool {
	ctx := r.Context()
	if live != nil {
		b, err := rt.ChildBinding(ctx, actor, cl, ns, "restores", live)
		var restore kube.Restore
		if err != nil || !recoveryIdentityMatches(r, "X-Gameplane-Server-UID", b.Server.Target.UID) ||
			runtime.DefaultUnstructuredConverter.FromUnstructured(live.Object, &restore) != nil || !restore.AwaitingConfirmation(obj.GetGeneration()) {
			return false
		}
		after, _, _ := unstructured.NestedMap(obj.Object, "spec")
		before, _, _ := unstructured.NestedMap(live.Object, "spec")
		up, ok := before["upload"].(map[string]any)
		if !ok {
			return false
		}
		update, ok := after["upload"].(map[string]any)
		if !ok || update["confirmed"] != true {
			return false
		}
		up["confirmed"] = true
		if strAt(live, "status", "upload", "topFolder") != "" {
			choice, ok := update["dropTopFolder"].(bool)
			if !ok {
				return false
			}
			up["dropTopFolder"] = choice
		}
		return reflect.DeepEqual(before, after) && recoveryAllowed(ctx, b, "restores.applyExisting", recoveryOp("PUT", "/restores/{name}"), nil)
	}
	// Uploaded restores enter only through the staging endpoint.
	if _, ok, err := unstructured.NestedFieldNoCopy(obj.Object, "spec", "upload"); ok || err != nil {
		return false
	}
	backupName := strAt(obj, "spec", "backupRef", "name")
	if backupName == "" {
		return false
	}
	backup, err := k.Dynamic.Resource(kube.GVRs["backups"]).Namespace(ns).Get(ctx, backupName, metav1.GetOptions{})
	if err != nil || backup.GetName() != backupName || backup.GetUID() == "" || strAt(backup, "status", "phase") != backupPhaseSucceeded || !recoveryIdentityMatches(r, "X-Gameplane-Backup-UID", string(backup.GetUID())) {
		return false
	}
	src, ok := storedRestoreSource(ctx, rt, actor, cl, ns, backup)
	if !ok || !currentBackupInputs(ctx, k, backup) {
		return false
	}
	stampRecovery(obj, access.RecoveryBackupUID, string(backup.GetUID()))
	stampRecovery(obj, access.RecoverySourceUID, src.Server.Target.UID)
	if strAt(backup, "spec", "strategy") == "volume-snapshot" {
		user := auth.UserFromContext(ctx)
		if user == nil || user.ID != actor || !recoveryIdentityMatches(r, "X-Gameplane-Server-UID", src.Server.Target.UID) || !copySettingsVisible(ctx, src, src.Server.Object, true) {
			return false
		}
		uid, _, err := activeSnapshot(ctx, k, ns, strAt(backup, "status", "snapshotID"), backup)
		if err != nil || strAt(backup, "status", "volumeSnapshotContentName") == "" {
			return false
		}
		stampRecovery(obj, snapshotUIDAnnotation, uid)
		_, err = k.GetServer(ctx, ns, target)
		if !apierrors.IsNotFound(err) {
			return false
		}
		template := strAt(src.Server.Object, "spec", "templateRef", "name")
		tmpl, err := k.Dynamic.Resource(kube.GVRs["templates"]).Get(ctx, template, metav1.GetOptions{})
		if err != nil || tmpl.GetUID() == "" || tmpl.GetDeletionTimestamp() != nil {
			return false
		}
		effective, err := k.EffectiveGameTemplate(ctx, src.Server.Object)
		if err != nil || effective == nil || tmpl.GetGeneration() <= 0 || src.Server.Object.GetGeneration() <= 0 {
			return false
		}
		if !src.Snapshot.HasFleet("templates:read") && (effective.GetUID() == "" || effective.GetUID() != tmpl.GetUID()) {
			return false
		}
		clone := src.Server.Object.DeepCopy()
		clone.SetName(target)
		clone.SetUID("")
		clone.SetResourceVersion("")
		clone.SetAnnotations(nil)
		clone.SetOwnerReferences(nil)
		unstructured.RemoveNestedField(clone.Object, "status")
		// The restore worker selects the authorized backup's snapshot.
		unstructured.RemoveNestedField(clone.Object, "spec", "storage", "dataSource")
		clearCaptureOptIns(clone)
		clearCopiedContentControls(clone)
		if !prepareContentEnvironment(ctx, k, clone, src.Server.Object, true) {
			return false
		}
		copiedSpec, found, err := unstructured.NestedMap(clone.Object, "spec")
		if err != nil || !found {
			return false
		}
		if err := permitProvision(r, k, ns, clone); err != nil {
			return false
		}
		if err := newConfigRuleCache(k).validateCloneConfig(ctx, src.Server.Object, clone); err != nil {
			return false
		}
		if err := validateGameServer(ctx, k, cl, ns, target, clone, nil, src.Server.Object); err != nil {
			return false
		}
		if err := validateSecurityRootRule(ctx, rt.Registry, cl, clone, nil); err != nil {
			return false
		}
		// The controller clones the source spec. A create-time sanitizer must not
		// authorize a value that the worker would subsequently copy unsanitized.
		if !reflect.DeepEqual(copiedSpec, clone.Object["spec"]) || !content.admitInitialContent(r, k, clone, &src, true) ||
			!serverDestinationsCurrent(r, k, clone, nil) || !stampInitialContent(clone, obj) {
			return false
		}
		stampRecovery(obj, access.RecoveryDestinationUID, clone.GetAnnotations()[access.RecoveryDestinationUID])
		stampRecovery(obj, "gameplane.local/access-creator-id", strconv.FormatInt(actor, 10))
		stampRecovery(obj, "gameplane.local/access-creator-name", user.Username)
		stampRecovery(obj, "gameplane.local/access-source-generation", strconv.FormatInt(src.Server.Object.GetGeneration(), 10))
		stampRecovery(obj, "gameplane.local/access-template-uid", string(tmpl.GetUID()))
		stampRecovery(obj, "gameplane.local/access-template-generation", strconv.FormatInt(tmpl.GetGeneration(), 10))
		annotations := obj.GetAnnotations()
		annotations["gameplane.local/access-template-revision"] = src.Server.Object.GetAnnotations()[kube.EffectiveTemplateRevisionAnnotation]
		obj.SetAnnotations(annotations)
		return recoveryAllowed(ctx, src, "restores.createNew", recoveryOp("POST", "/restores"), nil)
	}
	dst, err := rt.RecoveryBinding(ctx, actor, cl, ns, target, "")
	if err != nil || !recoveryIdentityMatches(r, "X-Gameplane-Server-UID", dst.Server.Target.UID) || !recoveryAllowed(ctx, dst, "restores.applyExisting", recoveryOp("POST", "/restores"), nil) {
		return false
	}
	stampRecovery(obj, access.RecoveryServerUID, dst.Server.Target.UID)
	stampRecoveryPoint(ctx, k, dst, obj)
	return destinationIdentityMatches(r, obj.GetAnnotations()["gameplane.local/access-recovery-point-uid"])
}

func childDelete(r *http.Request, k *kube.Client, kind, ns, name string) (*unstructured.Unstructured, bool) {
	rt := access.RuntimeFrom(r.Context())
	u := auth.UserFromContext(r.Context())
	if rt == nil || u == nil || k == nil || k.Dynamic == nil || (kind != "backups" && kind != "schedules") {
		return nil, false
	}
	obj, err := k.Dynamic.Resource(kube.GVRs[kind]).Namespace(ns).Get(r.Context(), name, metav1.GetOptions{})
	if err != nil || obj == nil || obj.GetName() != name || obj.GetNamespace() != ns || obj.GetUID() == "" || obj.GetDeletionTimestamp() != nil || kind == "schedules" && serverOwnedSchedule(obj) {
		return nil, false
	}
	b, err := rt.ChildBinding(r.Context(), u.ID, scope.RequestedCluster(r), ns, kind, obj)
	return obj, err == nil && recoveryIdentityMatches(r, "X-Gameplane-Server-UID", b.Server.Target.UID) &&
		(kind != "backups" || recoveryIdentityMatches(r, "X-Gameplane-Backup-UID", string(obj.GetUID()))) &&
		recoveryAllowed(r.Context(), b, kind+".delete", recoveryOp("DELETE", "/"+kind+"/{name}"), nil)
}

func grantArchive(r *http.Request, k *kube.Client, kind, name, uid, action string) bool {
	rt := access.RuntimeFrom(r.Context())
	if rt == nil {
		return true
	}
	u := auth.UserFromContext(r.Context())
	ns, err := scope.Resolve(r)
	if err != nil || u == nil || k == nil || k.Dynamic == nil || rt.Registry == nil || uid == "" {
		return false
	}
	ctx := r.Context()
	cl := scope.RequestedCluster(r)
	current, ok := rt.Registry.Get(cl)
	if !ok || current != k {
		return false
	}
	var b access.Binding
	if kind == "servers" {
		b, err = rt.RecoveryBinding(ctx, u.ID, cl, ns, name, uid)
	} else {
		obj, getErr := k.Dynamic.Resource(kube.GVRs[kind]).Namespace(ns).Get(ctx, name, metav1.GetOptions{})
		if getErr != nil || obj == nil || obj.GetNamespace() != ns || obj.GetDeletionTimestamp() != nil || obj.GetName() != name || string(obj.GetUID()) != uid {
			return false
		}
		b, err = rt.ChildBinding(ctx, u.ID, cl, ns, kind, obj)
		if kind == "backups" && (err != nil || !recoveryIdentityMatches(r, "X-Gameplane-Backup-UID", uid) || !currentBackupInputs(ctx, k, obj)) {
			return false
		}
	}
	current, ok = rt.Registry.Get(cl)
	return err == nil && ok && current == k && recoveryIdentityMatches(r, "X-Gameplane-Server-UID", b.Server.Target.UID) && recoveryAllowed(ctx, b, action, access.Projection(action), nil)
}

// A schedule can be reassigned without changing its UID. Resolve current
// ownership and project only the current object, never the earlier list row.
func projectListedRecovery(ctx context.Context, rt *access.Runtime, k *kube.Client, actor int64, cl, ns, kind string, listed *unstructured.Unstructured, path string, read *collectionRead) (*unstructured.Unstructured, bool) {
	if listed == nil || listed.GetNamespace() != ns || listed.GetName() == "" || listed.GetUID() == "" || k == nil || k.Dynamic == nil {
		return nil, false
	}
	current, err := k.Dynamic.Resource(kube.GVRs[kind]).Namespace(ns).Get(ctx, listed.GetName(), metav1.GetOptions{})
	if err != nil || current == nil || current.GetNamespace() != ns || current.GetName() != listed.GetName() || current.GetUID() != listed.GetUID() || current.GetDeletionTimestamp() != nil {
		return nil, false
	}
	return projectRecoveryRow(ctx, rt, actor, cl, ns, kind, current, recoveryOp("GET", path), read)
}

func childProjection(r *http.Request, kind string, obj *unstructured.Unstructured) (*unstructured.Unstructured, bool) {
	rt := access.RuntimeFrom(r.Context())
	if rt == nil || kind == "" {
		return obj, true
	}
	u := auth.UserFromContext(r.Context())
	ns, err := scope.Resolve(r)
	if err != nil || u == nil {
		return nil, false
	}
	return projectRecovery(r.Context(), rt, u.ID, scope.RequestedCluster(r), ns, kind, obj, recoveryOp("GET", "/"+kind+"/{name}"))
}
