package handlers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

type discoveredRegistration struct {
	name, uid string
	remote    *unstructured.Unstructured
}

// Discovery and credential cleanup must agree on the full set of live
// references. An empty intermediate page can still have a continuation.
func walkRegistrations(ctx context.Context, storage kube.ClusterStore, visit func(*unstructured.Unstructured) bool) (bool, error) {
	opts := metav1.ListOptions{Limit: 200}
	tokens, names := map[string]bool{}, map[string]bool{}
	var revision string
	for {
		page, err := storage.List(ctx, opts)
		if err != nil {
			if opts.Continue != "" && apierrors.IsNotFound(err) {
				return false, errors.New("registration inventory changed")
			}
			return false, err
		}
		if page == nil || unfinishedPage(page) {
			return false, errors.New("registration inventory incomplete")
		}
		if opts.Continue == "" {
			revision = page.GetResourceVersion()
		} else if page.GetResourceVersion() != revision {
			return false, errors.New("registration inventory changed")
		}
		for i := range page.Items {
			row := &page.Items[i]
			if names[row.GetName()] {
				return false, errors.New("duplicate registration identity")
			}
			names[row.GetName()] = true
			if !visit(row) {
				return false, nil
			}
		}
		opts.Continue = page.GetContinue()
		if opts.Continue == "" {
			return true, nil
		}
		if tokens[opts.Continue] {
			return false, errors.New("registration inventory did not progress")
		}
		tokens[opts.Continue] = true
	}
}

// Enumerate persisted registrations, including disconnected ones. A missing
// optional CRD is the only error that can degrade to local-only discovery.
func (h clustersHandler) registrations(ctx context.Context, rt *access.Runtime) ([]discoveredRegistration, error) {
	var out []discoveredRegistration
	if rt != nil && (rt.Store == nil || rt.Registry != h.reg || h.k != nil && !h.managementCurrent(ctx)) {
		return nil, errScopeDenied
	}
	local := h.reg.DefaultID()
	if h.reg.Default() != nil {
		var uid string
		if rt != nil {
			uid, _ = h.reg.RegistrationUID(ctx, local)
		}
		if rt == nil || uid != "" && uid != rbac.RegistrationCollection {
			out = append(out, discoveredRegistration{name: local, uid: uid})
		}
	}
	if h.k == nil {
		return out, nil
	}
	storage := h.k.Clusters()
	if storage == nil {
		return nil, errors.New("registration storage unavailable")
	}
	var remote []discoveredRegistration
	_, err := walkRegistrations(ctx, storage, func(row *unstructured.Unstructured) bool {
		name, uid := row.GetName(), string(row.GetUID())
		if name == local || name == "" || name == "*" || row.GetNamespace() != "" || row.GetDeletionTimestamp() != nil || rt != nil && (uid == "" || uid == rbac.RegistrationCollection) {
			return true
		}
		remote = append(remote, discoveredRegistration{name, uid, row})
		return true
	})
	if apierrors.IsNotFound(err) {
		return out, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list cluster registrations: %w", err)
	}
	sort.Slice(remote, func(i, j int) bool { return remote[i].name < remote[j].name })
	return append(out, remote...), nil
}

type discoveryPolicy struct {
	user          *auth.User
	registrations rbac.RegistrationPolicy
	sftp          auth.ClusterSFTPPolicy
	direct        map[string]bool
}

func (p discoveryPolicy) visible(row discoveredRegistration) bool {
	return p.registrations.Allows("cluster:registrations:read", row.uid) || p.sftp.CanRead(row.name, row.uid) || p.user.CanDiscoverCluster(row.name) || p.direct[row.name]
}

// Load all rows' rights under one read snapshot, including the specific
// browser or MCP credential which started discovery. A remote SFTP grant
// depends on the registration generation, even if its client is offline.
func readDiscoveryPolicy(ctx context.Context, rt *access.Runtime, actor int64, verified map[scope.WorkloadIdentity]bool, targets []access.Target) (discoveryPolicy, error) {
	var p discoveryPolicy
	opts := &sql.TxOptions{ReadOnly: true}
	if rt.Store.Driver == "postgres" {
		opts.Isolation = sql.LevelRepeatableRead
	}
	tx, err := rt.Store.DB.BeginTx(ctx, opts)
	if err != nil {
		return p, fmt.Errorf("begin cluster discovery: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	current, err := currentScopeActor(ctx, tx, actor, verified)
	if err != nil {
		return p, fmt.Errorf("verify discovery account: %w", err)
	}
	p.registrations, err = rbac.ReadRegistrationPolicy(ctx, tx, actor)
	if err != nil {
		return p, err
	}
	p.sftp, err = auth.ReadClusterSFTPPolicy(ctx, tx, actor)
	if err != nil {
		return p, err
	}
	p.direct = map[string]bool{}
	for _, target := range targets {
		snap, err := access.LoadIn(ctx, tx, actor, target)
		if err != nil {
			return p, fmt.Errorf("recheck discovery membership: %w", err)
		}
		view := access.Request{Action: "server.view", Operation: access.Projection("server.view")}
		p.direct[target.Cluster] = snap.Decide(view, access.Server{Target: target}.Gates(ctx)).Status == access.Permitted
	}
	if err := tx.Commit(); err != nil {
		return p, fmt.Errorf("finish cluster discovery: %w", err)
	}
	auth.AddWorkloadPerms(current.user.Perms, current.grants, verified, rbac.WorkloadPermissionAllowed)
	p.user = current.user
	return p, nil
}

func (h clustersHandler) discovery(ctx context.Context, rt *access.Runtime, caller *auth.User, rows []discoveredRegistration) (discoveryPolicy, error) {
	if rt == nil {
		return discoveryPolicy{user: caller}, nil
	}
	grants, err := auth.ReadWorkloadGrants(ctx, rt.Store.DB, caller.ID)
	if err != nil {
		return discoveryPolicy{}, err
	}
	// Contact a workload only for grants that can affect discovery outside
	// the SFTP service. Never apply a grant to a different listed generation.
	ids := map[string]string{}
	for _, row := range rows {
		ids[row.name] = row.uid
	}
	grants = slices.DeleteFunc(grants, func(g auth.WorkloadGrants) bool {
		return ids[g.Scope.Cluster] != g.Scope.RegistrationUID || !slices.ContainsFunc(g.Permissions, func(key string) bool { return !strings.HasPrefix(key, "sftp:") })
	})
	verified := auth.VerifiedScopes(ctx, h.reg, grants)
	p, err := readDiscoveryPolicy(ctx, rt, caller.ID, verified, nil)
	if err != nil {
		return p, err
	}
	// Only a cluster with no independent discovery duty needs a server scan.
	// Keep the actual UID so later scans cannot preserve withdrawn SQL access.
	var targets []access.Target
	scanned := false
	for _, row := range rows {
		if p.visible(row) {
			continue
		}
		scanned = true
		for _, ns := range scope.AllowedNamespaces {
			target := rt.DiscoveryTarget(ctx, caller.ID, row.name, ns)
			if target.UID != "" && target.RegistrationUID == row.uid {
				targets = append(targets, target)
				break
			}
		}
	}
	if scanned {
		p, err = readDiscoveryPolicy(ctx, rt, caller.ID, verified, targets)
	}
	if h.k != nil && !h.managementCurrent(ctx) {
		return discoveryPolicy{}, errScopeDenied
	}
	return p, err
}
