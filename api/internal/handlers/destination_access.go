package handlers

import (
	"errors"
	"net/http"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

type destinationTarget struct {
	client  *kube.Client
	id      scope.WorkloadIdentity
	runtime *access.Runtime
	pin     kube.WorkloadClientPin
	caller  int64
}

func (h destinationHandler) target(w http.ResponseWriter, r *http.Request) (destinationTarget, bool) {
	var target destinationTarget
	ctx := r.Context()
	rt, caller := access.RuntimeFrom(ctx), auth.UserFromContext(ctx)
	_, sftp := auth.SFTPCallerFromContext(ctx)
	if !accessRuntimeReady(rt) || rt.Registry != h.reg || ctx.Err() != nil ||
		caller == nil || caller.ID <= 0 || sftp || r.Method != http.MethodGet && !isPanelSession(ctx) || !scope.ValidTargetQuery(r) {
		accountDenied(w, r)
		return target, false
	}
	if matched, allowed := rbac.InfrastructureRoute(caller, r); !matched || !allowed {
		accountDenied(w, r)
		return target, false
	}
	k, ok := resolveCluster(w, r, h.reg)
	if !ok {
		return target, false
	}
	ns, ok := resolveNS(w, r)
	if !ok {
		return target, false
	}
	cl := scope.RequestedCluster(r)
	pin := h.reg.PinWorkloadClient(cl)
	if k == nil || k.Typed == nil || pin.Client() != k || !pin.Current(h.reg, cl) {
		workloadError(w, r, errScopeChanged)
		return target, false
	}
	id, err := h.reg.ResolveWorkloadScope(ctx, cl, ns)
	if err != nil || !id.Verified() || id.Cluster != cl || id.Namespace != ns {
		workloadError(w, r, errScopeChanged)
		return target, false
	}
	target = destinationTarget{client: k, id: id, runtime: rt, pin: pin, caller: caller.ID}
	_, ok = target.actor(w, r)
	return target, ok
}

func (d destinationTarget) current() bool {
	return accessRuntimeReady(d.runtime) && d.id.Verified() && d.client != nil && d.client.Typed != nil &&
		d.pin.Client() == d.client && d.pin.Current(d.runtime.Registry, d.id.Cluster)
}

// Check before reading any Secrets and again after the lookup. Resolve
// selected UIDs in the same snapshot as the credential and live role.
func (d destinationTarget) authorize(w http.ResponseWriter, r *http.Request, choices *map[string]bool) (*auth.User, bool) {
	ctx := r.Context()
	caller := auth.UserFromContext(ctx)
	if caller == nil || caller.ID != d.caller || access.RuntimeFrom(ctx) != d.runtime || !d.current() {
		accountDenied(w, r)
		return nil, false
	}
	cl, ns := d.id.Cluster, d.id.Namespace
	check := func(id scope.WorkloadIdentity, q db.Reader) error {
		if id != d.id {
			return errScopeChanged
		}
		if choices != nil && caller.Can("destinations:use", true, cl, ns) {
			selected, err := auth.SelectedFleetTargets(ctx, q, d.caller, id, "destinations:use")
			if err != nil {
				return err
			}
			*choices = selected
		}
		return nil
	}
	user, err := currentWorkloadRead(ctx, d.runtime, d.client, cl, ns, workloadReadCheck{verify: check})
	if err != nil {
		workloadError(w, r, err)
		return nil, false
	}
	if matched, allowed := rbac.InfrastructureRoute(user, r); !matched || !allowed || !d.current() {
		workloadError(w, r, errScopeDenied)
		return nil, false
	}
	return user, true
}

func (d destinationTarget) actor(w http.ResponseWriter, r *http.Request) (*auth.User, bool) {
	return d.authorize(w, r, nil)
}

func (d destinationTarget) can(u *auth.User, action string) bool {
	return u != nil && u.ID == d.caller && d.current() && rbac.InfrastructureAllowed(u, d.id.Cluster, d.id.Namespace, action, "destinations:manage")
}

// A nil selection means a full read. A user with only destinations:use
// receives an explicit, possibly empty, exact-UID selection.
func (d destinationTarget) selection(w http.ResponseWriter, r *http.Request) (map[string]bool, bool) {
	var choices map[string]bool
	user, ok := d.authorize(w, r, &choices)
	if !ok {
		return nil, false
	}
	if user.Can("destinations:read", true, d.id.Cluster, d.id.Namespace) {
		return nil, true
	}
	if choices == nil {
		choices = map[string]bool{}
	}
	return choices, true
}

func (d destinationTarget) active(s *corev1.Secret, name string) bool {
	return d.id.Verified() && isDestination(s) && name != "" && s.Name == name && s.Namespace == d.id.Namespace &&
		s.DeletionTimestamp == nil && s.UID != "" && s.ResourceVersion != ""
}

// Bind the review to named workload generations even if a restored cluster
// carries the same Kubernetes Secret UID and version as the source.
func (d destinationTarget) version(s *corev1.Secret) string {
	v := credentialVersion(s)
	if v == "" || !d.current() || !d.active(s, s.Name) {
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
