package handlers

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"

	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
)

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
