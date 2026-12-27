package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// Use the configured control-plane namespace, never a workload filter.
// The historical default applies only to a valid registration.
func securitySettingsNamespace(ctx context.Context, reg *kube.Registry, cl string) (string, error) {
	return securityNamespaceFor(ctx, reg, cl, "")
}

func securityNamespaceFor(ctx context.Context, reg *kube.Registry, cl, uid string) (string, error) {
	if cl == reg.DefaultID() {
		ns := reg.ControlPlaneNamespace()
		if len(validation.IsDNS1123Label(ns)) != 0 {
			return "", errors.New("home control-plane namespace is not configured")
		}
		return ns, nil
	}
	home := reg.Management()
	store := home.Clusters()
	if store == nil {
		return "", errors.New("cluster registrations are unavailable")
	}
	row, err := store.Get(ctx, cl, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("read cluster %s registration: %w", cl, err)
	}
	if home != reg.Management() || row == nil || row.GetName() != cl || row.GetDeletionTimestamp() != nil ||
		row.GetNamespace() != "" || uid != "" && string(row.GetUID()) != uid {
		return "", errors.New("invalid cluster registration")
	}
	ns, _, err := unstructured.NestedString(row.Object, "spec", "controlPlaneNamespace")
	if err != nil || ns != "" && len(validation.IsDNS1123Label(ns)) != 0 {
		return "", errors.New("invalid control-plane namespace")
	}
	if ns == "" {
		ns = defaultRemoteControlPlaneNamespace
	}
	return ns, nil
}

// Pin the selected registration and both clients before reading the switch
// or a slow request body. A namespace change on the same UID also matters.
type rootPolicyTarget struct {
	reg          *kube.Registry
	client, home *kube.Client
	id           scope.WorkloadIdentity
	namespace    string
}

func bindRootPolicy(ctx context.Context, reg *kube.Registry, cl string) (rootPolicyTarget, error) {
	rt := access.RuntimeFrom(ctx)
	if !accessRuntimeReady(rt) || rt.Registry != reg || !isPanelSession(ctx) || auth.UserFromContext(ctx).ID <= 0 || ctx.Err() != nil {
		return rootPolicyTarget{}, errScopeChanged
	}
	k, ok := reg.Get(cl)
	if !ok || !workloadClientReady(k) {
		return rootPolicyTarget{}, errors.New("cluster has no client")
	}
	id, err := reg.ResolveWorkloadScope(ctx, cl, "*")
	if err != nil || !id.Verified() {
		return rootPolicyTarget{}, errScopeChanged
	}
	target := rootPolicyTarget{reg: reg, client: k, home: reg.Management(), id: id}
	ns, err := securityNamespaceFor(ctx, reg, cl, id.RegistrationUID)
	if err != nil {
		return rootPolicyTarget{}, err
	}
	target.namespace = ns
	if current, ok := reg.Get(cl); !ok || current != k || reg.Management() != target.home || ctx.Err() != nil {
		return rootPolicyTarget{}, errScopeChanged
	}
	return target, nil
}

func (t rootPolicyTarget) configMap(ctx context.Context) (*corev1.ConfigMap, error) {
	cm, err := t.client.Typed.CoreV1().ConfigMaps(t.namespace).Get(ctx, securitySettingsConfigMap, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s/%s: %w", t.namespace, securitySettingsConfigMap, err)
	}
	if cm == nil || cm.Name != securitySettingsConfigMap || cm.Namespace != t.namespace || cm.DeletionTimestamp != nil ||
		cm.UID == "" || cm.ResourceVersion == "" {
		return nil, errors.New("unverified root policy ConfigMap")
	}
	return cm, nil
}

// Internal override validation reads the opt-in without granting callers
// visibility of the switch itself.
func securityRootAllowed(ctx context.Context, reg *kube.Registry, cl string) (bool, error) {
	t, err := bindRootPolicy(ctx, reg, cl)
	if err != nil {
		return false, err
	}
	cm, err := t.configMap(ctx)
	if err != nil || cm == nil || cm.Data[securitySettingsKey] != "true" {
		return false, err
	}
	current, err := bindRootPolicy(ctx, reg, cl)
	return err == nil && current == t, err
}

func securitySettingsTarget(w http.ResponseWriter, req *http.Request, reg *kube.Registry) (rootPolicyTarget, bool) {
	cl := scope.RequestedCluster(req)
	if !isPanelSession(req.Context()) || !rbac.CanReadRootPolicy(auth.UserFromContext(req.Context()), cl) {
		return rootPolicyTarget{}, accountDenied(w, req)
	}
	k, ok := resolveAccessCluster(w, req, reg)
	if !ok {
		return rootPolicyTarget{}, false
	}
	t, err := bindRootPolicy(req.Context(), reg, cl)
	if err != nil || t.client != k {
		httperr.WriteCode(w, req, http.StatusBadGateway, errors.New("cluster policy unavailable"))
		return rootPolicyTarget{}, false
	}
	if t.actor(req.Context()) == nil {
		return rootPolicyTarget{}, accountDenied(w, req)
	}
	return t, true
}

func (t rootPolicyTarget) actor(ctx context.Context) *auth.User {
	return t.actorForImpact(ctx, nil)
}

func (t rootPolicyTarget) actorForImpact(ctx context.Context, review *rootImpactReview) *auth.User {
	rt := access.RuntimeFrom(ctx)
	if !accessRuntimeReady(rt) || rt.Registry != t.reg || !t.id.Verified() || !isPanelSession(ctx) || ctx.Err() != nil {
		return nil
	}
	cl := t.id.Cluster
	ns, err := securityNamespaceFor(ctx, t.reg, cl, t.id.RegistrationUID)
	if err != nil || ns != t.namespace || ctx.Err() != nil {
		return nil
	}
	if review != nil {
		review.confirm(ctx)
	}
	user, err := currentWorkloadRead(ctx, rt, t.client, cl, "*", workloadReadCheck{rootPolicy: true, verify: func(id scope.WorkloadIdentity, q db.Reader) error {
		if id != t.id {
			return errScopeChanged
		}
		if review != nil {
			return review.recheck(ctx, q, auth.UserFromContext(ctx).ID)
		}
		return nil
	}})
	current, ok := t.reg.Get(cl)
	if err != nil || !ok || current != t.client || t.home != t.reg.Management() || !rbac.CanReadRootPolicy(user, cl) {
		return nil
	}
	return user
}

// Retain only the rows that passed the initial visibility check. Recheck
// all of them in the same final snapshot as the control-plane authority.
type rootImpactReview struct {
	reads   []*collectionRead
	partial bool
}

func rootImpact(ctx context.Context, rt *access.Runtime, target rootPolicyTarget) *rootImpactReview {
	review := &rootImpactReview{}
	seen := make(map[string]bool)
	for _, ns := range scope.AllowedNamespaces {
		if seen[ns] {
			continue
		}
		seen[ns] = true
		read := beginCollection(ctx, rt, target.client, target.id.Cluster, ns)
		if read == nil || !target.id.Covers(read.id) {
			review.partial = true
			continue
		}
		views, partial := rt.ReviewServerViews(ctx, read.pin, read.id)
		review.partial = review.partial || partial
		for _, view := range views {
			if visibleRootOverride(ctx, view.Server, view.Snapshot) && !read.record(view.Server.Object, view.Snapshot) {
				review.partial = true
			}
		}
		if len(read.rows) != 0 {
			review.reads = append(review.reads, read)
		}
	}
	return review
}

// Keep external lookups out of the policy transaction, including when a
// standalone registration shares the SQLite connection.
func (review *rootImpactReview) confirm(ctx context.Context) {
	for i, read := range review.reads {
		if read.confirm(ctx) == nil {
			review.reads[i] = nil
			review.partial = true
		}
	}
}

func (review *rootImpactReview) result() *rootRestartImpact {
	if review == nil {
		return nil
	}
	impact := &rootRestartImpact{Partial: review.partial}
	for _, read := range review.reads {
		if read == nil || !read.pin.Current(read.rt.Registry, read.id.Cluster) {
			impact.Partial = true
			continue
		}
		for uid := range read.rows {
			if read.visible(uid) {
				impact.VisibleServers++
			}
		}
	}
	return impact
}

func (review *rootImpactReview) recheck(ctx context.Context, q db.Reader, actor int64) error {
	for _, read := range review.reads {
		if read != nil {
			if err := read.recheckPolicy(ctx, q, actor); err != nil {
				return err
			}
		}
	}
	return nil
}

func visibleRootOverride(ctx context.Context, server access.Server, snap access.Snapshot) bool {
	raw, _ := securityOverrideValue(server.Object)
	fields, _ := raw.(map[string]any)
	for _, field := range securityRootMembers {
		value, has := fields[field]
		if !has || !isRootSecuritySetting(field, value) {
			continue
		}
		view := server.Request("settings.security.view", sa.Selector{Field: field}, access.Projection("settings.security.view"))
		if snap.Decide(view, server.Gates(ctx)).Status == access.Permitted {
			return true
		}
	}
	return false
}
