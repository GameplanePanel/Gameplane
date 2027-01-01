package handlers

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	serverpolicy "github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

const (
	fleetMaxItems     = 2000
	fleetPageSize     = 200
	fleetPageLimit    = (fleetMaxItems + fleetPageSize - 1) / fleetPageSize
	fleetMaxScopes    = 128
	fleetMaxScan      = 10000
	fleetWorkers      = 4
	fleetTimeout      = 10 * time.Second
	fleetScopeTimeout = 5 * time.Second
)

// MountFleet exposes authenticated, permission-filtered reads across clusters.
// Mutations continue through the existing explicitly targeted resource routes.
func MountFleet(r chi.Router, reg *kube.Registry, store *db.Store) {
	h := fleetHandler{reg: reg, store: store}
	limit := auth.NewFleetReadLimiter().UserMiddleware
	for _, kind := range []string{"servers", "backups", "schedules", "restores"} {
		r.With(limit).Get("/fleet/"+kind, h.resources(kind))
	}
	r.With(limit).Get("/fleet/inventory", h.inventory)
	r.With(limit).Get("/fleet/placements", h.placements)
	r.Get("/servers/{name}/access", h.serverAccess)
}

type fleetHandler struct {
	reg   *kube.Registry
	store *db.Store
}

type fleetTarget struct {
	Cluster   string `json:"cluster"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	UID       string `json:"uid"`
}

type fleetServerAccess struct {
	Power          *[]string `json:"power,omitempty"`
	Recovery       *[]string `json:"recovery,omitempty"`
	CanWrite       bool      `json:"canWrite"`
	CanControl     bool      `json:"canControl"`
	CanConsole     bool      `json:"canConsole"`
	CanViewMembers bool      `json:"canViewMembers"`
	CanDelete      bool      `json:"canDelete"`
	IsOwner        bool      `json:"isOwner"`
	IsCollaborator bool      `json:"isCollaborator"` // Retired response field. Always false.
}

type fleetResource struct {
	Target      fleetTarget               `json:"target"`
	Resource    unstructured.Unstructured `json:"resource"`
	Permissions []string                  `json:"permissions"`
	Access      *fleetServerAccess        `json:"access,omitempty"`
}

type fleetInventory struct {
	Cluster string       `json:"cluster"`
	Name    string       `json:"name"`
	View    clusterView  `json:"view"`
	Stats   clusterStats `json:"stats"`
}

type fleetPlacement struct {
	Cluster          string                      `json:"cluster"`
	Namespace        string                      `json:"namespace"`
	Templates        []unstructured.Unstructured `json:"templates"`
	TemplatesLimited bool                        `json:"templatesLimited"`
	SecurityFields   []string                    `json:"securityFields"`
}

type fleetIssue struct {
	Cluster   string `json:"cluster"`
	Namespace string `json:"namespace,omitempty"`
	Code      string `json:"code"`
	Message   string `json:"message"`
}

type fleetResult[T any] struct {
	Items         []T              `json:"items"`
	Partial       bool             `json:"partial"`
	Issues        []fleetIssue     `json:"issues"`
	TotalReturned int              `json:"totalReturned"`
	Scopes        []fleetScopeView `json:"scopes,omitempty"`
}

type fleetScopeView struct {
	Cluster   string `json:"cluster"`
	Namespace string `json:"namespace,omitempty"`
}

func finishFleetScopes[T any](out *fleetResult[T]) {
	seen := make(map[fleetScopeView]bool, len(out.Scopes))
	unique := make([]fleetScopeView, 0, len(out.Scopes))
	for _, item := range out.Scopes {
		if !seen[item] {
			seen[item] = true
			unique = append(unique, item)
		}
	}
	sort.Slice(unique, func(i, j int) bool {
		if unique[i].Cluster != unique[j].Cluster {
			return unique[i].Cluster < unique[j].Cluster
		}
		return unique[i].Namespace < unique[j].Namespace
	})
	if len(unique) > fleetMaxItems {
		unique = unique[:fleetMaxItems]
		out.Partial = true
		out.Issues = append(out.Issues, *fleetSafeIssue("", "", "limit"))
	}
	out.Scopes = unique
}

type fleetFilter struct {
	cluster   string
	namespace string
	limit     int
}

func (f fleetFilter) namespaces(all []string) []string {
	if f.namespace == "" {
		return all
	}
	if slices.Contains(all, f.namespace) {
		return []string{f.namespace}
	}
	return nil
}

func parseFleetFilter(req *http.Request) (fleetFilter, error) {
	q, err := url.ParseQuery(req.URL.RawQuery)
	if err != nil {
		return fleetFilter{}, errors.New("invalid fleet filters")
	}
	f := fleetFilter{cluster: strings.TrimSpace(q.Get("cluster")), namespace: strings.TrimSpace(q.Get("namespace")), limit: fleetMaxItems}
	for _, key := range []string{"cluster", "namespace", "limit"} {
		if len(q[key]) > 1 {
			return f, errors.New("filters must have one value")
		}
	}
	if f.cluster != "" && !dnsLabelRE.MatchString(f.cluster) {
		return f, errors.New("cluster must be an exact cluster ID")
	}
	if f.namespace != "" && !scope.Allowed(f.namespace) {
		return f, scope.ErrForbiddenNamespace
	}
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > fleetMaxItems {
			return f, errors.New("limit must be between 1 and 2000")
		}
		f.limit = n
	}
	return f, nil
}

type fleetCluster struct {
	id           string
	name         string
	k            *kube.Client
	registration string
}

func (c fleetCluster) matches(read *collectionRead) bool {
	return read != nil && (c.registration == "" || c.registration == read.id.RegistrationUID)
}

func fleetRegistrations(ctx context.Context, storage kube.ClusterStore, filter string) ([]*unstructured.Unstructured, bool, error) {
	if filter != "" {
		row, err := storage.Get(ctx, filter, metav1.GetOptions{})
		if err != nil {
			return nil, false, err
		}
		if row == nil || row.GetName() != filter || row.GetNamespace() != "" {
			return nil, false, errors.New("registration identity mismatch")
		}
		return []*unstructured.Unstructured{row}, false, nil
	}
	var rows []*unstructured.Unstructured
	complete, err := walkRegistrations(ctx, storage, func(row *unstructured.Unstructured) bool {
		if len(rows) == fleetMaxItems {
			return false
		}
		if row.GetName() != "" && row.GetName() != "*" && row.GetNamespace() == "" {
			rows = append(rows, row)
		}
		return true
	})
	if err != nil {
		return nil, false, err
	}
	return rows, !complete, nil
}

// If a collection LIST is incomplete, cached clients can still be used
// after independently verifying each registration. This includes standalone
// panels, where the registration store is separate from workload clients.
func (h fleetHandler) verifiedCached(ctx context.Context, byID map[string]fleetCluster) {
	ids := h.reg.IDs()
	ids = ids[:min(len(ids), fleetMaxItems)]
	rows := make([]fleetCluster, len(ids))
	fleetParallel(len(rows), func(i int) {
		id := ids[i]
		if id == h.reg.DefaultID() {
			return
		}
		k, _ := h.reg.Get(id)
		target, err := h.reg.ResolveWorkloadScope(ctx, id, "*")
		current, _ := h.reg.Get(id)
		if err == nil && target.Verified() && k != nil && current == k {
			rows[i] = fleetCluster{id: id, name: id, k: k, registration: target.RegistrationUID}
		}
	})
	for _, row := range rows {
		if row.id != "" {
			byID[row.id] = row
		}
	}
}

// candidates includes persisted registrations even when their clients failed
// to load. Never expose this unfiltered list or raw discovery errors to callers.
func (h fleetHandler) candidates(ctx context.Context, filter string) ([]fleetCluster, []fleetIssue) {
	byID := map[string]fleetCluster{}
	if k := h.reg.Default(); k != nil {
		id := h.reg.DefaultID()
		byID[id] = fleetCluster{id: id, name: id, k: k}
	}
	issues := make([]fleetIssue, 0)
	home := h.reg.Management()
	applyRegistration := func(obj *unstructured.Unstructured) {
		id := obj.GetName()
		if id == h.reg.DefaultID() || obj.GetUID() == "" {
			return
		}
		if obj.GetDeletionTimestamp() != nil {
			delete(byID, id)
			return
		}
		k, _ := h.reg.Get(id)
		name, _, _ := unstructured.NestedString(obj.Object, "spec", "displayName")
		if name == "" {
			name = id
		}
		byID[id] = fleetCluster{id: id, name: name, k: k, registration: string(obj.GetUID())}
	}
	// The local registration is intrinsic; its explicit filter does not
	// depend on discovering unrelated remote registrations.
	if filter != h.reg.DefaultID() && (home == nil || home.Clusters() == nil) {
		issues = append(issues, fleetIssue{Code: "unavailable", Message: "Cluster discovery is incomplete"})
	} else if filter != h.reg.DefaultID() {
		ctx, cancel := context.WithTimeout(ctx, fleetScopeTimeout)
		defer cancel()
		rows, limited, err := fleetRegistrations(ctx, home.Clusters(), filter)
		if home != h.reg.Management() {
			err = errors.New("registration backend changed")
		}
		if err != nil && !apierrors.IsNotFound(err) {
			if filter == "" && home == h.reg.Management() {
				h.verifiedCached(ctx, byID)
			} else {
				delete(byID, filter)
			}
			issues = append(issues, fleetIssue{Code: "unavailable", Message: "Cluster discovery is incomplete"})
		} else if err == nil {
			if limited {
				issues = append(issues, fleetIssue{Code: "limit", Message: "Cluster discovery reached its limit; narrow the filter"})
			}
			for _, row := range rows {
				applyRegistration(row)
			}
		}
	}
	out := make([]fleetCluster, 0, len(byID))
	for id, c := range byID {
		if filter == "" || id == filter {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out, issues
}

func fleetReadPermission(kind string) string {
	if kind == "restores" {
		return "backups:read"
	}
	return kind + ":read"
}

type fleetScope struct {
	cluster   fleetCluster
	namespace string
	granted   bool
}

type fleetScopeResult struct {
	read       *collectionRead
	verified   bool
	items      []fleetResource
	issue      *fleetIssue
	partial    bool
	incomplete map[string]bool
	// unverified: the caller may read this scope, but its cluster did not
	// confirm its identity, so none of its rows can be returned.
	unverified bool
}

func (h fleetHandler) resources(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		u, f, ok := h.start(w, req)
		if !ok {
			return
		}
		ctx, verificationCtx, policyCtx, cancel := newFleetWindow(req.Context())
		defer cancel()
		clusters, discoveryIssues := h.candidates(ctx, f.cluster)
		out := fleetResult[fleetResource]{Items: make([]fleetResource, 0), Issues: discoveryIssues, Partial: len(discoveryIssues) > 0}
		namespaces := append([]string(nil), scope.AllowedNamespaces...)
		sort.Strings(namespaces)
		namespaces = compactStrings(namespaces)
		scopes := make([]fleetScope, 0)
		for _, c := range clusters {
			for _, ns := range namespaces {
				if f.namespace != "" && ns != f.namespace {
					continue
				}
				// Individual grants can make one server or recovery visible
				// without granting collection-wide discovery.
				granted := fleetCollectionVisible(u, kind, c.id, ns)
				scopes = append(scopes, fleetScope{cluster: c, namespace: ns, granted: granted})
			}
		}
		missing := h.missingGrants(ctx, u, clusters, f.namespaces(namespaces), func(u *auth.User, cl, ns string) bool {
			return fleetCollectionVisible(u, kind, cl, ns)
		})
		// Spend bounded work on explicit grants before ownership-only scans.
		sort.SliceStable(scopes, func(i, j int) bool { return scopes[i].granted && !scopes[j].granted })
		if len(scopes) > fleetMaxScopes {
			scopes = scopes[:fleetMaxScopes]
			out.Partial = true
			out.Issues = append(out.Issues, fleetIssue{Code: "limit", Message: "Scope limit reached; narrow the cluster or namespace filter"})
		}
		results := make([]fleetScopeResult, len(scopes))
		var scanBudget atomic.Int64
		scanBudget.Store(fleetMaxScan)
		fleetParallel(len(scopes), func(i int) {
			results[i] = h.readScope(ctx, u, kind, scopes[i], &scanBudget)
		})
		reads := make([]*collectionRead, len(results))
		for i := range results {
			reads[i] = results[i].read
		}
		unread := missing()
		actors := out.currentFleetCollections(ctx, verificationCtx, policyCtx, reads)
		if unread {
			out.reportUnverified()
		}
		for i := range results {
			// Rows the caller can see count as well as a grant: both prove access.
			if results[i].unverified || results[i].read.lost() && (scopes[i].granted || len(results[i].items) > 0) {
				out.reportUnverified()
			}
			results[i].refresh(actors[results[i].read], kind)
		}
		for i, result := range results {
			if result.verified {
				out.Scopes = append(out.Scopes, fleetScopeView{Cluster: scopes[i].cluster.id, Namespace: scopes[i].namespace})
			}
			out.Items = append(out.Items, result.items...)
			for _, item := range result.items {
				out.Scopes = append(out.Scopes, fleetScopeView{Cluster: item.Target.Cluster, Namespace: item.Target.Namespace})
			}
			out.Partial = out.Partial || result.partial
			if result.issue != nil {
				out.Issues = append(out.Issues, *result.issue)
			}
		}
		out.hideUnknown(f)
		finishFleetScopes(&out)
		sort.Slice(out.Items, func(i, j int) bool {
			a, b := out.Items[i].Target, out.Items[j].Target
			if a.Cluster != b.Cluster {
				return a.Cluster < b.Cluster
			}
			if a.Namespace != b.Namespace {
				return a.Namespace < b.Namespace
			}
			return a.Name < b.Name
		})
		if len(out.Items) > f.limit {
			out.Items = out.Items[:f.limit]
			out.Partial = true
			out.Issues = append(out.Issues, fleetIssue{Code: "limit", Message: "Result limit reached; narrow the cluster or namespace filter"})
		}
		out.TotalReturned = len(out.Items)
		writeJSON(w, out)
	}
}

func (h fleetHandler) runtime(ctx context.Context) *serverpolicy.Runtime {
	return mountedAccessRuntime(ctx, h.reg, h.store)
}

func (h fleetHandler) start(w http.ResponseWriter, req *http.Request) (*auth.User, fleetFilter, bool) {
	if !collectionAuthorized(w, req, h.reg, h.store) {
		return nil, fleetFilter{}, false
	}
	f, err := parseFleetFilter(req)
	if err != nil {
		httperr.WriteCode(w, req, http.StatusBadRequest, err)
		return nil, f, false
	}
	return auth.UserFromContext(req.Context()), f, true
}

func (h fleetHandler) readScope(ctx context.Context, u *auth.User, kind string, s fleetScope, budget *atomic.Int64) fleetScopeResult {
	out := fleetScopeResult{}
	fail := func(code string) fleetScopeResult {
		out.partial = true
		// An owner-only scan must not disclose unrelated registrations.
		if s.granted || len(out.items) > 0 {
			out.issue = fleetSafeIssue(s.cluster.id, s.namespace, code)
		}
		return out
	}
	rt := h.runtime(ctx)
	if rt == nil || u != auth.UserFromContext(ctx) || !workloadClientReady(s.cluster.k) ||
		kind != "servers" && serverpolicy.RecoveryKind(kind) == "" {
		out.unverified = s.granted
		return fail("unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, fleetScopeTimeout)
	defer cancel()
	var absent bool
	out.read, absent = verifyTypedCollection(ctx, rt, s.cluster.k, s.cluster.id, s.namespace)
	if !s.cluster.matches(out.read) {
		out.read = nil
		out.unverified = s.granted && !absent
		return fail("unavailable")
	}
	var refs []serverpolicy.InventoryRef
	code := scanFleetScope(ctx, s, kind, budget, func(obj *unstructured.Unstructured) {
		if kind == "servers" {
			refs = append(refs, serverpolicy.ListedServer(obj))
			return
		}
		projected, ok := projectListedRecovery(ctx, rt, s.cluster.k, u.ID, s.cluster.id, s.namespace, kind, obj, "/fleet/"+kind, out.read)
		if ok {
			out.appendResource(s, projected, nil)
		}
	})
	if len(refs) > 0 {
		views, err := rt.FleetInventoryViews(ctx, out.read.pin, out.read.id, refs, fleetPageSize, fleetPageLimit)
		for i := range refs {
			b, visible := views[i]
			if !visible || !out.read.record(b.Server.Object, b.Snapshot) {
				continue
			}
			if b.Server.InventoryIncomplete() {
				if out.incomplete == nil {
					out.incomplete = make(map[string]bool)
				}
				out.incomplete[b.Server.Target.UID] = true
			}
			permissions := effectiveFleetAccess(ctx, b)
			actions := recoveryCreateActions(ctx, b)
			permissions.Recovery = &actions
			out.appendResource(s, projectCurrentServer(ctx, b), &permissions)
		}
		if err != nil {
			return fail(fleetErrorCode(err))
		}
	}
	if code != "" {
		return fail(code)
	}
	return out
}

func (out *fleetScopeResult) appendResource(s fleetScope, obj *unstructured.Unstructured, access *fleetServerAccess) {
	out.items = append(out.items, fleetResource{Target: fleetTarget{
		Cluster: s.cluster.id, Namespace: s.namespace, Name: obj.GetName(), UID: string(obj.GetUID()),
	}, Resource: *obj, Access: access})
}

// Keep enumeration and verification on independent cursors. A failed later
// page still allows the previously seen rows to be verified before handoff.
func scanFleetScope(ctx context.Context, s fleetScope, kind string, budget *atomic.Int64, visit func(*unstructured.Unstructured)) string {
	continuation := ""
	tokens := map[string]bool{}
	seen := map[string]bool{}
	for scanned := 0; ; {
		if ctx.Err() != nil {
			return "unavailable"
		}
		if len(tokens) >= fleetPageLimit || scanned >= fleetMaxItems || !reserveFleetPage(budget) {
			return "limit"
		}
		list, err := s.cluster.k.Dynamic.Resource(kube.GVRs[kind]).Namespace(s.namespace).
			List(ctx, metav1.ListOptions{Limit: fleetPageSize, Continue: continuation})
		if err != nil || list == nil {
			return fleetErrorCode(err)
		}
		if len(list.Items) < fleetPageSize {
			budget.Add(int64(fleetPageSize - len(list.Items)))
		}
		for i := range min(len(list.Items), fleetPageSize) {
			if scanned >= fleetMaxItems {
				return "limit"
			}
			scanned++
			obj := list.Items[i]
			// Never trust a malformed upstream list to cross namespace bounds.
			if obj.GetNamespace() != s.namespace {
				continue
			}
			if seen[obj.GetName()] {
				continue
			}
			seen[obj.GetName()] = true
			visit(&obj)
		}
		if len(list.Items) > fleetPageSize || unfinishedPage(list) {
			return "limit"
		}
		if list.GetContinue() == "" {
			return ""
		}
		if tokens[list.GetContinue()] {
			return "limit"
		}
		continuation = list.GetContinue()
		tokens[continuation] = true
	}
}

func reserveFleetPage(budget *atomic.Int64) bool {
	for {
		remaining := budget.Load()
		if remaining < fleetPageSize {
			return false
		}
		if budget.CompareAndSwap(remaining, remaining-fleetPageSize) {
			return true
		}
	}
}

func fleetErrorCode(err error) string {
	if errors.Is(err, serverpolicy.ErrInventoryLimit) {
		return "limit"
	}
	if apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err) {
		return "forbidden"
	}
	return "unavailable"
}

func fleetSafeIssue(cluster, namespace, code string) *fleetIssue {
	message := "Inventory is unavailable for this scope"
	if code == "forbidden" {
		message = "The cluster connection cannot read this inventory"
	}
	if code == "limit" {
		message = "Inventory limit reached; narrow the filter"
	}
	return &fleetIssue{Cluster: cluster, Namespace: namespace, Code: code, Message: message}
}

func fleetParallel(n int, work func(int)) {
	jobs := make(chan int, n)
	for i := 0; i < n; i++ {
		jobs <- i
	}
	close(jobs)
	var workers sync.WaitGroup
	for i := 0; i < min(n, fleetWorkers); i++ {
		workers.Go(func() {
			for job := range jobs {
				work(job)
			}
		})
	}
	workers.Wait()
}

func compactStrings(items []string) []string {
	out := items[:0]
	for _, item := range items {
		if len(out) == 0 || out[len(out)-1] != item {
			out = append(out, item)
		}
	}
	return out
}

// inventory requires exact cluster-wide inventory grants. Server ownership or
// namespace roles never authorize nodes, volumes, or cluster health metadata.
func (h fleetHandler) inventory(w http.ResponseWriter, req *http.Request) {
	u, f, ok := h.start(w, req)
	if !ok {
		return
	}
	if f.namespace != "" {
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("inventory has no namespace filter"))
		return
	}
	ctx, verificationCtx, policyCtx, cancel := newFleetWindow(req.Context())
	defer cancel()
	clusters, issues := h.candidates(ctx, f.cluster)
	rt := serverpolicy.RuntimeFrom(ctx)
	allowed := make([]fleetCluster, 0)
	for _, c := range clusters {
		if u.InventoryOn(c.id).Allows("/fleet/inventory") {
			allowed = append(allowed, c)
		}
	}
	out := fleetResult[any]{Items: []any{}, Issues: issues, Partial: len(issues) > 0}
	if len(allowed) > min(f.limit, fleetMaxScopes) {
		allowed = allowed[:min(f.limit, fleetMaxScopes)]
		out.Partial = true
		out.Issues = append(out.Issues, fleetIssue{Code: "limit", Message: "Inventory scope limit reached; narrow the cluster filter"})
	}
	type result struct {
		read       *collectionRead
		verified   bool
		unverified bool // The cluster did not confirm its identity.
		item       any
		issue      *fleetIssue
	}
	missing := h.missingGrants(ctx, u, clusters, []string{"*"}, func(u *auth.User, cl, _ string) bool {
		return u.InventoryOn(cl).Allows("/fleet/inventory")
	})
	results := make([]result, len(allowed))
	fleetParallel(len(allowed), func(i int) {
		c := allowed[i]
		results[i].read = beginTypedCollection(ctx, rt, c.k, c.id, "*")
		if !c.matches(results[i].read) {
			results[i].read, results[i].unverified = nil, true
			return
		}
		policy := u.InventoryOn(c.id)
		if policy.Full {
			item, issue := h.readInventory(ctx, c)
			results[i].issue = issue
			if item != nil {
				results[i].item = item
			}
			return
		}
		if c.k == nil || c.k.Typed == nil {
			results[i].issue = fleetSafeIssue(c.id, "", "unavailable")
			return
		}
		read, cancel := context.WithTimeout(ctx, fleetScopeTimeout)
		defer cancel()
		selected := clusterHandler{reg: h.reg, k: c.k, clusterID: c.id, store: h.store}
		projected, err := selected.inventorySections(read, policy, "/fleet/inventory", fleetMaxItems)
		if err != nil {
			results[i].issue = fleetSafeIssue(c.id, "", fleetErrorCode(err))
			return
		}
		results[i].item = map[string]any{"cluster": c.id, "name": c.name, "view": projected.View, "stats": projected.Stats}
	})
	reads := make([]*collectionRead, len(results))
	for i := range results {
		reads[i] = results[i].read
	}
	unread := missing()
	actors := out.currentFleetCollections(ctx, verificationCtx, policyCtx, reads)
	if unread {
		out.reportUnverified()
	}
	for i := range results {
		cl := allowed[i].id
		live := actors[results[i].read]
		results[i].verified = live != nil && live.InventoryOn(cl) == u.InventoryOn(cl)
	}
	for i, r := range results {
		if r.unverified || r.read.lost() {
			out.reportUnverified()
		}
		if !r.verified {
			continue
		}
		out.Scopes = append(out.Scopes, fleetScopeView{Cluster: allowed[i].id})
		if r.item != nil {
			out.Items = append(out.Items, r.item)
		}
		if r.issue != nil {
			out.Partial = true
			out.Issues = append(out.Issues, *r.issue)
		}
	}
	finishFleetScopes(&out)
	out.hideUnknown(f)
	out.TotalReturned = len(out.Items)
	writeJSON(w, out)
}

func (h fleetHandler) readInventory(ctx context.Context, c fleetCluster) (*fleetInventory, *fleetIssue) {
	if c.k == nil || c.k.Typed == nil {
		return nil, fleetSafeIssue(c.id, "", "unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, fleetScopeTimeout)
	defer cancel()
	nodes, err := c.k.Typed.CoreV1().Nodes().List(ctx, metav1.ListOptions{Limit: fleetMaxItems})
	if err != nil {
		return nil, fleetSafeIssue(c.id, "", fleetErrorCode(err))
	}
	if nodes == nil || incompleteInventory(nodes, len(nodes.Items), fleetMaxItems) {
		return nil, fleetSafeIssue(c.id, "", "limit")
	}
	pvs, err := c.k.Typed.CoreV1().PersistentVolumes().List(ctx, metav1.ListOptions{Limit: fleetMaxItems})
	if err != nil {
		return nil, fleetSafeIssue(c.id, "", fleetErrorCode(err))
	}
	if pvs == nil || incompleteInventory(pvs, len(pvs.Items), fleetMaxItems) {
		return nil, fleetSafeIssue(c.id, "", "limit")
	}
	selected := &clusterHandler{reg: h.reg, k: c.k, clusterID: c.id, store: h.store}
	// Optional metrics get their own short budget. Missing usage stays nil.
	metricsCtx, metricsCancel := context.WithTimeout(ctx, time.Second)
	usage := selected.fetchNodeUsage(metricsCtx)
	metricsCancel()
	name := c.name
	if c.id == h.reg.DefaultID() {
		if configured := selected.clusterName(ctx); configured != "" {
			name = configured
		}
	}
	view := clusterView{Nodes: make([]clusterNode, 0, len(nodes.Items)), Name: name, Total: len(nodes.Items)}
	for i := range nodes.Items {
		n := mapNode(&nodes.Items[i])
		if measured, ok := usage[n.Name]; ok {
			if n.CPU != nil {
				n.CPU.Used = &measured.cpuCores
			}
			if n.Memory != nil {
				n.Memory.Used = &measured.memoryBytes
			}
		}
		if n.Status == "Ready" {
			view.Ready++
		}
		view.Nodes = append(view.Nodes, n)
	}
	// Version is optional in clusterView. Discovery.ServerVersion has no
	// context argument, so fleet reads omit it rather than break their deadline.
	stats, err := resolveStorageInventory(ctx, c.k, nodes.Items, pvs.Items)
	if err != nil {
		return nil, fleetSafeIssue(c.id, "", fleetErrorCode(err))
	}
	return &fleetInventory{Cluster: c.id, Name: name, View: view, Stats: stats}, nil
}

type serverAccessView struct {
	fleetServerAccess
	Target           fleetTarget     `json:"target"`
	Permissions      []string        `json:"permissions"`
	AvailableActions []string        `json:"availableActions"`
	FullSettings     bool            `json:"fullSettings"`
	CanViewSetupLogs bool            `json:"canViewSetupLogs"`
	CanOverrideImage bool            `json:"canOverrideImage"`
	Capture          captureControls `json:"capture"`
}

// Resolve hints against the supplied server revision. Some controls need a
// further read of workload resources, so the caller verifies the result.
func projectServerAccess(req *http.Request, k *kube.Client, live *auth.User, b serverpolicy.Binding) serverAccessView {
	t := b.Server.Target
	access := serverAccessView{
		fleetServerAccess: effectiveFleetAccess(req.Context(), b),
		Target:            fleetTarget{t.Cluster, t.Namespace, t.Name, t.UID},
		Permissions:       fleetPermissions(live, t.Cluster, t.Namespace),
		AvailableActions:  detailActions(req, b),
		FullSettings:      b.Snapshot.FullBaselineRead() && b.Snapshot.HasFleet("servers:write"),
		Capture:           workloadCaptureControls(req.Context(), k, live, b),
	}
	// A Block can withdraw setup output without removing game history.
	access.CanViewSetupLogs = b.Snapshot.FullBaselineRead() && slices.Contains(access.AvailableActions, "logs.history")
	access.CanOverrideImage = access.FullSettings && isPanelSession(req.Context()) && live.Can("*", true, t.Cluster, t.Namespace) && contentSelectionSafe(b, sa.PackAlias|sa.IDAlias)
	if _, mcp := auth.MCPTokenFromContext(req.Context()); mcp {
		access.FullSettings, access.CanWrite, access.CanDelete = false, false, false
	}
	return access
}

func (h fleetHandler) serverAccess(w http.ResponseWriter, req *http.Request) {
	if !collectionAuthorized(w, req, h.reg, h.store) {
		return
	}
	rt := h.runtime(req.Context())
	k, ok := resolveAccessCluster(w, req, h.reg)
	if !ok {
		return
	}
	ns, ok := resolveNS(w, req)
	if !ok {
		return
	}
	cl := scope.RequestedCluster(req)
	name := chi.URLParam(req, "name")
	b, bound := boundWorkload(req, h.reg, k, ns, name)
	if !bound || b.Revalidate == nil || b.ReadCurrent == nil {
		http.NotFound(w, req)
		return
	}
	live, err := currentWorkloadActor(req.Context(), rt, k, cl, ns)
	if err != nil {
		http.NotFound(w, req)
		return
	}
	// The operator stamps node placement and template annotations during
	// startup and restarts. Discard the preview and project again on the
	// rechecked object if only metadata changed. Never retry a failed read,
	// a different credential, policy, UID, owner or server specification.
	readCurrent := b.ReadCurrent
	for range 3 {
		view := projectServerAccess(req, k, live, b)
		current, ok := readCurrent(req.Context())
		if !ok || !auth.RevalidateStreamSession(req.Context()) || !sameSettingsPolicy(b, current) {
			break
		}
		if sameSettingsMetadata(b, current) {
			writeJSON(w, view)
			return
		}
		b = current
	}
	http.NotFound(w, req)
}

func fleetPermissions(u *auth.User, cl, ns string) []string {
	permissions := make([]string, 0)
	for _, group := range rbac.Catalog {
		for _, p := range group.Permissions {
			if p.Namespaced && u.Can(p.Key, true, cl, ns) {
				permissions = append(permissions, p.Key)
			}
		}
	}
	sort.Strings(permissions)
	return permissions
}

func (h fleetHandler) placements(w http.ResponseWriter, req *http.Request) {
	u, f, ok := h.start(w, req)
	if !ok {
		return
	}
	out := fleetResult[fleetPlacement]{Items: make([]fleetPlacement, 0), Issues: make([]fleetIssue, 0)}
	ctx, verificationCtx, policyCtx, cancel := newFleetWindow(req.Context())
	defer cancel()
	clusters, issues := h.candidates(ctx, f.cluster)
	out.Issues, out.Partial = issues, len(issues) > 0
	type eligible struct {
		cluster    fleetCluster
		namespaces []string
	}
	allowed := make([]eligible, 0)
	// Each namespace needs its own identity and selection checks, even if
	// multiple placements share the same cluster and template catalog.
	remainingScopes := fleetMaxScopes
	for _, c := range clusters {
		namespaces := make([]string, 0)
		for _, ns := range scope.AllowedNamespaces {
			if (f.namespace == "" || ns == f.namespace) && rbac.InfrastructureAllowed(u, c.id, ns, "servers:create", "servers:write") {
				namespaces = append(namespaces, ns)
			}
		}
		sort.Strings(namespaces)
		namespaces = compactStrings(namespaces)
		limited := len(namespaces) > remainingScopes
		if limited {
			namespaces = namespaces[:remainingScopes]
		}
		if len(namespaces) > 0 {
			allowed = append(allowed, eligible{c, namespaces})
			remainingScopes -= len(namespaces)
		}
		if limited {
			out.Partial = true
			out.Issues = append(out.Issues, *fleetSafeIssue("", "", "limit"))
			break
		}
	}
	type templatesResult struct {
		selections []*placementSelection
		templates  []unstructured.Unstructured
		code       string
		unverified bool // The cluster did not confirm one of its scopes.
	}
	missing := h.missingGrants(ctx, u, clusters, f.namespaces(scope.AllowedNamespaces), func(u *auth.User, cl, ns string) bool {
		return rbac.InfrastructureAllowed(u, cl, ns, "servers:create", "servers:write")
	})
	results := make([]templatesResult, len(allowed))
	var budget atomic.Int64
	budget.Store(fleetMaxScan)
	fleetParallel(len(allowed), func(i int) {
		c := allowed[i].cluster
		read := beginCollection(ctx, h.runtime(ctx), c.k, c.id, "*")
		if !c.matches(read) {
			results[i].unverified = true
			return
		}
		results[i].templates, results[i].code = h.readTemplates(ctx, read, &budget)
		for _, ns := range allowed[i].namespaces {
			selection, absent := beginPlacement(ctx, read, ns)
			if selection != nil {
				results[i].selections = append(results[i].selections, selection)
			} else if !absent {
				results[i].unverified = true
			}
		}
	})
	var reads []*collectionRead
	for _, result := range results {
		for _, selection := range result.selections {
			reads = append(reads, selection.read)
		}
	}
	unread := missing()
	actors := out.currentFleetCollections(ctx, verificationCtx, policyCtx, reads)
	if unread {
		out.reportUnverified()
	}
	remaining := fleetMaxItems
	for i, placement := range allowed {
		result := results[i]
		if result.unverified {
			out.reportUnverified()
		}
		for _, selection := range result.selections {
			if selection.read.lost() {
				out.reportUnverified()
			}
			ns := selection.read.id.Namespace
			item := selection.project(actors[selection.read], result.templates)
			if item.Cluster == "" {
				// An unverified scope cannot be named in an issue, either.
				continue
			}
			out.Scopes = append(out.Scopes, fleetScopeView{Cluster: item.Cluster, Namespace: ns})
			if result.code != "" {
				out.Partial = true
				out.Issues = append(out.Issues, *fleetSafeIssue(item.Cluster, "", result.code))
				result.code = ""
			}
			if len(item.Templates) == 0 {
				continue
			}
			if len(out.Items) >= f.limit || remaining == 0 {
				out.Partial = true
				out.Issues = append(out.Issues, *fleetSafeIssue("", "", "limit"))
				finishFleetScopes(&out)
				out.TotalReturned = len(out.Items)
				writeJSON(w, out)
				return
			}
			if len(item.Templates) > remaining {
				item.Templates = item.Templates[:remaining]
				out.Partial = true
				out.Issues = append(out.Issues, *fleetSafeIssue(placement.cluster.id, ns, "limit"))
			}
			remaining -= len(item.Templates)
			out.Items = append(out.Items, item)
		}
	}
	finishFleetScopes(&out)
	out.hideUnknown(f)
	out.TotalReturned = len(out.Items)
	writeJSON(w, out)
}

func (h fleetHandler) readTemplates(ctx context.Context, read *collectionRead, budget *atomic.Int64) ([]unstructured.Unstructured, string) {
	items := make([]unstructured.Unstructured, 0)
	if read == nil || h.runtime(ctx) != read.rt || !workloadClientReady(read.k) || !read.pin.Current(h.reg, read.id.Cluster) {
		return items, "unavailable"
	}
	ctx, cancel := context.WithTimeout(ctx, fleetScopeTimeout)
	defer cancel()
	continuation := ""
	tokens := map[string]bool{}
	seen := map[string]bool{}
	for {
		if ctx.Err() != nil {
			return items, "unavailable"
		}
		if len(items) >= fleetMaxItems || !reserveFleetPage(budget) {
			return items, "limit"
		}
		list, err := read.k.Dynamic.Resource(kube.GVRs["templates"]).List(ctx, metav1.ListOptions{Limit: fleetPageSize, Continue: continuation})
		if err != nil || list == nil {
			return items, fleetErrorCode(err)
		}
		if len(list.Items) < fleetPageSize {
			budget.Add(int64(fleetPageSize - len(list.Items)))
		}
		for i := range min(len(list.Items), fleetPageSize) {
			obj := list.Items[i]
			if obj.GetNamespace() == "" && obj.GetName() != "" && obj.GetUID() != "" && obj.GetDeletionTimestamp() == nil && !seen[obj.GetName()] {
				seen[obj.GetName()] = true
				items = append(items, *catalogTemplate(&obj))
			}
		}
		if len(list.Items) > fleetPageSize || unfinishedPage(list) {
			return items, "limit"
		}
		if list.GetContinue() == "" {
			sort.Slice(items, func(i, j int) bool { return items[i].GetName() < items[j].GetName() })
			return items, ""
		}
		if tokens[list.GetContinue()] {
			return items, "limit"
		}
		continuation = list.GetContinue()
		tokens[continuation] = true
	}
}
