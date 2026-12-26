package access

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Runtime resolves authorization inputs from the selected workload and panel.
type Runtime struct {
	Registry          *kube.Registry
	Store             *db.Store
	OperatorNamespace string
	LocalOnly         bool
}

// Server pairs a live object with the verified runtime inputs for decisions.
// An unavailable template disables only decisions that depend on it.
type Server struct {
	Candidate        sa.Candidate
	Target           Target
	Object           *unstructured.Unstructured
	settingResources *unstructured.Unstructured
	template         *unstructured.Unstructured
	templateErr      error
	templateSpec     map[string]any
	metrics          func() map[string]metricBinding
	templateUID      string
	moduleUID        string
	image, dataRoot  string
}

// ResolvedTemplate returns the catalog or pinned revision used for this
// decision. Only a catalog reader may receive its redacted representation.
// Server-scoped callers use DisplayTemplate's allowlist instead.
func (s Server) ResolvedTemplate() (*unstructured.Unstructured, error) {
	if s.templateErr != nil {
		return nil, s.templateErr
	}
	if s.template == nil {
		return nil, db.ErrAccessConflict
	}
	return s.template.DeepCopy(), nil
}

// Resolve brackets the live UID lookup with registration/namespace verification.
func (rt Runtime) Resolve(ctx context.Context, cluster, namespace, name string) (Server, error) {
	if rt.Registry == nil || namespace == "*" || name == "" {
		return Server{}, db.ErrAccessConflict
	}
	pin := rt.Registry.PinWorkloadClient(cluster)
	id, err := rt.Registry.ResolveWorkloadScope(ctx, cluster, namespace)
	if err != nil {
		return Server{}, fmt.Errorf("verify server scope: %w", err)
	}
	return rt.resolvePinned(ctx, nil, pin, id, name)
}

// RefreshLocalRead reuses the verified scope at the end of admission as the
// opening check for a second read of the same local server. The final scope
// check is live. Remote clients need a fresh registration check before use.
func (rt Runtime) RefreshLocalRead(ctx context.Context, pin kube.WorkloadClientPin, prior Target) (Server, error) {
	if ctx.Err() != nil || auth.StreamTick(ctx) || rt.Registry == nil || !prior.verified() ||
		prior.Cluster != scope.DefaultCluster || prior.Cluster != rt.Registry.DefaultID() ||
		prior.Namespace == "*" || !scope.Allowed(prior.Namespace) {
		return Server{}, db.ErrAccessConflict
	}
	id := scope.WorkloadIdentity{Cluster: prior.Cluster, RegistrationUID: prior.RegistrationUID, Namespace: prior.Namespace, NamespaceUID: prior.NamespaceUID}
	return rt.resolvePinnedUID(ctx, nil, pin, id, prior.Name, prior.UID)
}

// RefreshIn reloads owner and template inputs under the caller's management
// transaction. Only the original server, workload and client can be reused.
// Evaluate the caller's rights on the returned target using this same tx.
func (rt Runtime) RefreshIn(ctx context.Context, tx *sql.Tx, pin kube.WorkloadClientPin, prior Target) (Server, error) {
	if tx == nil || rt.Registry == nil || !prior.verified() || !pin.Current(rt.Registry, prior.Cluster) {
		return Server{}, db.ErrAccessConflict
	}
	id, err := rt.Registry.ResolveWorkloadScopeIn(ctx, tx, prior.Cluster, prior.Namespace)
	if err != nil || id.RegistrationUID != prior.RegistrationUID || id.NamespaceUID != prior.NamespaceUID {
		return Server{}, db.ErrAccessConflict
	}
	live, err := rt.resolvePinned(ctx, tx, pin, id, prior.Name)
	if err != nil || live.Target.UID != prior.UID {
		return Server{}, db.ErrAccessConflict
	}
	return live, nil
}

// RefreshStream starts with the identity already verified at admission.
// A periodic check reads the live object, effective template and workload
// scope once each. No cached result authorizes a subsequent check or request.
func (rt Runtime) RefreshStream(ctx context.Context, pin kube.WorkloadClientPin, prior Server) (Server, error) {
	t := prior.Target
	if !auth.StreamTick(ctx) || !t.verified() {
		return Server{}, db.ErrAccessConflict
	}
	id := scope.WorkloadIdentity{Cluster: t.Cluster, RegistrationUID: t.RegistrationUID, Namespace: t.Namespace, NamespaceUID: t.NamespaceUID}
	live, err := rt.resolvePinned(ctx, nil, pin, id, t.Name)
	if err != nil {
		return Server{}, err
	}
	if live.Target.UID != t.UID || live.Target.OwnerID != t.OwnerID ||
		live.templateUID != prior.templateUID || live.Target.Template != t.Template {
		return Server{}, db.ErrAccessConflict
	}
	return live, nil
}

func (rt Runtime) resolvePinned(ctx context.Context, tx *sql.Tx, pin kube.WorkloadClientPin, id scope.WorkloadIdentity, name string) (Server, error) {
	return rt.resolvePinnedUID(ctx, tx, pin, id, name, "")
}

func (rt Runtime) resolvePinnedUID(ctx context.Context, tx *sql.Tx, pin kube.WorkloadClientPin, id scope.WorkloadIdentity, name, expectedUID string) (Server, error) {
	k := pin.Client()
	if !pin.Current(rt.Registry, id.Cluster) || k.Dynamic == nil {
		return Server{}, fmt.Errorf("unavailable registered cluster")
	}
	obj, err := readLiveServer(ctx, k, id, name)
	if err != nil {
		return Server{}, err
	}
	if expectedUID != "" && string(obj.GetUID()) != expectedUID {
		return Server{}, db.ErrAccessConflict
	}
	s := rt.resolveObject(ctx, k, id, obj)
	if tx == nil && auth.StreamTick(ctx) {
		if pin.Current(rt.Registry, id.Cluster) && pin.CurrentStreamScope(ctx, id) {
			return s, nil
		}
	} else if again, err := rt.Registry.ResolveWorkloadScopeIn(ctx, tx, id.Cluster, id.Namespace); err == nil && again == id && pin.Current(rt.Registry, id.Cluster) {
		return s, nil
	}
	return Server{}, apierrors.NewNotFound(kube.GVRs["servers"].GroupResource(), name)
}

func readLiveServer(ctx context.Context, k *kube.Client, id scope.WorkloadIdentity, name string) (*unstructured.Unstructured, error) {
	obj, err := k.GetServer(ctx, id.Namespace, name)
	if err != nil {
		return nil, fmt.Errorf("read live server: %w", err)
	}
	if obj == nil || obj.GetName() != name || obj.GetNamespace() != id.Namespace || obj.GetUID() == "" || obj.GetDeletionTimestamp() != nil {
		return nil, apierrors.NewNotFound(kube.GVRs["servers"].GroupResource(), name)
	}
	return obj, nil
}

// InspectPinned reads one live UID under a shared collection scope. Resolve
// that scope before listing and verify it again before using any results.
// A stale page, client, UID or resource version cannot supply a policy.
func (rt Runtime) InspectPinned(ctx context.Context, pin kube.WorkloadClientPin, id scope.WorkloadIdentity, item *unstructured.Unstructured) (Server, error) {
	if !id.Verified() || id.Namespace == "*" || !scope.Allowed(id.Namespace) ||
		!pin.Current(rt.Registry, id.Cluster) || pin.Client().Dynamic == nil ||
		item == nil || item.GetNamespace() != id.Namespace || item.GetName() == "" || item.GetUID() == "" || item.GetDeletionTimestamp() != nil {
		return Server{}, db.ErrAccessConflict
	}
	obj, err := readLiveServer(ctx, pin.Client(), id, item.GetName())
	if err != nil {
		return Server{}, err
	}
	if obj.GetUID() != item.GetUID() || obj.GetResourceVersion() != item.GetResourceVersion() || !pin.Current(rt.Registry, id.Cluster) {
		return Server{}, db.ErrAccessConflict
	}
	return rt.resolveObject(ctx, pin.Client(), id, obj), nil
}

// resolveObject derives policy inputs from an object obtained from the verified
// workload client. The caller verifies its identity and brackets the lookup.
func (rt Runtime) resolveObject(ctx context.Context, k *kube.Client, id scope.WorkloadIdentity, obj *unstructured.Unstructured) Server {
	tmpl, err := k.EffectiveGameTemplate(ctx, obj)
	if err != nil {
		tmpl = nil
	}
	proofs := kube.NewAccessTemplatePage(k, rt.OperatorNamespace, id.RegistrationUID)
	// A single-server request has no partial flag. The server retains only
	// independently verified authorities when an evidence read fails.
	s, _ := resolveWithTemplate(ctx, k, id, obj, tmpl, proofs)
	s.template, s.templateErr = tmpl, err
	return s
}

func listedTarget(id scope.WorkloadIdentity, obj *unstructured.Unstructured) Target {
	target := Target{Cluster: id.Cluster, RegistrationUID: id.RegistrationUID, Namespace: id.Namespace, NamespaceUID: id.NamespaceUID, Name: obj.GetName(), UID: string(obj.GetUID())}
	owner, err := strconv.ParseInt(obj.GetAnnotations()["gameplane.local/owner-id"], 10, 64)
	if err == nil && owner > 0 {
		target.OwnerID = owner
	}
	return target
}

// The second result reports whether all referenced origin and history
// evidence was available. A verified server can still have baseline access.
func resolveWithTemplate(ctx context.Context, k *kube.Client, id scope.WorkloadIdentity, obj, tmpl *unstructured.Unstructured, proofs *kube.AccessTemplatePage) (Server, bool) {
	s := Server{Target: listedTarget(id, obj), Object: obj}
	if tmpl == nil {
		return s, true
	}
	if tmpl.GetDeletionTimestamp() != nil {
		return s, false
	}
	s.templateUID = string(tmpl.GetUID())
	// The reader owns this immutable snapshot. Inventory rows can share a
	// catalog template, so keep its spec private and copy at public accessors.
	s.templateSpec, _ = tmpl.Object["spec"].(map[string]any)
	if rows, _, _ := unstructured.NestedFieldNoCopy(s.templateSpec, "capabilities", "status", "metrics"); rows != nil {
		// Compile readout rules at most once per immutable server snapshot,
		// even when previewing a template change for several assignees.
		spec := s.templateSpec
		s.metrics = sync.OnceValue(func() map[string]metricBinding { return metricBindings(spec) })
	}
	s.image, s.dataRoot = effectiveRuntime(obj, s.templateSpec)
	if s.image == "" || s.dataRoot == "" {
		return s, true
	}
	def, err := proofs.Resolve(ctx, tmpl, s.image, s.dataRoot)
	if err != nil {
		return s, false
	}
	markers, unverified, err := k.AccessDepartures(ctx, obj, s.templateUID, def.Definitions)
	if err != nil {
		return s, false
	}
	if def.Reviewable && len(unverified) == 0 {
		s.Candidate = def.Candidate
		s.moduleUID = installedModuleUID(tmpl)
	}
	s.Target.Template, s.Target.Definitions, s.Target.TemplateRoles = def.Identity, def.Definitions, def.TemplateRoles
	s.Target.Departures = markers
	s.Target.Unverified = unverified
	return s, len(unverified) == 0
}

// Only the single controlling Module of a live template identifies its installation.
func installedModuleUID(tmpl *unstructured.Unstructured) string {
	if tmpl == nil || tmpl.GetDeletionTimestamp() != nil || tmpl.GetUID() == "" || len(tmpl.GetOwnerReferences()) != 1 {
		return ""
	}
	owner := metav1.GetControllerOf(tmpl)
	if owner == nil || owner.APIVersion != "gameplane.local/v1alpha1" || owner.Kind != "Module" || owner.Name == "" || owner.UID == "" {
		return ""
	}
	return string(owner.UID)
}

// TemplateSelection identifies the exact installation or effective server
// behind a proposal. Distinct aliases may legitimately share a Candidate.
type TemplateSelection struct {
	Candidate                                sa.Candidate
	Scope                                    scope.WorkloadIdentity
	Template, TemplateUID, Server, ServerUID string
}

// ReviewCandidate resolves installed declarations without requiring a running
// server. A specific server selects its effective snapshot and runtime image.
func (rt Runtime) ReviewCandidate(ctx context.Context, cluster, namespace, template, server string) (sa.Candidate, error) {
	selected, err := rt.ReviewTemplate(ctx, cluster, namespace, template, server)
	return selected.Candidate, err
}

// ReviewTemplate captures the candidate and both runtime UIDs in one lookup.
// A pinned server may predate the current same-name catalog installation.
func (rt Runtime) ReviewTemplate(ctx context.Context, cluster, namespace, template, server string) (TemplateSelection, error) {
	if server != "" {
		s, err := rt.Resolve(ctx, cluster, namespace, server)
		if err != nil {
			return TemplateSelection{}, err
		}
		name, _, _ := unstructured.NestedString(s.Object.Object, "spec", "templateRef", "name")
		if name != template || s.Candidate.Identity == "" || s.templateUID == "" {
			return TemplateSelection{}, db.ErrAccessConflict
		}
		t := s.Target
		return TemplateSelection{Candidate: s.Candidate,
			Scope:    scope.WorkloadIdentity{Cluster: t.Cluster, RegistrationUID: t.RegistrationUID, Namespace: t.Namespace, NamespaceUID: t.NamespaceUID},
			Template: name, TemplateUID: s.templateUID, Server: t.Name, ServerUID: t.UID}, nil
	}
	def, selected, err := rt.installedTemplate(ctx, cluster, template, "")
	if err != nil {
		return TemplateSelection{}, err
	}
	if !def.Reviewable {
		return TemplateSelection{}, db.ErrAccessConflict
	}
	return selected, nil
}

// InstalledTemplate resolves verified origins even for installations with no
// running servers. A list caller pins the UID it enumerated across the lookup.
func (rt Runtime) InstalledTemplate(ctx context.Context, cluster, template, expectedUID string) (kube.AccessTemplate, error) {
	def, _, err := rt.installedTemplate(ctx, cluster, template, expectedUID)
	return def, err
}

func (rt Runtime) installedTemplate(ctx context.Context, cluster, template, expectedUID string) (kube.AccessTemplate, TemplateSelection, error) {
	if rt.Registry == nil || template == "" {
		return kube.AccessTemplate{}, TemplateSelection{}, db.ErrAccessConflict
	}
	identity, err := rt.Registry.ResolveWorkloadScope(ctx, cluster, "*")
	if err != nil {
		return kube.AccessTemplate{}, TemplateSelection{}, err
	}
	k, ok := rt.Registry.Get(cluster)
	if !ok || k == nil || k.Dynamic == nil {
		return kube.AccessTemplate{}, TemplateSelection{}, db.ErrAccessConflict
	}
	tmpl, err := k.Dynamic.Resource(kube.GVRs["templates"]).Get(ctx, template, metav1.GetOptions{})
	if err != nil {
		return kube.AccessTemplate{}, TemplateSelection{}, err
	}
	if tmpl == nil || tmpl.GetUID() == "" || tmpl.GetName() != template || tmpl.GetNamespace() != "" || tmpl.GetDeletionTimestamp() != nil || expectedUID != "" && string(tmpl.GetUID()) != expectedUID {
		return kube.AccessTemplate{}, TemplateSelection{}, db.ErrAccessConflict
	}
	spec, _, _ := unstructured.NestedMap(tmpl.Object, "spec")
	image, path := effectiveRuntime(&unstructured.Unstructured{Object: map[string]any{}}, spec)
	def, err := kube.ResolveAccessTemplate(ctx, k, rt.OperatorNamespace, identity.RegistrationUID, tmpl, image, path)
	if err != nil {
		// An installation that claims an unverifiable origin must be reviewed
		// again once its proof and admitted template agree.
		return kube.AccessTemplate{}, TemplateSelection{}, fmt.Errorf("%w: %w", db.ErrAccessConflict, err)
	}
	again, err := rt.Registry.ResolveWorkloadScope(ctx, cluster, "*")
	current, ok := rt.Registry.Get(cluster)
	if err != nil || again != identity || !ok || current != k {
		return kube.AccessTemplate{}, TemplateSelection{}, db.ErrAccessConflict
	}
	return def, TemplateSelection{Candidate: def.Candidate, Scope: identity, Template: template, TemplateUID: string(tmpl.GetUID())}, nil
}

// Inspect rejects a stale inventory item instead of authorizing its replacement.
func (rt Runtime) Inspect(ctx context.Context, cluster, namespace string, obj *unstructured.Unstructured) (Server, error) {
	s, err := rt.CurrentInventory(ctx, cluster, namespace, obj)
	if err == nil && s.Object.GetResourceVersion() != obj.GetResourceVersion() {
		return Server{}, apierrors.NewNotFound(kube.GVRs["servers"].GroupResource(), obj.GetName())
	}
	return s, err
}

// CurrentInventory resolves an inventory UID to its current version. Project
// the returned object so policy and values describe the same server revision.
func (rt Runtime) CurrentInventory(ctx context.Context, cluster, namespace string, obj *unstructured.Unstructured) (Server, error) {
	if obj == nil || obj.GetName() == "" || obj.GetNamespace() != namespace || obj.GetUID() == "" {
		return Server{}, fmt.Errorf("unverified inventory identity")
	}
	s, err := rt.Resolve(ctx, cluster, namespace, obj.GetName())
	if err == nil && s.Target.UID != string(obj.GetUID()) {
		return Server{}, apierrors.NewNotFound(kube.GVRs["servers"].GroupResource(), obj.GetName())
	}
	return s, err
}

// VisibleServerInNamespace scans a consistent, paginated LIST. Only a
// candidate that would disclose the namespace needs a fresh server GET.
func (rt Runtime) VisibleServerInNamespace(ctx context.Context, actor int64, cluster, namespace string) bool {
	return rt.DiscoveryTarget(ctx, actor, cluster, namespace).UID != ""
}

// DiscoveryTarget returns one verified candidate for a final SQL visibility
// check after other namespaces and registrations have been enumerated.
func (rt Runtime) DiscoveryTarget(ctx context.Context, actor int64, cluster, namespace string) Target {
	return rt.findVisibleServer(ctx, actor, cluster, namespace, Snapshot.canViewServer)
}

func (rt Runtime) findVisibleServer(ctx context.Context, actor int64, cluster, namespace string, visible func(Snapshot, context.Context, Server) bool) Target {
	if rt.Registry == nil || rt.Store == nil {
		return Target{}
	}
	id, err := rt.Registry.ResolveWorkloadScope(ctx, cluster, namespace)
	if err != nil {
		return Target{}
	}
	k, ok := rt.Registry.Get(cluster)
	if !ok || k == nil || k.Dynamic == nil {
		return Target{}
	}
	servers := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(namespace)
	opts := metav1.ListOptions{Limit: policyBatchSize}
	visited := make(map[string]bool)
	for {
		list, err := servers.List(ctx, opts)
		if err != nil || list == nil {
			return Target{}
		}
		again, err := rt.Registry.ResolveWorkloadScope(ctx, cluster, namespace)
		current, ok := rt.Registry.Get(cluster)
		if err != nil || again != id || !ok || current != k {
			return Target{}
		}
		candidates, err := rt.discoveryCandidates(ctx, actor, id, list.Items)
		if err != nil {
			return Target{}
		}
		for i := range list.Items {
			obj := &list.Items[i]
			if !discoveryServer(obj, namespace) {
				continue
			}
			if candidates != nil && !candidates[string(obj.GetUID())] {
				continue
			}
			listed := rt.resolveObject(ctx, k, id, obj)
			snap, err := readSnapshot(ctx, rt.Store, actor, listed.Target)
			if err != nil || !visible(snap, ctx, listed) {
				continue
			}
			// Ownership, template or the entire UID may have changed since LIST.
			current, err := rt.CurrentInventory(ctx, cluster, namespace, obj)
			if err != nil || current.Target.RegistrationUID != id.RegistrationUID || current.Target.NamespaceUID != id.NamespaceUID {
				continue
			}
			if currentSnapshot, err := Load(ctx, rt.Store, actor, current.Target); err == nil && visible(currentSnapshot, ctx, current) {
				return current.Target
			}
		}
		next := list.GetContinue()
		if next == "" || visited[next] {
			return Target{}
		}
		visited[next] = true
		opts.Continue = next
	}
}

func effectiveRuntime(obj *unstructured.Unstructured, spec map[string]any) (string, string) {
	dataRoot, _, _ := unstructured.NestedString(obj.Object, "spec", "storage", "mountPath")
	if dataRoot == "" {
		dataRoot, _, _ = unstructured.NestedString(spec, "storage", "mountPath")
	}
	if dataRoot == "" {
		dataRoot = "/data"
	}
	image, _, _ := unstructured.NestedString(obj.Object, "spec", "image")
	version, valid := runtimeVersion(obj, spec)
	if !valid {
		return "", ""
	}
	if image == "" && version != nil {
		image, _ = version["image"].(string)
	}
	if image == "" {
		image, _ = spec["image"].(string)
	}
	return image, dataRoot
}

// Request qualifies a canonical selector from this server's verified runtime.
// Clients cannot override provenance or supply their own definition digest.
func (s Server) Request(action string, selector sa.Selector, operation sa.Operation) Request {
	selector.Template, selector.Definition = "", ""
	a, _ := sa.Lookup(action)
	if s.Target.Template != "" && a.SelectorKind != sa.NoSelector {
		digest, err := sa.BundledDefinition(s.templateSpec, s.image, s.dataRoot, action, selector)
		if err == nil {
			selector.Template = s.Target.Template
			selector.Definition = digest
		}
	}
	return Request{Action: action, Selector: selector, Operation: operation}
}

// Gates supplies credential restrictions and the normal action checks that
// can be decided from this verified server alone. Compound transports add
// their exact destination/path/other-resource checks through Gates.Resolve.
func (s Server) Gates(ctx context.Context) Gates {
	return Gates{
		filePreview: func(snapshot Snapshot) (sa.FilePolicy, bool) {
			return snapshot.FilePolicy(ctx, s, false)
		},
		server: &s,
		Credential: func(r Request) bool {
			if caller, ok := auth.SFTPCallerFromContext(ctx); ok {
				return caller.SessionID != 0 && caller.Cluster == s.Target.Cluster &&
					(r.Action == "server.view" || r.Action == "sftp.connect" || strings.HasPrefix(r.Action, "files."))
			}
			if _, ok := auth.MCPTokenFromContext(ctx); ok {
				if r.Operation.Transport == "MCP" {
					return true
				}
				if r.Operation.Transport != "HTTP" || !strings.HasPrefix(r.Operation.Name, "GET ") {
					return false
				}
				path := strings.ReplaceAll(strings.TrimPrefix(r.Operation.Name, "GET "), "{name}", s.Target.Name)
				return auth.MCPReadRoute(path)
			}
			return auth.UserFromContext(ctx) != nil
		},
		Resolve: func(r Request, a sa.Action) ([]Request, bool) {
			switch a.Check {
			case "module-content-policy":
				return nil, s.contentAvailable(r.Action)
			case "redacted-uid-projection", "redacted-field", "credential-recipient":
				return nil, true
			case "wake-enabled":
				enabled, _, _ := unstructured.NestedBool(s.Object.Object, "spec", "idle", "enabled")
				return nil, enabled
			case "console-transport":
				if s.templateSpec == nil {
					return nil, false
				}
				mode := s.consoleMode()
				if strings.HasSuffix(r.Operation.Name, "/console-pty") {
					return nil, mode == "pty"
				}
				return nil, mode == "rcon"
			case "effective-module-metric", "module-player-projection", "visible-player-projection", "supported-kick", "supported-ban-and-roster-if-live", "supported-unban", "module-allowlist", "reviewed-command-and-effects":
				return s.gameGate(r)
			case "all-changed-fields-and-effects":
				// These typed fields only change the resource named in the
				// projection. Other fields require the adapter's effect plan.
				return nil, (r.Action == "settings.general.edit" && r.Selector.Field == "description") ||
					(r.Action == "settings.networking.edit" && r.Selector.Field == "hostname")
			default:
				return nil, false
			}
		},
	}
}
