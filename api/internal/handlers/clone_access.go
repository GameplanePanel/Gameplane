package handlers

import (
	"context"
	"net/http"
	"reflect"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/GameplanePanel/gameplane/api/internal/ws"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

type cloneRefusal struct {
	stage string
	err   error
}

func (f *cloneRefusal) write(w http.ResponseWriter, r *http.Request, auditor *audit.Auditor, name string) {
	switch f.stage {
	case "content":
		httperr.WriteMessage(w, r, messages.New("server.content.legacy_override", nil))
	case "placement":
		workloadError(w, r, f.err)
	case "config":
		httperr.WriteCode(w, r, http.StatusConflict, f.err)
	default:
		writeSecurityRefusal(r, auditor, name, f.err)
		writeServerValidationError(w, r, f.err)
	}
}

// prepareClone evaluates the actual copy in the source namespace. It works on
// detached objects, so the menu and dialog can use the same checks as the write.
func prepareClone(r *http.Request, reg *kube.Registry, k *kube.Client, src *unstructured.Unstructured, name string, rules *configRuleCache, content *registryHandler) (*unstructured.Unstructured, *cloneRefusal) {
	ctx := r.Context()
	if src == nil || rules == nil || !isPanelSession(ctx) {
		return nil, &cloneRefusal{"placement", errScopeDenied}
	}
	cl, ns := scope.RequestedCluster(r), src.GetNamespace()
	b, ok := boundWorkload(r, reg, k, ns, src.GetName())
	if !ok || b.Server.Target.UID != string(src.GetUID()) ||
		(!b.Snapshot.OwnerAuthority(b.Server.Gates(ctx)) && !b.Snapshot.HasFleet("servers:write")) || !copySettingsVisible(ctx, b, src, false) {
		return nil, &cloneRefusal{"placement", errScopeDenied}
	}
	clone := src.DeepCopy()
	clone.SetName(name)
	clone.SetUID("")
	clone.SetResourceVersion("")
	clone.SetGeneration(0)
	clone.SetAnnotations(nil)
	clone.SetOwnerReferences(nil)
	clone.SetFinalizers(nil)
	clone.SetManagedFields(nil)
	clone.SetCreationTimestamp(metav1.Time{})
	unstructured.RemoveNestedField(clone.Object, "status")
	clearCaptureOptIns(clone)
	clearCopiedContentControls(clone)
	if !prepareContentEnvironment(ctx, k, clone, src, false) {
		return nil, &cloneRefusal{"content", errScopeDenied}
	}
	if !b.Snapshot.HasFleet("servers:write") {
		// A provision-only role cannot choose arbitrary scheduling labels.
		clone.SetLabels(nil)
	}
	if err := permitProvision(r, k, ns, clone); err != nil {
		return nil, &cloneRefusal{"placement", err}
	}
	stampOwner(clone, r)
	if err := rules.validateCloneConfig(ctx, src, clone); err != nil {
		return nil, &cloneRefusal{"config", err}
	}
	if err := validateAndProtectGameServer(ctx, k, cl, ns, name, clone, nil); err != nil {
		return nil, &cloneRefusal{"security", err}
	}
	// A copied dataSource must resolve to the objects originally approved
	// for the source. The clone's pins come only from its fresh admission.
	if strAt(clone, "spec", "storage", "dataSource", "name") != "" {
		for _, key := range []string{snapshotUIDAnnotation, access.RecoveryBackupUID} {
			if pin, present := src.GetAnnotations()[key]; present && pin != clone.GetAnnotations()[key] {
				return nil, &cloneRefusal{"placement", errScopeDenied}
			}
		}
	}
	if err := validateSecurityRootRule(ctx, reg, cl, clone, nil); err != nil {
		return nil, &cloneRefusal{"security", err}
	}
	if !content.admitInitialContent(r, k, clone, &b, false) || !serverDestinationsCurrent(r, k, clone, nil) {
		return nil, &cloneRefusal{"placement", errScopeDenied}
	}
	return clone, nil
}

// Recheck the copied fields and destination against live policy just before
// creating. A source label or credential edit need not change its generation.
func cloneStillAuthorized(r *http.Request, k *kube.Client, src, clone *unstructured.Unstructured, content *registryHandler) bool {
	ctx := r.Context()
	rt := access.RuntimeFrom(ctx)
	if !accessRuntimeReady(rt) || src == nil || clone == nil || !isPanelSession(ctx) {
		return false
	}
	initial, bound := boundWorkload(r, rt.Registry, k, src.GetNamespace(), src.GetName())
	if !bound || initial.Server.Target.UID != string(src.GetUID()) || !ws.StreamAuthorized(ctx) {
		return false
	}
	target := initial.Server.Target
	actor, err := currentWorkloadActor(ctx, rt, k, target.Cluster, target.Namespace)
	if err != nil || actor == nil {
		return false
	}
	live, err := rt.RecoveryBinding(ctx, actor.ID, target.Cluster, target.Namespace, target.Name, target.UID)
	if err != nil || live.Server.Target.RegistrationUID != target.RegistrationUID || live.Server.Target.NamespaceUID != target.NamespaceUID ||
		!reflect.DeepEqual(initial.Server.ContentTemplate(), live.Server.ContentTemplate()) {
		return false
	}
	current := live.Server.Object
	if current.GetGeneration() != src.GetGeneration() || !reflect.DeepEqual(current.GetAnnotations(), src.GetAnnotations()) {
		return false
	}
	check := r.WithContext(auth.WithUser(access.WithBinding(ctx, live), actor))
	// Reconstruct the proposed object from the current source, before stamping
	// any private controls. Provision-only users cannot set their own pins.
	confirmed, refusal := prepareClone(check, rt.Registry, k, current, clone.GetName(), newConfigRuleCache(k), content)
	return refusal == nil && reflect.DeepEqual(confirmed.Object, clone.Object)
}

// A field only participates if the clone carries its value. Configuration
// aliases use the same Block policy as the native settings endpoint.
func copySettingsVisible(ctx context.Context, b access.Binding, src *unstructured.Unstructured, fromBackup bool) bool {
	if fromBackup && !canCopyLiveReferences(ctx, b, src) {
		return false
	}
	for _, field := range []string{"mods", "modpack"} {
		if _, present, err := unstructured.NestedMap(src.Object, "spec", field); err != nil || present && !b.Snapshot.CanCopySetting(ctx, b.Server, "content.view", "", !fromBackup) {
			return false
		}
	}
	for _, section := range []string{"version", "resources", "networking", "security", "lifecycle", "placement"} {
		action := "settings." + section + ".view"
		for _, id := range sa.StaticFields(action) {
			path := fieldPath(section, id)
			if id == "tunnel.credentials" {
				path = []string{"spec", "networking", "tunnel", "credentialsSecretRef"}
			}
			if _, present, err := unstructured.NestedFieldNoCopy(src.Object, path...); err != nil || (present && !b.Snapshot.CanCopySetting(ctx, b.Server, action, id, !fromBackup || section == "security")) {
				return false
			}
		}
	}
	values, _, err := unstructured.NestedMap(src.Object, "spec", "config")
	if err != nil {
		return false
	}
	protected, err := kube.ProtectedConfigKeys(src.GetAnnotations())
	if err != nil {
		return false
	}
	for key, value := range values {
		// A volume snapshot does not contain the source's live password
		// settings. Require a positive redacted view for each one copied.
		password := value != nil && value != "" && (b.Server.SecretSetting(key) || slices.Contains(protected, key))
		if !b.Snapshot.CanCopySetting(ctx, b.Server, "settings.game.view", key, !fromBackup || password) {
			return false
		}
	}
	return true
}

// CSI duplicates source-owned objects that do not travel in the backup.
// A tunnel has its own redacted view and replacement operation. Arbitrary
// environment references are available only through full server settings.
func canCopyLiveReferences(ctx context.Context, b access.Binding, src *unstructured.Unstructured) bool {
	_, has, err := unstructured.NestedMap(src.Object, "spec", "networking", "tunnel", "credentialsSecretRef")
	if err != nil {
		return false
	}
	if has {
		const replace = "tunnelCredentials.replace"
		op := access.Request{Action: replace, Operation: access.Projection(replace)}
		if !b.Snapshot.CanCopySetting(ctx, b.Server, "settings.networking.view", "tunnel.credentials", true) ||
			b.Snapshot.Decide(op, b.Server.Gates(ctx)).Status != access.Permitted {
			return false
		}
	}
	env, _, err := unstructured.NestedSlice(src.Object, "spec", "env")
	if err != nil {
		return false
	}
	for _, raw := range env {
		row, ok := raw.(map[string]any)
		from, _, err := unstructured.NestedMap(row, "valueFrom")
		if !ok || err != nil {
			return false
		}
		if from["secretKeyRef"] != nil || from["configMapKeyRef"] != nil {
			return b.Snapshot.FullBaselineRead() && b.Snapshot.HasFleet("servers:write")
		}
	}
	return true
}

func previewClone(reg *kube.Registry, content *registryHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, ok := access.ServerFrom(r.Context())
		if !ok || b.Server.Object == nil {
			http.NotFound(w, r)
			return
		}
		name := r.URL.Query().Get("newName")
		if !validServerName(name) || len(r.URL.Query()["newName"]) != 1 {
			http.Error(w, "invalid clone name", http.StatusBadRequest)
			return
		}
		k, ok := resolveAccessCluster(w, r, reg)
		if !ok {
			return
		}
		clone, rejection := prepareClone(r, reg, k, b.Server.Object, name, newConfigRuleCache(k), content)
		allowed := rejection == nil && settingsAuthorityCurrent(r.Context(), k, b)
		out := map[string]any{"permitted": allowed, "sourceGeneration": b.Server.Object.GetGeneration()}
		if allowed {
			if uid := clone.GetAnnotations()[access.RecoveryDestinationUID]; uid != "" {
				out["destinationUid"] = uid
			}
		}
		writeJSON(w, out)
	}
}
