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
	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

// Server and recovery routes both require a live, authenticated workload
// registry. Other CRDs have their own authorization and projection rules.
func resolveResourceCluster(w http.ResponseWriter, r *http.Request, reg *kube.Registry, resource string) (*kube.Client, bool) {
	if resource == "gameservers" {
		if r.Method != http.MethodGet && !isPanelSession(r.Context()) {
			return nil, accountDenied(w, r)
		}
	} else if access.RecoveryKind(resource) == "" {
		return resolveCluster(w, r, reg)
	}
	return resolveAccessCluster(w, r, reg)
}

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
	if !accessRuntimeReady(rt) || actor <= 0 || obj == nil || kind == "" || access.RecoveryKind(kind) != kind {
		return nil, false
	}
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
	if kind == "backups" || kind == "schedules" {
		// Preserve the declared effects without passing through arbitrary
		// values from malformed or older objects.
		switch strAt(obj, "spec", "powerPolicy") {
		case "preserve", "stop-copy-restart":
			copyProjection(out, obj, []string{"spec", "powerPolicy"})
		}
		switch strAt(obj, "spec", "volumePolicy") {
		case "primary-only", "all-data":
			copyProjection(out, obj, []string{"spec", "volumePolicy"})
		}
	}
	if b.Server.Target.Name == strAt(obj, "spec", "serverRef", "name") {
		copyProjection(out, obj, []string{"spec", "serverRef", "name"})
	}
	out.Object["accessTarget"] = map[string]any{"name": b.Server.Target.Name, "uid": b.Server.Target.UID}
	switch kind {
	case "backups":
		if op.Transport == "HTTP" {
			k, _ := rt.Registry.Get(cl)
			download, restore := backupHints(ctx, k, b, obj)
			out.Object["canRestore"] = restore
			if op == recoveryOp("GET", "/fleet/backups") {
				out.Object["canDownload"] = download
			}
		}
		// Expose readiness without disclosing the repository snapshot identifier.
		_ = unstructured.SetNestedField(out.Object, strAt(obj, "status", "snapshotID") != "", "status", "snapshotReady")
		for _, key := range []string{"startTime", "completionTime", "size", "dataSize", "bytesAdded"} {
			copyProjection(out, obj, []string{"status", key})
		}
	case "schedules":
		if op == recoveryOp("GET", "/fleet/schedules") {
			k, _ := rt.Registry.Get(cl)
			out.Object["canToggle"], out.Object["canDelete"], out.Object["canOpenSettings"] = scheduleHints(ctx, k, b, obj)
		}
		if serverOwnedSchedule(obj) {
			out.Object["serverManaged"] = true
		}
		if owner := metav1.GetControllerOf(obj); owner != nil && owner.Kind == "GameServer" && string(owner.UID) == b.Server.Target.UID {
			out.SetOwnerReferences([]metav1.OwnerReference{*owner})
		}
		for _, key := range []string{"nextScheduleTime", "lastSuccessfulTime"} {
			copyProjection(out, obj, []string{"status", key})
		}
		for _, key := range []string{"schedule", "suspend", "startingDeadlineSeconds", "quiesce", "retention", "concurrencyPolicy"} {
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
	if !accessRuntimeReady(rt) || !workloadClientReady(k) || kind == "" || access.RecoveryKind(kind) != kind {
		return false
	}
	u := auth.UserFromContext(ctx)
	ns, err := scope.Resolve(r)
	if u == nil || err != nil {
		return false
	}
	cl := scope.RequestedCluster(r)
	read := beginCollection(ctx, rt, k, cl, ns)
	if read == nil || obj == nil || !isPanelSession(ctx) {
		return false
	}
	if r.Method == "PUT" && (live == nil || live.GetName() != obj.GetName() || live.GetNamespace() != ns || live.GetDeletionTimestamp() != nil || live.GetUID() == "" || obj.GetResourceVersion() == "" || live.GetResourceVersion() != obj.GetResourceVersion()) {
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
	for _, key := range []string{"accessTarget", "serverManaged", "canDownload", "canRestore", "canToggle", "canDelete", "canOpenSettings"} {
		delete(obj.Object, key)
	}
	target := strAt(obj, "spec", "serverRef", "name")
	if !validServerName(target) {
		return false
	}
	if kind == "restores" {
		return admitStoredRestore(r, read, u.ID, target, obj, live, content) && read.recoveryCurrent(ctx)
	}
	if kind == "backups" && live != nil {
		return false
	}
	request := recoveryOp("POST", "/"+kind)
	var old access.Binding
	if live != nil {
		old, err = rt.ChildBinding(ctx, u.ID, cl, ns, kind, live)
		if err != nil || !read.record(old.Server.Object, old.Snapshot) || !recoveryIdentityMatches(r, "X-Gameplane-Server-UID", old.Server.Target.UID) {
			return false
		}
		request = recoveryOp("PUT", "/"+kind+"/{name}")
	}
	next, err := rt.RecoveryBinding(ctx, u.ID, cl, ns, target, "")
	if err != nil || !read.record(next.Server.Object, next.Snapshot) || (live == nil && !recoveryIdentityMatches(r, "X-Gameplane-Server-UID", next.Server.Target.UID)) {
		return false
	}
	if live != nil && target == old.Server.Target.Name && next.Server.Target.UID != old.Server.Target.UID {
		return false
	}
	selectedUID, ok := authorizeRecoveryEffects(ctx, k, old, next, kind, request, obj, live)
	return ok && destinationIdentityMatches(r, selectedUID) && read.recoveryCurrent(ctx)
}

// A restore exposes the stored bytes even when CSI never exports an archive.
// Check download (including backups.view) on the verified source, independently
// of the caller's rights on the destination or a client-uploaded archive.
func storedRestoreSource(ctx context.Context, rt *access.Runtime, actor int64, cl, ns string, backup *unstructured.Unstructured) (access.Binding, bool) {
	if !accessRuntimeReady(rt) || actor <= 0 || backup == nil {
		return access.Binding{}, false
	}
	src, err := rt.ChildBinding(ctx, actor, cl, ns, "backups", backup)
	return src, err == nil && recoveryAllowed(ctx, src, "backups.download", access.Projection("backups.download"), nil)
}

func admitStoredRestore(r *http.Request, read *collectionRead, actor int64, target string, obj, live *unstructured.Unstructured, content *registryHandler) bool {
	ctx := r.Context()
	k, rt, ns, cl := read.k, read.rt, read.id.Namespace, read.id.Cluster
	if live != nil {
		b, err := rt.ChildBinding(ctx, actor, cl, ns, "restores", live)
		var restore kube.Restore
		if err != nil || !read.record(b.Server.Object, b.Snapshot) || !recoveryIdentityMatches(r, "X-Gameplane-Server-UID", b.Server.Target.UID) ||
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
	if err != nil || backup == nil || backup.GetNamespace() != ns || backup.GetName() != backupName || backup.GetUID() == "" || strAt(backup, "status", "phase") != backupPhaseSucceeded || !recoveryIdentityMatches(r, "X-Gameplane-Backup-UID", string(backup.GetUID())) {
		return false
	}
	src, ok := storedRestoreSource(ctx, rt, actor, cl, ns, backup)
	if !ok || !read.record(src.Server.Object, src.Snapshot) || !currentBackupInputs(ctx, k, backup) {
		return false
	}
	stampRecovery(obj, access.RecoveryBackupUID, string(backup.GetUID()))
	stampRecovery(obj, access.RecoverySourceUID, src.Server.Target.UID)
	if strAt(backup, "spec", "strategy") == "volume-snapshot" {
		user := auth.UserFromContext(ctx)
		if user == nil || user.ID != actor || !recoveryIdentityMatches(r, "X-Gameplane-Server-UID", src.Server.Target.UID) {
			return false
		}
		prepared, ok := prepareCSISource(ctx, k, src, backup, target)
		if !ok {
			return false
		}
		clone, tmpl := prepared.clone, prepared.template
		stampRecovery(obj, snapshotUIDAnnotation, prepared.snapshotUID)
		_, err = k.GetServer(ctx, ns, target)
		if !apierrors.IsNotFound(err) {
			return false
		}
		copiedSpec, found, err := unstructured.NestedMap(clone.Object, "spec")
		if err != nil || !found {
			return false
		}
		if err := validateGameServer(access.WithBinding(ctx, src), k, cl, ns, target, clone, nil, src.Server.Object); err != nil {
			return false
		}
		if err := validateSecurityRootRule(ctx, rt.Registry, cl, clone, nil); err != nil {
			return false
		}
		// The controller clones the source spec. A create-time sanitizer must not
		// authorize a value that the worker would subsequently copy unsanitized.
		if !reflect.DeepEqual(copiedSpec, clone.Object["spec"]) || !content.admitInitialContent(r, k, clone, &src, true) ||
			!serverDestinationsCurrent(r, k, clone, nil) || currentSecurityOverride(r, k, clone, nil) != nil || !stampInitialContent(clone, obj) {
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
		return true
	}
	if !resticBackupReady(backup) {
		return false
	}
	dst, err := rt.RecoveryBinding(ctx, actor, cl, ns, target, "")
	if err != nil || !read.record(dst.Server.Object, dst.Snapshot) || !recoveryIdentityMatches(r, "X-Gameplane-Server-UID", dst.Server.Target.UID) || !recoveryAllowed(ctx, dst, "restores.applyExisting", recoveryOp("POST", "/restores"), nil) {
		return false
	}
	stampRecovery(obj, access.RecoveryServerUID, dst.Server.Target.UID)
	stampRecoveryPoint(ctx, k, dst, obj)
	return destinationIdentityMatches(r, obj.GetAnnotations()["gameplane.local/access-recovery-point-uid"])
}

func childDelete(r *http.Request, k *kube.Client, kind, ns, name string) (*unstructured.Unstructured, bool) {
	rt := access.RuntimeFrom(r.Context())
	u := auth.UserFromContext(r.Context())
	if !accessRuntimeReady(rt) || u == nil || u.ID <= 0 || !workloadClientReady(k) || (kind != "backups" && kind != "schedules") {
		return nil, false
	}
	read := beginCollection(r.Context(), rt, k, scope.RequestedCluster(r), ns)
	if read == nil || !isPanelSession(r.Context()) {
		return nil, false
	}
	obj, err := k.Dynamic.Resource(kube.GVRs[kind]).Namespace(ns).Get(r.Context(), name, metav1.GetOptions{})
	if err != nil || obj == nil || obj.GetName() != name || obj.GetNamespace() != ns || obj.GetUID() == "" || obj.GetDeletionTimestamp() != nil || kind == "schedules" && serverOwnedSchedule(obj) {
		return nil, false
	}
	b, err := rt.ChildBinding(r.Context(), u.ID, scope.RequestedCluster(r), ns, kind, obj)
	return obj, err == nil && recoveryIdentityMatches(r, "X-Gameplane-Server-UID", b.Server.Target.UID) &&
		(kind != "backups" || recoveryIdentityMatches(r, "X-Gameplane-Backup-UID", string(obj.GetUID()))) &&
		recoveryAllowed(r.Context(), b, kind+".delete", recoveryOp("DELETE", "/"+kind+"/{name}"), nil) && read.record(b.Server.Object, b.Snapshot) && read.recoveryCurrent(r.Context())
}

func grantArchive(r *http.Request, k *kube.Client, kind, name, uid, action string) bool {
	rt := access.RuntimeFrom(r.Context())
	u := auth.UserFromContext(r.Context())
	ns, err := scope.Resolve(r)
	if err != nil || u == nil || u.ID <= 0 || !workloadClientReady(k) || !accessRuntimeReady(rt) || uid == "" || !isPanelSession(r.Context()) {
		return false
	}
	serverAction := kind == "servers" && (action == "restores.upload" || action == "restores.applyExisting")
	backupAction := kind == "backups" && action == "backups.download"
	if !serverAction && !backupAction {
		return false
	}
	ctx := r.Context()
	cl := scope.RequestedCluster(r)
	pin := rt.Registry.PinWorkloadClient(cl)
	if pin.Client() != k || !pin.Current(rt.Registry, cl) {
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
		if err != nil || !recoveryIdentityMatches(r, "X-Gameplane-Backup-UID", uid) || !currentBackupInputs(ctx, k, obj) {
			return false
		}
	}
	if err != nil || !recoveryIdentityMatches(r, "X-Gameplane-Server-UID", b.Server.Target.UID) ||
		!recoveryAllowed(ctx, b, action, access.Projection(action), nil) {
		return false
	}
	live, err := access.ReloadForCaller(ctx, rt.Store, u.ID, b.Server.Target)
	return err == nil && b.Snapshot.SameAuthority(live) && pin.Current(rt.Registry, cl) && ctx.Err() == nil
}

// A schedule can be reassigned without changing its UID. Resolve current
// ownership and project only the current object, never the earlier list row.
func projectListedRecovery(ctx context.Context, rt *access.Runtime, k *kube.Client, actor int64, cl, ns, kind string, listed *unstructured.Unstructured, path string, read *collectionRead) (*unstructured.Unstructured, bool) {
	if !accessRuntimeReady(rt) || !workloadClientReady(k) || actor <= 0 || kind == "" || access.RecoveryKind(kind) != kind ||
		listed == nil || listed.GetNamespace() != ns || listed.GetName() == "" || listed.GetUID() == "" {
		return nil, false
	}
	current, err := k.Dynamic.Resource(kube.GVRs[kind]).Namespace(ns).Get(ctx, listed.GetName(), metav1.GetOptions{})
	if err != nil || current == nil || current.GetNamespace() != ns || current.GetName() != listed.GetName() || current.GetUID() != listed.GetUID() || current.GetDeletionTimestamp() != nil {
		return nil, false
	}
	return projectRecoveryRow(ctx, rt, actor, cl, ns, kind, current, recoveryOp("GET", path), read)
}

func childProjection(r *http.Request, k *kube.Client, kind string, obj *unstructured.Unstructured) (*unstructured.Unstructured, bool) {
	rt := access.RuntimeFrom(r.Context())
	if !accessRuntimeReady(rt) || !workloadClientReady(k) || kind == "" || access.RecoveryKind(kind) != kind {
		return nil, false
	}
	u := auth.UserFromContext(r.Context())
	ns, err := scope.Resolve(r)
	if err != nil || u == nil || obj == nil || obj.GetDeletionTimestamp() != nil || obj.GetNamespace() != ns || obj.GetName() == "" ||
		r.Method != http.MethodPost && obj.GetName() != chi.URLParam(r, "name") {
		return nil, false
	}
	ctx, cl := r.Context(), scope.RequestedCluster(r)
	read := beginCollection(ctx, rt, k, cl, ns)
	if read == nil {
		return nil, false
	}
	out, ok := projectRecoveryRow(ctx, rt, u.ID, cl, ns, kind, obj, recoveryOp("GET", "/"+kind+"/{name}"), read)
	if !ok {
		return nil, false
	}
	_, current := read.current(ctx)
	return out, current && read.visible(string(obj.GetUID()))
}
