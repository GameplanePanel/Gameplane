// DNS hosted records API (spec 046, T051). Admin records live in one Admin
// DNSRecordSet per hosted zone, in the control-plane namespace. GameServer
// record sets are read-only here: their rows are listed, and a change to one
// returns 403 owned_by_gameplane. Record ids are a stable hash of the name and
// type (see dnsRecordID), so they are unique within a zone only when names and
// types do not repeat across the Admin set and the GameServer sets.

package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
)

const (
	dnsMaxRecordsPerZone = 64
	dnsMaxValues         = 32
	dnsMaxValueLen       = 1024
	dnsMinRecordTTL      = 60
	dnsMaxRecordTTL      = 86400
	dnsOwnerAdmin        = "admin"
	dnsOwnerGameplane    = "gameplane"
	dnsOwnerKindServer   = "GameServer"
	dnsStatePublished    = "Published"
)

// dnsRecordTypes is the record types an admin may write (CRD enum minus SOA).
var dnsRecordTypes = map[string]bool{
	"A": true, "AAAA": true, "CNAME": true, "MX": true,
	"TXT": true, "SRV": true, "CAA": true, "NS": true,
}

// dnsRecordNameRE is the DNSRecordSet record name pattern (dnsrecordset_types.go).
var dnsRecordNameRE = regexp.MustCompile(`^(_?[a-z0-9]([-a-z0-9_]{0,61}[a-z0-9])?)(\.[a-z0-9_]([-a-z0-9_]{0,61}[a-z0-9])?)*$`)

// dnsHostLabelRE is one host name label for CNAME, NS, MX and SRV values (case-insensitive).
var dnsHostLabelRE = regexp.MustCompile(`^(?i)[a-z0-9_]([-a-z0-9_]{0,61}[a-z0-9_])?$`)

// dnsRecord is one record set entry: the DNSRecordSet spec.records item and the
// request body of the record routes (PUT takes name and type as optional).
type dnsRecord struct {
	Name   string   `json:"name"`
	Type   string   `json:"type"`
	TTL    int64    `json:"ttl"`
	Values []string `json:"values"`
}

// dnsRecordRow is one record in the GET and write responses.
type dnsRecordRow struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Type   string   `json:"type"`
	TTL    int64    `json:"ttl"`
	Values []string `json:"values"`
	Owner  string   `json:"owner"`
	// Server is the owning GameServer's name on a gameplane row, empty otherwise.
	Server string `json:"server,omitempty"`
	State  string `json:"state"`
}

// adminSetName is the Admin DNSRecordSet name of a zone object (open question 11).
func adminSetName(objName string) string {
	return "admin-" + objName
}

// dnsRecordID is the stable id of a record: the first 16 hex characters of
// sha256(lower(name)|TYPE).
func dnsRecordID(name, typ string) string {
	sum := sha256.Sum256([]byte(recordKey(name, typ)))
	return hex.EncodeToString(sum[:8])
}

// recordKey is the (name, type) identity of a record within a zone.
func recordKey(name, typ string) string {
	return strings.ToLower(name) + "|" + strings.ToUpper(typ)
}

// rowFor builds the response row of a record.
func rowFor(rec dnsRecord, owner, state string) dnsRecordRow {
	return dnsRecordRow{
		ID:     dnsRecordID(rec.Name, rec.Type),
		Name:   rec.Name,
		Type:   rec.Type,
		TTL:    rec.TTL,
		Values: rec.Values,
		Owner:  owner,
		State:  state,
	}
}

// normalizeDNSRecord checks a record against the zone and the CRD limits and
// returns its normalized form. An omitted TTL takes the zone default.
func normalizeDNSRecord(in dnsRecord, zone string, defaultTTL int64) (dnsRecord, error) {
	name := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(in.Name)), ".")
	if name == "@" {
		name = zone
	}
	if name == "" {
		return dnsRecord{}, errors.New("name is required")
	}
	if len(name) > 253 || !dnsRecordNameRE.MatchString(name) {
		return dnsRecord{}, errors.New("name must be a DNS name in lower case")
	}
	if name != zone && !strings.HasSuffix(name, "."+zone) {
		return dnsRecord{}, errors.New("name must be the zone or a name below it")
	}
	typ := strings.ToUpper(strings.TrimSpace(in.Type))
	if !dnsRecordTypes[typ] {
		return dnsRecord{}, errors.New("type must be one of A, AAAA, CNAME, MX, TXT, SRV, CAA, NS")
	}
	if typ == "NS" && name == zone {
		return dnsRecord{}, errors.New("apex NS records come from the zone's nameservers")
	}
	if typ == "CNAME" && name == zone {
		return dnsRecord{}, errors.New("a CNAME cannot sit at the zone apex")
	}
	ttl := in.TTL
	if ttl == 0 {
		ttl = defaultTTL
	}
	if ttl < dnsMinRecordTTL || ttl > dnsMaxRecordTTL {
		return dnsRecord{}, errors.New("ttl must be between 60 and 86400 seconds")
	}
	values := make([]string, 0, len(in.Values))
	for _, v := range in.Values {
		v = strings.TrimSpace(v)
		if v == "" {
			return dnsRecord{}, errors.New("values must be non-empty")
		}
		if len(v) > dnsMaxValueLen {
			return dnsRecord{}, fmt.Errorf("each value must be at most %d characters", dnsMaxValueLen)
		}
		values = append(values, v)
	}
	if len(values) == 0 || len(values) > dnsMaxValues {
		return dnsRecord{}, fmt.Errorf("a record needs between 1 and %d values", dnsMaxValues)
	}
	if typ == "CNAME" && len(values) != 1 {
		return dnsRecord{}, errors.New("a CNAME record takes exactly one value")
	}
	for i, v := range values {
		if err := checkDNSValue(typ, v); err != nil {
			return dnsRecord{}, fmt.Errorf("values[%d] %w", i, err)
		}
	}
	return dnsRecord{Name: name, Type: typ, TTL: ttl, Values: values}, nil
}

// checkDNSValue checks one record value against the syntax of its type. The
// error text names what the value must be, never the value itself.
func checkDNSValue(typ, value string) error {
	switch typ {
	case "A":
		addr, err := netip.ParseAddr(value)
		if err != nil || !addr.Is4() || addr.Zone() != "" {
			return errors.New("must be an IPv4 address for an A record")
		}
	case "AAAA":
		addr, err := netip.ParseAddr(value)
		if err != nil || !addr.Is6() || addr.Is4In6() || addr.Zone() != "" {
			return errors.New("must be an IPv6 address (not IPv4-mapped) for an AAAA record")
		}
	case "CNAME", "NS":
		if !validDNSHostName(value) {
			return fmt.Errorf("must be a host name for a %s record", typ)
		}
	case "MX":
		fields := strings.Fields(value)
		if len(fields) != 2 {
			return errors.New(`must be "<priority> <host>" for an MX record`)
		}
		pref, err := strconv.ParseUint(fields[0], 10, 16)
		if err != nil {
			return errors.New("MX priority must be a number from 0 to 65535")
		}
		if fields[1] == "." {
			// Null MX (RFC 7505): the domain accepts no mail; its preference is 0.
			if pref != 0 {
				return errors.New("a null MX (exchange \".\") must have priority 0")
			}
			return nil
		}
		if !validDNSHostName(fields[1]) {
			return errors.New("MX exchange must be a host name")
		}
	case "SRV":
		fields := strings.Fields(value)
		if len(fields) != 4 {
			return errors.New(`must be "<priority> <weight> <port> <target>" for an SRV record`)
		}
		for _, n := range fields[:3] {
			if _, err := strconv.ParseUint(n, 10, 16); err != nil {
				return errors.New("SRV priority, weight and port must be numbers from 0 to 65535")
			}
		}
		// The target "." says the service is decidedly not available (RFC 2782).
		if fields[3] != "." && !validDNSHostName(fields[3]) {
			return errors.New("SRV target must be a host name or \".\"")
		}
	}
	return nil
}

// validDNSHostName reports whether s is a syntactically valid host name: labels of
// 1 to 63 letters, digits, hyphens or underscores, with at most 253 characters in
// all. One trailing dot is allowed.
func validDNSHostName(s string) bool {
	s = strings.TrimSuffix(s, ".")
	if s == "" || len(s) > 253 {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if !dnsHostLabelRE.MatchString(label) {
			return false
		}
	}
	return true
}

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

// mountRecords adds the records and import routes under /dns/zones/{name}.
func (h dnsZonesHandler) mountRecords(r chi.Router) {
	r.Get("/records", h.listRecords)
	r.Post("/records", h.createRecord)
	r.Put("/records/{id}", h.updateRecord)
	r.Delete("/records/{id}", h.deleteRecord)
	r.Post("/import", h.importZone)
}

// badRecord wraps a record validation error as the 422 record_invalid message.
func badRecord(err error) error {
	return invalidDNS("server.dns.record_invalid", err.Error())
}

// listRecords answers GET /dns/zones/{name}/records. A hosted zone lists its
// Admin records and the GameServer records routed to it. A Provider zone lists
// only the GameServer records routed to it.
func (h dnsZonesHandler) listRecords(w http.ResponseWriter, req *http.Request) {
	ctx := req.Context()
	t, obj, ok := h.zoneRequest(w, req)
	if !ok {
		return
	}
	zone, kind := zoneKind(obj)
	rows := []dnsRecordRow{}
	if kind == dnsKindHosted {
		set, err := getAdminSet(ctx, t, obj.GetName())
		if err != nil {
			writeDNSErr(w, req, err)
			return
		}
		if set != nil {
			admin, err := adminRows(set, zone)
			if err != nil {
				httperr.WriteCode(w, req, http.StatusBadGateway, err)
				return
			}
			rows = append(rows, admin...)
		}
	}
	server, err := t.gameServerRows(ctx, zone)
	if err != nil {
		writeDNSErr(w, req, err)
		return
	}
	rows = append(rows, server...)
	writeJSON(w, map[string]any{"items": rows})
}

// hostedZoneWithAdminSet loads the zone's Admin records for a write. With
// requireHosted a Provider zone is refused; without it a Provider zone gets no records.
func (h dnsZonesHandler) hostedZoneWithAdminSet(w http.ResponseWriter, req *http.Request, requireHosted bool) (dnsTarget, *unstructured.Unstructured, *unstructured.Unstructured, []dnsRecord, bool) {
	t, obj, ok := h.zoneRequest(w, req)
	if !ok {
		return dnsTarget{}, nil, nil, nil, false
	}
	_, kind := zoneKind(obj)
	if kind != dnsKindHosted {
		if requireHosted {
			httperr.WriteMessage(w, req, messages.New("server.dns.zone_not_hosted", nil))
			return dnsTarget{}, nil, nil, nil, false
		}
		// A Provider zone holds no Admin records. An Admin set kept from an
		// earlier hosted zone of the same name (keep_records=true) is not
		// loaded, so PUT and DELETE never change it: ids answer 403 or 404.
		return t, obj, nil, nil, true
	}
	set, err := getAdminSet(req.Context(), t, obj.GetName())
	if err != nil {
		writeDNSErr(w, req, err)
		return dnsTarget{}, nil, nil, nil, false
	}
	var recs []dnsRecord
	if set != nil {
		recs, err = specRecords(set)
		if err != nil {
			httperr.WriteCode(w, req, http.StatusBadGateway, err)
			return dnsTarget{}, nil, nil, nil, false
		}
	}
	return t, obj, set, recs, true
}

// createRecord answers POST /dns/zones/{name}/records with 201 and the new row.
func (h dnsZonesHandler) createRecord(w http.ResponseWriter, req *http.Request) {
	ctx := req.Context()
	var in dnsRecord
	if !decodeDNSBody(w, req, &in) {
		return
	}
	t, obj, set, recs, ok := h.hostedZoneWithAdminSet(w, req, true)
	if !ok {
		return
	}
	zone, _ := zoneKind(obj)
	rec, err := normalizeDNSRecord(in, zone, zoneDefaultTTL(obj))
	if err != nil {
		httperr.Write(w, req, badRecord(err))
		return
	}
	if len(recs) >= dnsMaxRecordsPerZone {
		httperr.Write(w, req, invalidDNS("server.dns.record_invalid",
			fmt.Sprintf("a hosted zone holds at most %d admin records", dnsMaxRecordsPerZone)))
		return
	}
	if indexOfRecord(recs, dnsRecordID(rec.Name, rec.Type)) >= 0 {
		httperr.WriteMessage(w, req, messages.New("server.dns.record_exists", nil))
		return
	}
	if err := cnameConflict(recs, -1, rec); err != nil {
		httperr.Write(w, req, badRecord(err))
		return
	}
	owned, err := t.serverOwns(ctx, zone, rec)
	if err != nil {
		writeDNSErr(w, req, err)
		return
	}
	if owned {
		httperr.WriteMessage(w, req, messages.New("server.dns.record_exists", nil))
		return
	}
	recs = append(recs, rec)
	if _, err := saveAdminSet(ctx, t, obj.GetName(), zone, set, recs); err != nil {
		writeDNSErr(w, req, err)
		return
	}
	auth.SetAuditTarget(ctx, audit.DNSTarget(audit.EventDNSRecordCreate,
		"zone", zone, "cluster", t.id, "type", rec.Type, "name", rec.Name))
	writeJSONCreated(w, rowFor(rec, dnsOwnerAdmin, dnsStatePending))
}

// updateRecord answers PUT /dns/zones/{name}/records/{id} with the saved row.
// name and type are optional and keep their value when omitted. A change of
// name or type gives the record a new id.
func (h dnsZonesHandler) updateRecord(w http.ResponseWriter, req *http.Request) {
	ctx := req.Context()
	id := chi.URLParam(req, "id")
	var in dnsRecord
	if !decodeDNSBody(w, req, &in) {
		return
	}
	t, obj, set, recs, ok := h.hostedZoneWithAdminSet(w, req, false)
	if !ok {
		return
	}
	zone, _ := zoneKind(obj)
	idx := indexOfRecord(recs, id)
	if idx < 0 {
		t.refuseNonAdminRecord(w, req, zone, id)
		return
	}
	// An omitted ttl keeps the record's existing TTL; only a non-zero request ttl overwrites it.
	merged := dnsRecord{Name: recs[idx].Name, Type: recs[idx].Type, TTL: recs[idx].TTL, Values: in.Values}
	if in.TTL != 0 {
		merged.TTL = in.TTL
	}
	if strings.TrimSpace(in.Name) != "" {
		merged.Name = in.Name
	}
	if strings.TrimSpace(in.Type) != "" {
		merged.Type = in.Type
	}
	rec, err := normalizeDNSRecord(merged, zone, zoneDefaultTTL(obj))
	if err != nil {
		httperr.Write(w, req, badRecord(err))
		return
	}
	newID := dnsRecordID(rec.Name, rec.Type)
	if j := indexOfRecord(recs, newID); j >= 0 && j != idx {
		httperr.WriteMessage(w, req, messages.New("server.dns.record_exists", nil))
		return
	}
	if err := cnameConflict(recs, idx, rec); err != nil {
		httperr.Write(w, req, badRecord(err))
		return
	}
	owned, err := t.serverOwns(ctx, zone, rec)
	if err != nil {
		writeDNSErr(w, req, err)
		return
	}
	if owned {
		httperr.WriteMessage(w, req, messages.New("server.dns.record_exists", nil))
		return
	}
	// The status describes what the hub last published. It can still hold for
	// this record only when the edit left name, type, TTL and values alone, and
	// then only if the hub observed the saved revision (adminStates, as in GET).
	unchanged := reflect.DeepEqual(recs[idx], rec)
	recs[idx] = rec
	saved, err := saveAdminSet(ctx, t, obj.GetName(), zone, set, recs)
	if err != nil {
		writeDNSErr(w, req, err)
		return
	}
	auth.SetAuditTarget(ctx, audit.DNSTarget(audit.EventDNSRecordUpdate,
		"zone", zone, "cluster", t.id, "type", rec.Type, "name", rec.Name))
	state := dnsStatePending
	if unchanged {
		state = adminStates(saved, zone, []dnsRecord{rec})[recordKey(rec.Name, rec.Type)]
	}
	writeJSON(w, rowFor(rec, dnsOwnerAdmin, state))
}

// deleteRecord answers DELETE /dns/zones/{name}/records/{id} with 204.
func (h dnsZonesHandler) deleteRecord(w http.ResponseWriter, req *http.Request) {
	ctx := req.Context()
	id := chi.URLParam(req, "id")
	t, obj, set, recs, ok := h.hostedZoneWithAdminSet(w, req, false)
	if !ok {
		return
	}
	zone, _ := zoneKind(obj)
	idx := indexOfRecord(recs, id)
	if idx < 0 {
		t.refuseNonAdminRecord(w, req, zone, id)
		return
	}
	gone := recs[idx]
	kept := append(recs[:idx:idx], recs[idx+1:]...)
	if _, err := saveAdminSet(ctx, t, obj.GetName(), zone, set, kept); err != nil {
		writeDNSErr(w, req, err)
		return
	}
	auth.SetAuditTarget(ctx, audit.DNSTarget(audit.EventDNSRecordDelete,
		"zone", zone, "cluster", t.id, "type", gone.Type, "name", gone.Name))
	w.WriteHeader(http.StatusNoContent)
}
