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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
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

// dnsZonesDenied reports a Kubernetes 403 on DNSZone objects. Only the DNS
// add-on chart grants the API its DNSZone rules, while the DNS CRDs ship with
// every install, so on a cluster without that add-on the API's own service account is refused: that is "no DNS layer", not the caller's fault.
func dnsZonesDenied(err error) bool {
	var status apierrors.APIStatus
	if !apierrors.IsForbidden(err) || !errors.As(err, &status) {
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
