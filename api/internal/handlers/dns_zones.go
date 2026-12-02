// DNS zones API (spec 046, T041/T042). Every route is admin-only: the rbac
// table gates /dns with the admin wildcard. Each route acts on the cluster named
// by ?cluster= (or the clusters[] list of a create). The rbac middleware checks
// only the permission name, so every target cluster is checked again here for
// a cluster-wide "*" grant.
//
// Credentials are write-only. Responses carry credentialsSet, never values, and
// validation errors name a key, never a value.
//
// Routes (no /api/v1 prefix in this router):
//
//	GET    /dns/zones
//	POST   /dns/zones
//	GET    /dns/zones/{name}
//	PATCH  /dns/zones/{name}
//	DELETE /dns/zones/{name}?keep_records=
//	POST   /dns/zones/{name}/test
//	(records: dns_zone_records.go; import: dns_zone_import.go; zone spec,
//	credentials Secrets and views: dns_zone_model.go)

package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"

	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

const (
	// dnsTestAnnotation is stamped on a DNSZone by POST /test; the DNS hub
	// re-checks the zone when it sees a new value (spec 046 T031).
	dnsTestAnnotation = "gameplane.local/dns-test"
	// dnsDeleteCredentialsAnnotation marks a zone whose credentials Secret the
	// provider manager deletes once the zone is removed (decided 2026-12-01).
	dnsDeleteCredentialsAnnotation = "gameplane.local/dns-delete-credentials"
	// dnsProviderLabel selects provider credential Secrets. The value is the
	// provider name. The domain is the one written in the DNSZone CRD comment
	// (gameplane.io), which the manager reads.
	dnsProviderLabel    = "gameplane.io/dns-credentials"
	dnsDefaultTTL       = 300
	dnsMinTTL           = 60
	dnsMaxTTL           = 86400
	dnsMaxNameservers   = 16
	dnsMaxSecondaries   = 16
	dnsKindProvider     = "Provider"
	dnsKindHosted       = "Hosted"
	dnsStatePending     = "Pending"
	dnsKeepRecordsParam = "keep_records"
	// dnsBodyLimit caps JSON bodies of the zone routes.
	dnsBodyLimit = 1 << 16
)

// errDNSUnavailable marks a cluster the API cannot reach or has no client for (502).
var errDNSUnavailable = errors.New("dns cluster unavailable")

// dnsSOABody mirrors DNSZoneSOA in its JSON form.
type dnsSOABody struct {
	MName   string `json:"mname"`
	RName   string `json:"rname"`
	Refresh int64  `json:"refresh"`
	Retry   int64  `json:"retry"`
	Expire  int64  `json:"expire"`
	Minimum int64  `json:"minimum"`
}

// dnsSecondaryBody mirrors DNSZoneSecondary.
type dnsSecondaryBody struct {
	Address       string `json:"address"`
	TSIGSecretRef string `json:"tsigSecretRef"`
}

// dnsHostedBody mirrors DNSZoneHosted. The same shape is read from and written
// to the DNSZone spec.hosted map.
type dnsHostedBody struct {
	SOA         dnsSOABody         `json:"soa"`
	Nameservers []string           `json:"nameservers"`
	Secondaries []dnsSecondaryBody `json:"secondaries,omitempty"`
}

// dnsZoneView is the response shape of every zone route. Credential values are
// never part of it.
type dnsZoneView struct {
	Name           string         `json:"name"`
	Zone           string         `json:"zone"`
	Kind           string         `json:"kind"`
	Provider       string         `json:"provider,omitempty"`
	State          string         `json:"state"`
	Message        string         `json:"message"`
	LastSyncTime   *string        `json:"lastSyncTime"`
	OwnedRecords   int64          `json:"ownedRecords"`
	CredentialsSet bool           `json:"credentialsSet"`
	DefaultTTL     int64          `json:"defaultTTL"`
	Paused         bool           `json:"paused"`
	Hosted         *dnsHostedBody `json:"hosted,omitempty"`
	Serial         int64          `json:"serial,omitempty"`
	Cluster        string         `json:"cluster"`
}

// dnsZoneCreateBody is the POST /dns/zones request.
type dnsZoneCreateBody struct {
	Zone        string            `json:"zone"`
	Kind        string            `json:"kind"`
	Provider    string            `json:"provider,omitempty"`
	Credentials map[string]string `json:"credentials,omitempty"`
	DefaultTTL  int64             `json:"defaultTTL,omitempty"`
	Hosted      *dnsHostedBody    `json:"hosted,omitempty"`
	Clusters    []string          `json:"clusters,omitempty"`
}

// dnsZonePatchBody is the PATCH /dns/zones/{name} request. Nil fields are unchanged.
type dnsZonePatchBody struct {
	DefaultTTL  *int64            `json:"defaultTTL,omitempty"`
	Credentials map[string]string `json:"credentials,omitempty"`
	Hosted      *dnsHostedBody    `json:"hosted,omitempty"`
	Paused      *bool             `json:"paused,omitempty"`
}

// dnsZoneClusterView is one cluster's result of a multi-cluster create.
type dnsZoneClusterView struct {
	Cluster string      `json:"cluster"`
	Zone    dnsZoneView `json:"zone"`
}

// dnsZoneList is the GET /dns/zones response.
type dnsZoneList struct {
	Items []dnsZoneView `json:"items"`
}

// dnsZonesCreated is the multi-cluster POST response.
type dnsZonesCreated struct {
	Items []dnsZoneClusterView `json:"items"`
}

// dnsZonesHandler serves the /dns/zones routes.
type dnsZonesHandler struct {
	reg *kube.Registry
}

// MountDNS wires the DNS zone routes (spec 046). The records and import routes
// sit under /dns/zones/{name} as well.
func MountDNS(r chi.Router, reg *kube.Registry) {
	h := dnsZonesHandler{reg: reg}
	r.Route("/dns", func(r chi.Router) {
		r.Route("/zones", func(r chi.Router) {
			r.Get("/", h.list)
			r.Post("/", h.create)
			r.Route("/{name}", func(r chi.Router) {
				r.Get("/", h.get)
				r.Patch("/", h.update)
				r.Delete("/", h.remove)
				r.Post("/test", h.test)
				h.mountRecords(r)
			})
		})
	})
}

// dnsRequestTarget validates ?cluster= and returns the checked target.
func dnsRequestTarget(w http.ResponseWriter, req *http.Request, reg *kube.Registry) (dnsTarget, bool) {
	if _, ok := resolveCluster(w, req, reg); !ok {
		return dnsTarget{}, false
	}
	t, err := dnsTargetFor(req, reg, scope.RequestedCluster(req))
	if err != nil {
		writeDNSErr(w, req, err)
		return dnsTarget{}, false
	}
	return t, true
}

// dnsTarget is one cluster a DNS request acts on.
type dnsTarget struct {
	id     string
	client *kube.Client
	// ns is the control-plane namespace. It holds the Admin DNSRecordSet.
	ns string
	// secretNS holds DNS Secrets and nothing else (OD-10): a DNS manager can
	// read every Secret of the namespace it reads credentials from. On a
	// target from dnsTargetFor it is the hosted zones' TSIG namespace; on a
	// target from forProvider it is that provider's credentials namespace.
	secretNS string
}

// dnsSecretNamespace is the namespace of the hosted zones' TSIG Secrets of a
// cluster whose control-plane namespace is ns, which only the zone manager
// reads. The chart creates it under the same name.
func dnsSecretNamespace(ns string) string { return ns + "-dns" }

// dnsProviderSecretNamespace is the namespace of one DNS provider's credential
// Secrets (review 3, F14): each provider manager's Role reaches only its own
// provider's Secrets. The chart creates it under the same name.
func dnsProviderSecretNamespace(ns, provider string) string { return ns + "-dns-" + provider }

// forProvider returns the target whose secretNS is provider's credentials
// namespace. An empty provider (a hosted zone) keeps the TSIG namespace.
func (t dnsTarget) forProvider(provider string) dnsTarget {
	if provider == "" {
		return t
	}
	t.secretNS = dnsProviderSecretNamespace(t.ns, provider)
	return t
}

// dnsTargetFor returns the target of cluster cl after the cluster-wide check.
// The caller must hold "*" cluster-wide on cl (or on the "*" cluster).
func dnsTargetFor(req *http.Request, reg *kube.Registry, cl string) (dnsTarget, error) {
	u := auth.UserFromContext(req.Context())
	if u == nil || !u.Can("*", true, cl, "") {
		return dnsTarget{}, messages.New("server.forbidden", nil)
	}
	c, ok := reg.Get(cl)
	if !ok || c == nil || c.Dynamic == nil || c.Typed == nil {
		return dnsTarget{}, fmt.Errorf("%w: cluster %s has no client", errDNSUnavailable, cl)
	}
	// securitySettingsNamespace is the shared control-plane namespace lookup.
	ns, err := securitySettingsNamespace(req.Context(), reg, cl)
	if err != nil {
		return dnsTarget{}, fmt.Errorf("%w: %w", errDNSUnavailable, err)
	}
	return dnsTarget{id: cl, client: c, ns: ns, secretNS: dnsSecretNamespace(ns)}, nil
}

// dnsZonesDenied reports a Kubernetes 403 on DNSZone objects. The chart grants
// the API its DNSZone rules only with dns.enabled=true, while the DNS CRDs ship
// with every install, so on a cluster with the DNS layer off the API's own
// service account is refused: that is "no DNS layer", not the caller's fault.
func dnsZonesDenied(err error) bool {
	if !apierrors.IsForbidden(err) {
		return false
	}
	var status apierrors.APIStatus
	if !errors.As(err, &status) {
		return false
	}
	d := status.Status().Details
	return d != nil && d.Group == kube.GVRDNSZone.Group && d.Kind == kube.GVRDNSZone.Resource
}

// writeDNSErr maps a DNS error to its response. A missing DNS CRD, or a cluster
// whose chart grants the API no DNSZone access (DNS layer off), reads as 404.
func writeDNSErr(w http.ResponseWriter, req *http.Request, err error) {
	switch {
	case errors.Is(err, errDNSUnavailable):
		httperr.WriteCode(w, req, http.StatusBadGateway, err)
	case meta.IsNoMatchError(err), dnsZonesDenied(err):
		httperr.Write(w, req, apierrors.NewNotFound(kube.GVRDNSZone.GroupResource(), ""))
	default:
		httperr.Write(w, req, err)
	}
}

// invalidDNS returns a 422 message error with detail as the {detail} argument.
func invalidDNS(id string, detail string) error {
	return messages.New(messages.ID(id), map[string]any{"detail": detail})
}

// decodeDNSBody reads a strict JSON body. It writes the 400 response and returns false on failure.
func decodeDNSBody(w http.ResponseWriter, req *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, req.Body, dnsBodyLimit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		httperr.WriteMessage(w, req, messages.New("server.common.invalid_json", nil))
		return false
	}
	// The body is one JSON document: anything after it but white space is refused.
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		httperr.WriteMessage(w, req, messages.New("server.common.invalid_json", nil))
		return false
	}
	return true
}

// list answers GET /dns/zones.
func (h dnsZonesHandler) list(w http.ResponseWriter, req *http.Request) {
	ctx := req.Context()
	t, ok := dnsRequestTarget(w, req, h.reg)
	if !ok {
		return
	}
	objs, err := t.client.Dynamic.Resource(kube.GVRDNSZone).List(ctx, metav1.ListOptions{})
	if err != nil {
		writeDNSErr(w, req, err)
		return
	}
	items := make([]dnsZoneView, 0, len(objs.Items))
	for i := range objs.Items {
		items = append(items, t.zoneView(ctx, &objs.Items[i]))
	}
	writeJSON(w, dnsZoneList{Items: items})
}

// get answers GET /dns/zones/{name}.
func (h dnsZonesHandler) get(w http.ResponseWriter, req *http.Request) {
	t, obj, ok := h.zoneRequest(w, req)
	if !ok {
		return
	}
	writeJSON(w, t.zoneView(req.Context(), obj))
}

// zoneRequest resolves the target cluster and the named zone of a /dns/zones/{name} route.
func (h dnsZonesHandler) zoneRequest(w http.ResponseWriter, req *http.Request) (dnsTarget, *unstructured.Unstructured, bool) {
	t, ok := dnsRequestTarget(w, req, h.reg)
	if !ok {
		return dnsTarget{}, nil, false
	}
	obj, err := t.client.Dynamic.Resource(kube.GVRDNSZone).Get(req.Context(), chi.URLParam(req, "name"), metav1.GetOptions{})
	if err != nil {
		writeDNSErr(w, req, err)
		return dnsTarget{}, nil, false
	}
	return t, obj, true
}

// clusterIDsFor returns the create targets: the clusters[] list when given, else ?cluster=.
// Duplicates are dropped and every id must be registered.
func clusterIDsFor(req *http.Request, reg *kube.Registry, requested []string) ([]string, error) {
	if len(requested) == 0 {
		requested = []string{scope.RequestedCluster(req)}
	}
	known := reg.IDs()
	ids := make([]string, 0, len(requested))
	for _, id := range requested {
		if !slices.Contains(known, id) {
			return nil, scope.ErrForbiddenCluster
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// dnsCreatedZone records what one cluster's create wrote, for rollback (an
// empty name means only the Secret was written there). The
// UIDs bind the rollback deletes to the objects this request created, so an
// object recreated under the same name in the meantime is never removed.
type dnsCreatedZone struct {
	target     dnsTarget
	name       string
	zoneUID    types.UID
	secretName string
	secretUID  types.UID
	secretMade bool
}

// dnsCleanupTimeout bounds the rollback of a failed create.
const dnsCleanupTimeout = 30 * time.Second

// dnsCleanupContext returns a context for undoing a failed create. It keeps the
// request's values but not its cancellation or deadline, so a request that
// timed out while writing to a later cluster still removes what it wrote to
// the earlier ones. The cleanup has its own bound.
func dnsCleanupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), dnsCleanupTimeout)
}

// uidDeleteOptions binds a delete to the object with this UID. An empty UID
// (an object whose create answer carried none) deletes by name only.
func uidDeleteOptions(uid types.UID) metav1.DeleteOptions {
	if uid == "" {
		return metav1.DeleteOptions{}
	}
	return metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}}
}

// rollbackDNSCreates removes what the request wrote and returns what it could
// not remove, as "cluster/zone/<name>" and "cluster/secret/<namespace>/<name>".
// A delete whose UID precondition fails (the object was already replaced) or
// whose object is gone counts as removed. Each failure is also logged.
func rollbackDNSCreates(ctx context.Context, created []dnsCreatedZone) []string {
	ctx, cancel := dnsCleanupContext(ctx)
	defer cancel()
	var left []string
	for _, c := range created {
		if c.name == "" {
			// Only the Secret was written in this cluster.
			left = append(left, rollbackDNSSecret(ctx, c)...)
			continue
		}
		if err := c.target.client.Dynamic.Resource(kube.GVRDNSZone).Delete(ctx, c.name, uidDeleteOptions(c.zoneUID)); err != nil && !rollbackGone(err) {
			slog.Error("dns zone rollback failed", "cluster", c.target.id, "zone", c.name, "err", err)
			left = append(left, c.target.id+"/zone/"+c.name)
		}
		left = append(left, rollbackDNSSecret(ctx, c)...)
	}
	return left
}

// rollbackDNSSecret removes the credentials Secret one cluster's create wrote,
// if it wrote one, and returns it when the delete failed.
func rollbackDNSSecret(ctx context.Context, c dnsCreatedZone) []string {
	if !c.secretMade {
		return nil
	}
	err := c.target.client.Secrets(c.target.secretNS).Delete(ctx, c.secretName, uidDeleteOptions(c.secretUID))
	if err == nil || rollbackGone(err) {
		return nil
	}
	slog.Error("dns credentials rollback failed", "cluster", c.target.id, "namespace", c.target.secretNS, "secret", c.secretName, "err", err)
	return []string{c.target.id + "/secret/" + c.target.secretNS + "/" + c.secretName}
}

// rollbackGone reports whether a rollback delete found nothing of its own to
// remove: the object is gone, or one with a different UID took its name.
func rollbackGone(err error) bool {
	return apierrors.IsNotFound(err) || apierrors.IsConflict(err)
}

// auditDNSCreateFailure records a failed create in the request's audit row.
// When the rollback left objects behind it lists them, so the incomplete
// create is kept in the audit log (and sent to the audit webhook), not only
// in the API log, and an operator can remove them before retrying.
func auditDNSCreateFailure(ctx context.Context, plan dnsZonePlan, ids []string, left []string) {
	kv := []string{"zone", plan.zone, "kind", plan.kind, "provider", plan.provider,
		"clusters", strings.Join(ids, ","), "credentials", credentialsFlag(plan.secretName)}
	if len(left) == 0 {
		kv = append(kv, "rollback", "complete")
	} else {
		kv = append(kv, "rollback", "incomplete", "left", strings.Join(left, ","))
	}
	auth.SetAuditTarget(ctx, audit.DNSTarget(audit.EventDNSZoneCreate, kv...))
}

// create answers POST /dns/zones with 201. A single cluster gets the zone view;
// several clusters get {items:[{cluster, zone}]}. The create is all-or-nothing:
// every cluster is checked first, and a failure part-way rolls back what was written.
func (h dnsZonesHandler) create(w http.ResponseWriter, req *http.Request) {
	ctx := req.Context()
	var body dnsZoneCreateBody
	if !decodeDNSBody(w, req, &body) {
		return
	}
	plan, err := planDNSZone(body)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	ids, err := clusterIDsFor(req, h.reg, body.Clusters)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	if plan.kind == dnsKindHosted && len(ids) > 1 {
		httperr.Write(w, req, invalidDNS("server.dns.hosted_single_cluster", ""))
		return
	}
	targets := make([]dnsTarget, 0, len(ids))
	for _, id := range ids {
		t, err := dnsTargetFor(req, h.reg, id)
		if err != nil {
			writeDNSErr(w, req, err)
			return
		}
		// A provider zone's Secret lives in that provider's namespace.
		targets = append(targets, t.forProvider(plan.provider))
	}
	// Preflight every cluster before any write.
	for _, t := range targets {
		_, err := t.client.Dynamic.Resource(kube.GVRDNSZone).Get(ctx, plan.objName, metav1.GetOptions{})
		if err == nil {
			httperr.Write(w, req, messages.New("server.dns.zone_exists", nil))
			return
		}
		if !apierrors.IsNotFound(err) {
			writeDNSErr(w, req, err)
			return
		}
		if plan.secretName != "" {
			if err := preflightDNSSecret(ctx, t, plan.secretName); err != nil {
				httperr.Write(w, req, err)
				return
			}
		}
	}
	var created []dnsCreatedZone
	views := make([]dnsZoneClusterView, 0, len(targets))
	for _, t := range targets {
		entry := dnsCreatedZone{target: t, name: plan.objName}
		if plan.secretName != "" {
			entry.secretName = plan.secretName
			uid, err := createDNSCredentialsUID(ctx, t, plan.secretName, plan.provider, plan.secretData)
			if err != nil {
				auditDNSCreateFailure(ctx, plan, ids, rollbackDNSCreates(ctx, created))
				if apierrors.IsAlreadyExists(err) {
					httperr.Write(w, req, credentialsSecretExists(t, plan.secretName))
					return
				}
				writeDNSErr(w, req, fmt.Errorf("write credentials: %w", err))
				return
			}
			entry.secretMade = true
			entry.secretUID = uid
		}
		obj, err := t.client.Dynamic.Resource(kube.GVRDNSZone).Create(ctx, plan.zoneObject(), metav1.CreateOptions{})
		if err != nil {
			// This cluster's Secret (no zone was made here) is rolled back with
			// the earlier clusters' writes.
			left := rollbackDNSCreates(ctx, append(created, dnsCreatedZone{
				target: t, secretName: entry.secretName, secretUID: entry.secretUID, secretMade: entry.secretMade,
			}))
			auditDNSCreateFailure(ctx, plan, ids, left)
			if apierrors.IsAlreadyExists(err) {
				httperr.Write(w, req, messages.New("server.dns.zone_exists", nil))
				return
			}
			writeDNSErr(w, req, fmt.Errorf("create dnszone on %s: %w", t.id, err))
			return
		}
		entry.zoneUID = obj.GetUID()
		created = append(created, entry)
		views = append(views, dnsZoneClusterView{Cluster: t.id, Zone: t.zoneView(ctx, obj)})
	}
	auth.SetAuditTarget(ctx, audit.DNSTarget(audit.EventDNSZoneCreate,
		"zone", plan.zone, "kind", plan.kind, "provider", plan.provider,
		"clusters", strings.Join(ids, ","), "credentials", credentialsFlag(plan.secretName)))
	if len(views) == 1 {
		writeJSONCreated(w, views[0].Zone)
		return
	}
	writeJSONCreated(w, dnsZonesCreated{Items: views})
}

// credentialsFlag returns "set" for a create that writes credentials, and "none" otherwise.
func credentialsFlag(secretName string) string {
	if secretName == "" {
		return "none"
	}
	return "set"
}

// update answers PATCH /dns/zones/{name}. Credentials replace the whole Secret
// data after the complete key set is validated again.
func (h dnsZonesHandler) update(w http.ResponseWriter, req *http.Request) {
	ctx := req.Context()
	var body dnsZonePatchBody
	if !decodeDNSBody(w, req, &body) {
		return
	}
	if body.DefaultTTL == nil && body.Credentials == nil && body.Hosted == nil && body.Paused == nil {
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("at least one of defaultTTL, credentials, hosted or paused is required"))
		return
	}
	t, obj, ok := h.zoneRequest(w, req)
	if !ok {
		return
	}
	zone, kind := zoneKind(obj)
	updated := obj.DeepCopy()
	var fields []string
	if body.DefaultTTL != nil {
		ttl, err := dnsTTLOrDefault(*body.DefaultTTL)
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		if err := unstructured.SetNestedField(updated.Object, ttl, "spec", "defaultTTL"); err != nil {
			httperr.Write(w, req, fmt.Errorf("set defaultTTL: %w", err))
			return
		}
		fields = append(fields, "defaultTTL")
	}
	var credSecret string
	var credData map[string][]byte
	var credProvider string
	if body.Credentials != nil {
		if kind != dnsKindProvider {
			httperr.Write(w, req, invalidDNS("server.dns.zone_invalid", "credentials apply to Provider zones only"))
			return
		}
		credProvider = zoneSpecString(obj, "provider")
		if err := checkDNSCredentials(credProvider, body.Credentials); err != nil {
			httperr.Write(w, req, invalidDNS("server.dns.credentials_invalid", err.Error()))
			return
		}
		credSecret = zoneSpecString(obj, "credentialsSecretRef")
		if credSecret == "" {
			credSecret = dnsSecretName(obj.GetName())
		}
		credData = make(map[string][]byte, len(body.Credentials))
		for key, value := range body.Credentials {
			credData[key] = []byte(value)
		}
		fields = append(fields, "credentials")
	}
	if body.Hosted != nil {
		if kind != dnsKindHosted {
			httperr.Write(w, req, invalidDNS("server.dns.zone_invalid", "hosted applies to Hosted zones only"))
			return
		}
		if err := validateDNSHosted(*body.Hosted); err != nil {
			httperr.Write(w, req, invalidDNS("server.dns.zone_invalid", err.Error()))
			return
		}
		hosted, err := runtime.DefaultUnstructuredConverter.ToUnstructured(body.Hosted)
		if err != nil {
			httperr.Write(w, req, fmt.Errorf("encode hosted: %w", err))
			return
		}
		if err := unstructured.SetNestedField(updated.Object, hosted, "spec", "hosted"); err != nil {
			httperr.Write(w, req, fmt.Errorf("set hosted: %w", err))
			return
		}
		fields = append(fields, "hosted")
	}
	if body.Paused != nil {
		if err := unstructured.SetNestedField(updated.Object, *body.Paused, "spec", "paused"); err != nil {
			httperr.Write(w, req, fmt.Errorf("set paused: %w", err))
			return
		}
		fields = append(fields, "paused")
	}
	if credSecret != "" {
		// A Secret Gameplane does not manage is refused before anything is written.
		if err := checkDNSCredentialsWritable(ctx, t.forProvider(credProvider), credSecret); err != nil {
			writeDNSErr(w, req, err)
			return
		}
	}
	// The zone is written first. The update carries the resourceVersion read
	// above, so a concurrent edit fails here with a 409 and nothing is changed:
	// the credentials are never rotated by a PATCH whose zone write failed.
	saved, err := t.client.Dynamic.Resource(kube.GVRDNSZone).Update(ctx, updated, metav1.UpdateOptions{})
	if err != nil {
		writeDNSErr(w, req, err)
		return
	}
	if credSecret != "" {
		if _, err := putDNSCredentials(ctx, t.forProvider(credProvider), credSecret, credProvider, credData); err != nil {
			h.undoZoneUpdate(w, req, t, zone, obj, saved, fields, fmt.Errorf("write credentials: %w", err))
			return
		}
	}
	auth.SetAuditTarget(ctx, audit.DNSTarget(audit.EventDNSZoneUpdate,
		"zone", zone, "cluster", t.id, "fields", strings.Join(fields, ",")))
	writeJSON(w, t.zoneView(ctx, saved))
}

// undoZoneUpdate answers a PATCH whose zone write succeeded but whose
// credentials write failed. It puts the zone's spec back as it was before the
// request, bound to the resourceVersion of the write it undoes, so a PATCH
// either changes nothing or changes everything. When the spec cannot be put
// back (for example a concurrent edit came in between), the answer is the
// structured server.dns.zone_saved_credentials_not_saved error naming the
// fields that are saved, and the audit row says the same.
func (h dnsZonesHandler) undoZoneUpdate(w http.ResponseWriter, req *http.Request, t dnsTarget, zone string, before, saved *unstructured.Unstructured, fields []string, credErr error) {
	ctx := req.Context()
	savedFields := slices.DeleteFunc(slices.Clone(fields), func(f string) bool { return f == "credentials" })
	if len(savedFields) == 0 {
		// A credentials-only PATCH changed no zone field: nothing to undo.
		auth.SetAuditTarget(ctx, audit.DNSTarget(audit.EventDNSZoneUpdate,
			"zone", zone, "cluster", t.id, "fields", "", "credentials", "not_saved"))
		writeDNSErr(w, req, credErr)
		return
	}
	restore := saved.DeepCopy()
	if spec, ok := before.Object["spec"]; ok {
		restore.Object["spec"] = spec
	}
	cctx, cancel := dnsCleanupContext(ctx)
	_, rerr := t.client.Dynamic.Resource(kube.GVRDNSZone).Update(cctx, restore, metav1.UpdateOptions{})
	cancel()
	if rerr == nil {
		auth.SetAuditTarget(ctx, audit.DNSTarget(audit.EventDNSZoneUpdate,
			"zone", zone, "cluster", t.id, "fields", "", "credentials", "not_saved", "undone", strings.Join(savedFields, ",")))
		writeDNSErr(w, req, credErr)
		return
	}
	slog.Error("dns zone update could not be undone after a credentials failure", "cluster", t.id, "zone", zone, "err", rerr)
	auth.SetAuditTarget(ctx, audit.DNSTarget(audit.EventDNSZoneUpdate,
		"zone", zone, "cluster", t.id, "fields", strings.Join(savedFields, ","), "credentials", "not_saved"))
	httperr.Write(w, req, messages.New(httperr.IDDNSZonePartiallySaved,
		map[string]any{"fields": strings.Join(savedFields, ", ")}))
}

// parseKeepRecords reads keep_records: absent or false is false, true is true, anything else is an error.
func parseKeepRecords(raw string) (bool, error) {
	switch raw {
	case "", "false":
		return false, nil
	case "true":
		return true, nil
	default:
		return false, errors.New("keep_records must be true or false")
	}
}

// remove answers DELETE /dns/zones/{name} with 204. The DNS hub finalizer
// withdraws the zone's records unless the zone is paused: for a hosted zone it
// empties the whole zone, Admin records included. With keep_records=true the
// zone is paused first, so its records stay in the provider, and the Admin
// record set is kept. Otherwise the Admin set is removed only after the zone
// deletion is accepted, so a failed zone delete never loses the admin's
// records. Both writes are bound to the zone object read by this request
// (resourceVersion for the pause, UID for the delete), so a zone recreated
// under the same name in between is left alone. The credentials Secret is not
// deleted here, because the manager needs it while the finalizer runs: the
// provider manager deletes it after the withdrawal (dnsDeleteCredentialsAnnotation).
func (h dnsZonesHandler) remove(w http.ResponseWriter, req *http.Request) {
	ctx := req.Context()
	keep, err := parseKeepRecords(req.URL.Query().Get(dnsKeepRecordsParam))
	if err != nil {
		httperr.WriteCode(w, req, http.StatusBadRequest, err)
		return
	}
	t, obj, ok := h.zoneRequest(w, req)
	if !ok {
		return
	}
	zone, _ := zoneKind(obj)
	zones := t.client.Dynamic.Resource(kube.GVRDNSZone)
	if keep {
		patch := `{"spec":{"paused":true}}`
		if rv := obj.GetResourceVersion(); rv != "" {
			patch = fmt.Sprintf(`{"metadata":{"resourceVersion":%q},"spec":{"paused":true}}`, rv)
		}
		if _, err := zones.Patch(ctx, obj.GetName(), types.MergePatchType, []byte(patch), metav1.PatchOptions{}); err != nil {
			writeDNSErr(w, req, err)
			return
		}
	}
	opts := metav1.DeleteOptions{}
	if uid := obj.GetUID(); uid != "" {
		opts.Preconditions = &metav1.Preconditions{UID: &uid}
	}
	if err := zones.Delete(ctx, obj.GetName(), opts); err != nil {
		writeDNSErr(w, req, err)
		return
	}
	// The zone deletion is accepted: the audit row records it even when the
	// Admin set removal below fails.
	auth.SetAuditTarget(ctx, audit.DNSTarget(audit.EventDNSZoneDelete,
		"zone", zone, "cluster", t.id, "keep_records", fmt.Sprint(keep)))
	if !keep {
		err := t.client.Dynamic.Resource(kube.GVRDNSRecordSet).Namespace(t.ns).Delete(ctx, adminSetName(obj.GetName()), metav1.DeleteOptions{})
		if err != nil && !apierrors.IsNotFound(err) {
			writeDNSErr(w, req, fmt.Errorf("delete admin record set: %w", err))
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// test answers POST /dns/zones/{name}/test with the current status. It stamps
// the test annotation; the hub re-checks asynchronously, so the state returned
// may be the one from before that check (open question 4).
func (h dnsZonesHandler) test(w http.ResponseWriter, req *http.Request) {
	ctx := req.Context()
	t, obj, ok := h.zoneRequest(w, req)
	if !ok {
		return
	}
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	patch := fmt.Sprintf(`{"metadata":{"annotations":{%q:%q}}}`, dnsTestAnnotation, stamp)
	saved, err := t.client.Dynamic.Resource(kube.GVRDNSZone).Patch(ctx, obj.GetName(), types.MergePatchType, []byte(patch), metav1.PatchOptions{})
	if err != nil {
		writeDNSErr(w, req, err)
		return
	}
	zone, _ := zoneKind(saved)
	auth.SetAuditTarget(ctx, audit.DNSTarget(audit.EventDNSZoneTest, "zone", zone, "cluster", t.id))
	state := statusString(saved, "state")
	if state == "" {
		state = dnsStatePending
	}
	writeJSON(w, map[string]string{"state": state, "message": statusString(saved, "message")})
}
