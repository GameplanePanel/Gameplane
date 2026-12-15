package handlers

import (
	"errors"
	"net/http"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

type destinationTarget struct {
	client  *kube.Client
	id      scope.WorkloadIdentity
	runtime *access.Runtime
}

func (h destinationHandler) target(w http.ResponseWriter, r *http.Request) (destinationTarget, bool) {
	var target destinationTarget
	k, ok := resolveCluster(w, r, h.reg)
	if !ok {
		return target, false
	}
	ns, ok := resolveNS(w, r)
	if !ok {
		return target, false
	}
	if k == nil || k.Typed == nil {
		workloadError(w, r, errScopeChanged)
		return target, false
	}
	cl := scope.RequestedCluster(r)
	target = destinationTarget{client: k, id: scope.WorkloadIdentity{Cluster: cl, Namespace: ns}, runtime: access.RuntimeFrom(r.Context())}
	if target.runtime != nil {
		id, err := h.reg.ResolveWorkloadScope(r.Context(), cl, ns)
		if err != nil || !id.Verified() || target.runtime.Registry != h.reg {
			workloadError(w, r, errScopeChanged)
			return destinationTarget{}, false
		}
		target.id = id
	}
	return target, true
}

// Recheck the subject after the Secret lookup, before returning a
// projection or authorizing a mutation of the concrete destination.
func (d destinationTarget) actor(w http.ResponseWriter, r *http.Request) (*auth.User, bool) {
	if d.runtime == nil {
		return nil, true
	}
	ctx := r.Context()
	cl, ns := d.id.Cluster, d.id.Namespace
	user, err := currentWorkloadActor(ctx, d.runtime, d.client, cl, ns)
	if err != nil {
		workloadError(w, r, err)
		return nil, false
	}
	id, err := d.runtime.Registry.ResolveWorkloadScope(ctx, cl, ns)
	if err != nil || id != d.id {
		workloadError(w, r, errScopeChanged)
		return nil, false
	}
	return user, true
}

func (d destinationTarget) can(u *auth.User, action string) bool {
	return d.runtime == nil || rbac.InfrastructureAllowed(u, d.id.Cluster, d.id.Namespace, action, "destinations:manage")
}

// A nil selection means a full read. A user with only destinations:use
// receives an explicit, possibly empty, exact-UID selection.
func (d destinationTarget) selection(w http.ResponseWriter, r *http.Request) (map[string]bool, bool) {
	user, ok := d.actor(w, r)
	if !ok {
		return nil, false
	}
	cl, ns := d.id.Cluster, d.id.Namespace
	if d.runtime == nil || user.Can("destinations:read", true, cl, ns) {
		return nil, true
	}
	if !user.Can("destinations:use", true, cl, ns) {
		workloadError(w, r, errScopeDenied)
		return nil, false
	}
	choices, err := auth.SelectedFleetTargets(r.Context(), d.runtime.Store.DB, user.ID, d.id, "destinations:use")
	if err != nil {
		workloadError(w, r, err)
		return nil, false
	}
	if choices == nil {
		choices = map[string]bool{}
	}
	return choices, true
}

func (d destinationTarget) active(s *corev1.Secret, name string) bool {
	return isDestination(s) && name != "" && s.Name == name && s.Namespace == d.id.Namespace && s.DeletionTimestamp == nil && (d.runtime == nil || s.UID != "" && s.ResourceVersion != "")
}

// Bind the review to named workload generations even if a restored cluster
// carries the same Kubernetes Secret UID and version as the source.
func (d destinationTarget) version(s *corev1.Secret) string {
	v := credentialVersion(s)
	if d.runtime == nil || v == "" {
		return ""
	}
	hash, _ := policyDigest(struct {
		Scope   scope.WorkloadIdentity
		Version string
	}{d.id, v})
	return strconv.Quote(hash)
}

func (d destinationTarget) view(s *corev1.Secret) destinationView {
	out := project(s)
	out.UID = string(s.UID)
	out.Version = d.version(s)
	return out
}

type destinationCondition struct {
	createOnly bool
	version    string
}

// Unconditional POST retains upsert semantics. The dashboard opts in
// to creation alone or to the exact object previously presented to it.
func destinationConditions(r *http.Request) (destinationCondition, error) {
	var c destinationCondition
	none, match := r.Header.Values("If-None-Match"), r.Header.Values("If-Match")
	if len(none) > 0 {
		if r.Method != http.MethodPost || len(none) != 1 || none[0] != "*" || len(match) != 0 {
			return c, errCredentialPrecondition
		}
		c.createOnly = true
	}
	if len(match) > 0 {
		if len(match) != 1 || len(match[0]) != 66 || match[0][0] != '"' || match[0][65] != '"' {
			return c, errCredentialPrecondition
		}
		c.version = match[0]
	}
	return c, nil
}

func (d destinationTarget) matches(w http.ResponseWriter, r *http.Request, c destinationCondition, s *corev1.Secret, err error) bool {
	if c.createOnly || c.version != "" && (apierrors.IsNotFound(err) || err == nil && c.version != d.version(s)) {
		writeCredentialError(w, r, errCredentialPrecondition)
		return false
	}
	if err != nil {
		writeDestinationError(w, r, err)
		return false
	}
	return true
}

// Secret validation errors may contain the rejected object, including
// provider credentials that the caller did not supply.
func writeDestinationError(w http.ResponseWriter, r *http.Request, err error) {
	if apierrors.IsInvalid(err) {
		httperr.WriteCode(w, r, http.StatusUnprocessableEntity, errors.New("invalid backup destination"))
		return
	}
	httperr.Write(w, r, err)
}
