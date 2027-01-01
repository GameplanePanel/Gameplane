package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
)

// getAdminSet reads the Admin record set of a zone. It returns nil, nil when the set does not exist.
func getAdminSet(ctx context.Context, t dnsTarget, objName string) (*unstructured.Unstructured, error) {
	set, err := t.client.Dynamic.Resource(kube.GVRDNSRecordSet).Namespace(t.ns).Get(ctx, adminSetName(objName), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return set, nil
}

// specRecords decodes spec.records of a record set.
func specRecords(set *unstructured.Unstructured) ([]dnsRecord, error) {
	raw, _, err := unstructured.NestedSlice(set.Object, "spec", "records")
	if err != nil {
		return nil, fmt.Errorf("read records of %s: %w", set.GetName(), err)
	}
	recs := make([]dnsRecord, 0, len(raw))
	for _, item := range raw {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("record of %s is not an object", set.GetName())
		}
		var rec dnsRecord
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(m, &rec); err != nil {
			return nil, fmt.Errorf("decode record of %s: %w", set.GetName(), err)
		}
		recs = append(recs, rec)
	}
	return recs, nil
}

// statusStates maps the records of a set that are routed to zone to their
// publication state. Records not yet in status are absent from the map.
func statusStates(set *unstructured.Unstructured, zone string) map[string]string {
	out := map[string]string{}
	statuses, _, _ := unstructured.NestedSlice(set.Object, "status", "records")
	for _, item := range statuses {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if z, _ := m["zone"].(string); z != zone {
			continue
		}
		name, _ := m["name"].(string)
		typ, _ := m["type"].(string)
		state, _ := m["state"].(string)
		if state == "" {
			state = dnsStatePending
		}
		out[recordKey(name, typ)] = state
	}
	return out
}

// saveAdminSet writes the Admin set's records in one call. existing is nil when the set is to be created.
// The update carries existing's resourceVersion, so a concurrent edit gives a 409 conflict.
func saveAdminSet(ctx context.Context, t dnsTarget, objName, zone string, existing *unstructured.Unstructured, recs []dnsRecord) (*unstructured.Unstructured, error) {
	list := make([]any, 0, len(recs))
	for i := range recs {
		m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&recs[i])
		if err != nil {
			return nil, fmt.Errorf("encode record: %w", err)
		}
		list = append(list, m)
	}
	sets := t.client.Dynamic.Resource(kube.GVRDNSRecordSet).Namespace(t.ns)
	if existing == nil {
		obj := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "gameplane.local/v1alpha1",
			"kind":       "DNSRecordSet",
			"metadata": map[string]any{
				"name":      adminSetName(objName),
				"namespace": t.ns,
			},
			"spec": map[string]any{
				"owner":   map[string]any{"kind": "Admin"},
				"zone":    zone,
				"records": list,
			},
		}}
		return sets.Create(ctx, obj, metav1.CreateOptions{})
	}
	updated := existing.DeepCopy()
	if err := unstructured.SetNestedSlice(updated.Object, list, "spec", "records"); err != nil {
		return nil, fmt.Errorf("set records of %s: %w", updated.GetName(), err)
	}
	return sets.Update(ctx, updated, metav1.UpdateOptions{})
}

// statusApplied maps the records of a set that are routed to zone to the values
// the hub last applied. Entries without appliedValues are absent from the map.
func statusApplied(set *unstructured.Unstructured, zone string) map[string][]string {
	out := map[string][]string{}
	statuses, _, _ := unstructured.NestedSlice(set.Object, "status", "records")
	for _, item := range statuses {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if z, _ := m["zone"].(string); z != zone {
			continue
		}
		raw, ok := m["appliedValues"].([]any)
		if !ok {
			continue
		}
		values := make([]string, 0, len(raw))
		for _, v := range raw {
			s, _ := v.(string)
			values = append(values, s)
		}
		name, _ := m["name"].(string)
		typ, _ := m["type"].(string)
		out[recordKey(name, typ)] = values
	}
	return out
}

// adminStates returns the state of each Admin record in recs. The hub's status
// describes the revision of the set it last observed, so Published is shown
// only while that status still matches the record: the set's
// status.observedGeneration has caught up with its generation, and the values
// the hub applied (when it reports them) are the record's values. Anything
// else is Pending until the hub publishes the current revision.
func adminStates(set *unstructured.Unstructured, zone string, recs []dnsRecord) map[string]string {
	states := statusStates(set, zone)
	applied := statusApplied(set, zone)
	observed, _, _ := unstructured.NestedInt64(set.Object, "status", "observedGeneration")
	stale := observed < set.GetGeneration()
	out := make(map[string]string, len(recs))
	for _, rec := range recs {
		key := recordKey(rec.Name, rec.Type)
		state, ok := states[key]
		if !ok {
			state = dnsStatePending
		}
		if state == dnsStatePublished {
			if values, has := applied[key]; stale || (has && !slices.Equal(values, rec.Values)) {
				state = dnsStatePending
			}
		}
		out[key] = state
	}
	return out
}

// adminRows lists the Admin set's records with their states.
func adminRows(set *unstructured.Unstructured, zone string) ([]dnsRecordRow, error) {
	recs, err := specRecords(set)
	if err != nil {
		return nil, err
	}
	states := adminStates(set, zone, recs)
	rows := make([]dnsRecordRow, 0, len(recs))
	for _, rec := range recs {
		rows = append(rows, rowFor(rec, dnsOwnerAdmin, states[recordKey(rec.Name, rec.Type)]))
	}
	return rows, nil
}

// gameServerRows lists the records of GameServer record sets that the hub
// routed to zone. Only routed records are listed, read from status. The read is
// cluster-wide, since game namespaces are not known to the API (open question 9).
func (t dnsTarget) gameServerRows(ctx context.Context, zone string) ([]dnsRecordRow, error) {
	list, err := t.client.Dynamic.Resource(kube.GVRDNSRecordSet).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	rows := []dnsRecordRow{}
	for i := range list.Items {
		set := &list.Items[i]
		if owner, _, _ := unstructured.NestedString(set.Object, "spec", "owner", "kind"); owner != dnsOwnerKindServer {
			continue
		}
		recs, err := specRecords(set)
		if err != nil {
			return nil, err
		}
		states := statusStates(set, zone)
		server, _, _ := unstructured.NestedString(set.Object, "spec", "owner", "name")
		for _, rec := range recs {
			state, ok := states[recordKey(rec.Name, rec.Type)]
			if !ok {
				continue
			}
			row := rowFor(rec, dnsOwnerGameplane, state)
			row.Server = server
			rows = append(rows, row)
		}
	}
	return rows, nil
}

// serverOwns reports whether a GameServer record routed to zone already holds the
// name and type of rec, or holds its name while one of the two is a CNAME. An
// Admin record must never shadow a server-owned one.
func (t dnsTarget) serverOwns(ctx context.Context, zone string, rec dnsRecord) (bool, error) {
	rows, err := t.gameServerRows(ctx, zone)
	if err != nil {
		return false, err
	}
	return serverConflict(rows, rec), nil
}

// serverConflict reports whether rec cannot sit next to the GameServer rows: a
// row has the same name and type, or a row has the same name and either of
// the two is a CNAME (a CNAME must be the only record for its name, whoever
// owns the other one). A and AAAA records still share a name with server records.
func serverConflict(rows []dnsRecordRow, rec dnsRecord) bool {
	id := dnsRecordID(rec.Name, rec.Type)
	name := strings.TrimSuffix(strings.ToLower(rec.Name), ".")
	cname := strings.EqualFold(rec.Type, "CNAME")
	for _, r := range rows {
		if r.ID == id {
			return true
		}
		if strings.TrimSuffix(strings.ToLower(r.Name), ".") == name && (cname || strings.EqualFold(r.Type, "CNAME")) {
			return true
		}
	}
	return false
}

// indexOfRecord returns the position of the record with id, or -1.
// cnameConflict enforces the DNS rule that a CNAME is the only record for its
// name: it reports an error when rec and another Admin record (skip is the
// index of the record being replaced, or -1) would break it. The zone file
// import applies the same rule.
func cnameConflict(recs []dnsRecord, skip int, rec dnsRecord) error {
	for i, r := range recs {
		if i == skip || r.Name != rec.Name || r.Type == rec.Type {
			continue
		}
		if rec.Type == "CNAME" {
			return errors.New("a CNAME must be the only record for its name")
		}
		if r.Type == "CNAME" {
			return errors.New("a name with a CNAME cannot hold other records")
		}
	}
	return nil
}

func indexOfRecord(recs []dnsRecord, id string) int {
	for i, r := range recs {
		if dnsRecordID(r.Name, r.Type) == id {
			return i
		}
	}
	return -1
}

// refuseNonAdminRecord answers a change to an id that is not an Admin record:
// 403 when a GameServer owns it, 404 otherwise.
func (t dnsTarget) refuseNonAdminRecord(w http.ResponseWriter, req *http.Request, zone, id string) {
	rows, err := t.gameServerRows(req.Context(), zone)
	if err != nil {
		writeDNSErr(w, req, err)
		return
	}
	for _, r := range rows {
		if r.ID == id {
			httperr.WriteMessage(w, req, messages.New("server.dns.owned_by_gameplane", nil))
			return
		}
	}
	writeDNSErr(w, req, apierrors.NewNotFound(kube.GVRDNSRecordSet.GroupResource(), id))
}
