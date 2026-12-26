package handlers

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

type previewResource struct {
	Name          string `json:"name"`
	UID           string `json:"uid"`
	Generation    int64  `json:"generation,omitempty"`
	DropTopFolder *bool  `json:"dropTopFolder,omitempty"`
}

// Resolve the existing child on the server in the URL. A sound decision about
// a different server or a previous object with the same name cannot be reused.
func (h settingsAccess) previewRecovery(r *http.Request, rq access.Request, item previewRequest) (access.Decision, bool) {
	ctx := r.Context()
	ref := item.Resource
	if rq.Selector != (sa.Selector{}) {
		return access.Decision{}, false
	}
	kind, _, _ := strings.Cut(rq.Action, ".")
	if access.RecoveryKind(kind) == "" {
		return access.Decision{}, false
	}
	b, ok := h.boundServer(r)
	if !ok || !isPanelSession(ctx) {
		return access.Decision{Request: rq, Status: access.Unavailable}, true
	}
	if value, ok := item.Value.(map[string]any); ok {
		if _, inline := value["backupPolicy"]; inline {
			return previewInlinePolicy(r.Context(), b, rq, value, item.Resource), true
		}
	}
	verb, path, _ := strings.Cut(rq.Operation.Name, " ")
	if (verb == http.MethodPost && path == "/"+kind) || (verb == http.MethodPut && path == "/"+kind+"/{name}") {
		return h.previewRecoveryChange(r, b, rq, item, kind, verb), true
	}
	switch rq.Action {
	case "backups.view", "restores.view", "schedules.view", "backups.delete", "schedules.delete":
		kind, _, _ = strings.Cut(rq.Action, ".")
	case "backups.download":
		kind = "backups"
	case "restores.applyExisting":
		if rq.Operation != recoveryOp("POST", "/restores/{name}:confirm") {
			return access.Decision{}, false
		}
		kind = "restores"
	case "restores.upload":
		kind = "servers"
	default:
		return access.Decision{}, false
	}
	decide := func(binding access.Binding, verified bool) access.Decision {
		return access.RecoveryDecision(ctx, binding, rq.Action, rq.Operation, nil, verified)
	}
	// Denials are uniform for unknown, hidden and stale child references.
	grant := decide(b, true)
	if grant.Status != access.Permitted {
		return grant, true
	}
	unavailable := func() (access.Decision, bool) { return decide(b, false), true }
	rt := access.RuntimeFrom(ctx)
	target := b.Server.Target
	k, ok := h.reg.Get(target.Cluster)
	if !ok || !workloadClientReady(k) {
		return unavailable()
	}
	if kind == "servers" {
		if ref != nil && (ref.Name != target.Name || ref.UID != target.UID) {
			return unavailable()
		}
		gs, err := k.GetGameServer(ctx, target.Namespace, target.Name)
		if err != nil || gs == nil || gs.Name != target.Name || gs.Namespace != target.Namespace || string(gs.UID) != target.UID || gs.DeletionTimestamp != nil {
			return unavailable()
		}
		busy, err := serverBusy(ctx, k, target.Namespace, gs)
		return decide(b, err == nil && !busy), true
	}
	if ref == nil && (rq.Operation == recoveryOp("GET", "/"+kind) || rq.Operation == recoveryOp("GET", "/fleet/"+kind)) {
		// The collection can be empty. Its members are independently verified.
		return grant, true
	}
	if ref == nil || ref.Name == "" || ref.UID == "" {
		return unavailable()
	}
	obj, err := k.Dynamic.Resource(kube.GVRs[kind]).Namespace(target.Namespace).Get(ctx, ref.Name, metav1.GetOptions{})
	if err != nil || obj == nil || obj.GetName() != ref.Name || obj.GetNamespace() != target.Namespace || string(obj.GetUID()) != ref.UID || obj.GetDeletionTimestamp() != nil || ref.Generation != 0 && obj.GetGeneration() != ref.Generation {
		return unavailable()
	}
	child, err := rt.ChildBinding(ctx, b.Snapshot.UserID, target.Cluster, target.Namespace, kind, obj)
	current := child.Server.Target
	if err != nil || current.RegistrationUID != target.RegistrationUID || current.NamespaceUID != target.NamespaceUID || current.UID != target.UID {
		return unavailable()
	}
	verified := true
	switch rq.Action {
	case "schedules.delete":
		verified = !serverOwnedSchedule(obj)
	case "backups.download":
		verified = downloadableBackup(ctx, k, obj)
	case "restores.applyExisting":
		var restore kube.Restore
		if runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &restore) != nil {
			return unavailable()
		}
		verified = restore.AwaitingConfirmation(ref.Generation) && (restore.Status.Upload == nil || restore.Status.Upload.TopFolder == "" || ref.DropTopFolder != nil)
	}
	live, ok := rt.Registry.Get(target.Cluster)
	return decide(child, verified && ok && live == k), true
}

// Run the same read-only admission checks that precede the Kubernetes write.
// The object's admission pins are rebuilt on a copy and bind the answer to the
// URL's current server. The proposed object is never sent to Kubernetes.
func (h settingsAccess) previewRecoveryChange(r *http.Request, b access.Binding, rq access.Request, item previewRequest, kind, verb string) access.Decision {
	ctx := r.Context()
	target := b.Server.Target
	var job unstructured.Unstructured
	decide := func(verified bool) access.Decision {
		return access.RecoveryDecision(ctx, b, rq.Action, rq.Operation, &job, verified)
	}
	encoded, err := json.Marshal(item.Value)
	if err != nil || item.Value == nil || json.Unmarshal(encoded, &job) != nil || job.GetNamespace() != "" && job.GetNamespace() != target.Namespace {
		return decide(false)
	}
	grant := decide(true)
	if grant.Status != access.Permitted {
		return grant
	}
	rt := access.RuntimeFrom(ctx)
	if !accessRuntimeReady(rt) || rt.Registry != h.reg {
		return decide(false)
	}
	k, ok := h.reg.Get(target.Cluster)
	if !ok || !workloadClientReady(k) {
		return decide(false)
	}
	var live *unstructured.Unstructured
	var before map[string]any
	ref := item.Resource
	if verb == http.MethodPut {
		if ref == nil || ref.UID == "" || ref.Name == "" || job.GetName() != ref.Name {
			return decide(false)
		}
		live, err = k.Dynamic.Resource(kube.GVRs[kind]).Namespace(target.Namespace).Get(ctx, ref.Name, metav1.GetOptions{})
		if err != nil || live == nil || live.GetName() != ref.Name || live.GetNamespace() != target.Namespace || string(live.GetUID()) != ref.UID || live.GetDeletionTimestamp() != nil || ref.Generation != 0 && live.GetGeneration() != ref.Generation {
			return decide(false)
		}
		old, err := rt.ChildBinding(ctx, b.Snapshot.UserID, target.Cluster, target.Namespace, kind, live)
		if err != nil || old.Server.Target.RegistrationUID != target.RegistrationUID || old.Server.Target.NamespaceUID != target.NamespaceUID ||
			!recoveryAllowed(ctx, old, kind+".view", access.Projection(kind+".view"), nil) {
			return decide(false)
		}
		if old.Server.Target.UID != target.UID && (rq.Action != "schedules.retarget" || strAt(&job, "spec", "serverRef", "name") != target.Name) {
			return decide(false)
		}
		before, _, _ = unstructured.NestedMap(live.Object, "spec")
		// A status update changes resourceVersion without changing the reviewed
		// spec. Only refresh this read-only proposal after verifying its generation.
		// The real PUT still has to match the current resourceVersion.
		if kind == "schedules" && ref.Generation > 0 {
			job.SetResourceVersion(live.GetResourceVersion())
		}
	}
	if kind == "schedules" {
		preserveScheduleInputs(&job, live)
		after, _, _ := unstructured.NestedMap(job.Object, "spec")
		changes, ok := access.ScheduleChanges(before, after)
		if !ok || !slices.Contains(changes, rq.Action) {
			return decide(false)
		}
		for _, action := range changes {
			if action == rq.Action {
				continue
			}
			needed := access.RecoveryDecision(ctx, b, action, access.Projection(action), &job, true)
			if needed.Status != access.Permitted {
				grant.Status = access.Denied
				grant.Missing = append(grant.Missing, action)
				grant.Needed = append(grant.Needed, needed)
			}
		}
		if grant.Status != access.Permitted {
			return grant
		}
	}
	proposal := r.Clone(ctx)
	proposal.Method = verb
	if kind == "schedules" && live != nil && rq.Action == "schedules.retarget" {
		// Either server may host this preview. Its URL identity was checked
		// separately. The simulated PUT refers to the old child.
		proposal.Header.Set("X-Gameplane-Server-UID", access.ChildServerUID(kind, live))
	}
	content := &registryHandler{clients: h.reg, reg: h.providers, home: h.registryOptions.Home, controlNS: h.registryOptions.ControlNS}
	if !admitRecovery(proposal, k, kind, &job, live, content) {
		return decide(false)
	}
	pins := job.GetAnnotations()
	if kind == "restores" && verb == http.MethodPost {
		if ref == nil || ref.Name != strAt(&job, "spec", "backupRef", "name") || ref.UID == "" || ref.UID != pins[access.RecoveryBackupUID] {
			return decide(false)
		}
		if rq.Action == "restores.createNew" {
			return decide(pins[access.RecoveryServerUID] == "" && pins[access.RecoverySourceUID] == target.UID)
		}
	}
	onTarget := pins[access.RecoveryServerUID] == target.UID
	if rq.Action == "schedules.retarget" && live != nil {
		onTarget = onTarget || access.ChildServerUID("schedules", live) == target.UID
	}
	return decide(onTarget)
}
