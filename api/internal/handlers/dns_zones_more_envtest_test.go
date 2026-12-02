//go:build envtest

// More envtest cases of the DNS routes. They reuse the helpers of
// dns_zones_envtest_test.go (dnsEnvRouter, dnsEnvDo, dnsEnvAdmin, dnsEnvZone,
// dnsEnvObjName, dnsEnvCleanupZone, dnsEnvHostedJSON, decodeDNSEnv) and add what
// only a real apiserver shows: CRD validation, the status subresource, real
// merge patches, and deletes of real objects.

package handlers

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

// dnsMoreCreateZone creates a zone through the API and fails the test unless it answers 201.
func dnsMoreCreateZone(t *testing.T, h http.Handler, body string) {
	t.Helper()
	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, "/dns/zones", "application/json", body); rr.Code != http.StatusCreated {
		t.Fatalf("create zone status = %d, want 201; body=%s", rr.Code, rr.Body.String())
	}
}

// dnsMoreRouteServerRecord creates a GameServer record set in ns and has the hub
// "route" its one record to zone, through the status subresource.
func dnsMoreRouteServerRecord(t *testing.T, ns, zone, recordName string) {
	t.Helper()
	setName := uniqueResourceName("gs-more")
	serverSet := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "DNSRecordSet",
		"metadata":   map[string]any{"name": setName, "namespace": ns},
		"spec": map[string]any{
			"owner": map[string]any{"kind": "GameServer", "name": "mc-server"},
			"records": []any{map[string]any{
				"name": recordName, "type": "A", "ttl": int64(300), "values": []any{"192.0.2.90"},
			}},
		},
	}}
	sets := kubeC.Dynamic.Resource(kube.GVRDNSRecordSet).Namespace(ns)
	created, err := sets.Create(t.Context(), serverSet, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("create gameserver record set: %v", err)
	}
	t.Cleanup(func() {
		_ = sets.Delete(context.Background(), setName, metav1.DeleteOptions{})
	})
	created.Object["status"] = map[string]any{"records": []any{map[string]any{
		"name": recordName, "type": "A", "zone": zone, "state": "Published",
	}}}
	if _, err := sets.UpdateStatus(t.Context(), created, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("route gameserver record to zone: %v", err)
	}
}

// TestDNSZones_ProviderLifecycleAgainstRealCRD walks a Provider zone through
// credential rotation, patches, the test route and both delete modes.
func TestDNSZones_ProviderLifecycleAgainstRealCRD(t *testing.T) {
	h, ns := dnsEnvRouter(t)
	zone := dnsEnvZone(t)
	dnsEnvCleanupZone(t, zone, ns)
	name := dnsEnvObjName(zone)
	path := "/dns/zones/" + name
	dnsMoreCreateZone(t, h, fmt.Sprintf(`{"zone":%q,"kind":"Provider","provider":"cloudflare","credentials":{"apiToken":"CANARY-first-1"}}`, zone))

	// Rotating the credentials replaces the Secret data and never echoes it.
	rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPatch, path, "application/json", `{"credentials":{"apiToken":"CANARY-second-2"}}`)
	if rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), "CANARY-second-2") {
		t.Fatalf("rotate status = %d or leaked value; body=%s", rr.Code, rr.Body.String())
	}
	sec, err := kubeC.Typed.CoreV1().Secrets(dnsProviderSecretNamespace(ns, "cloudflare")).Get(t.Context(), dnsSecretName(name), metav1.GetOptions{})
	if err != nil || string(sec.Data["apiToken"]) != "CANARY-second-2" || len(sec.Data) != 1 {
		t.Fatalf("secret after rotation = %v, %v", sec, err)
	}

	// A key the provider does not use is refused, and the Secret keeps its data.
	rr = dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPatch, path, "application/json", `{"credentials":{"apiToken":"x","applicationKey":"y"}}`)
	if rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown key status = %d, want 422; body=%s", rr.Code, rr.Body.String())
	}
	sec, err = kubeC.Typed.CoreV1().Secrets(dnsProviderSecretNamespace(ns, "cloudflare")).Get(t.Context(), dnsSecretName(name), metav1.GetOptions{})
	if err != nil || len(sec.Data) != 1 || string(sec.Data["apiToken"]) != "CANARY-second-2" {
		t.Fatalf("secret after the refused patch = %v, %v, want the one unchanged key", sec, err)
	}

	// Default ttl and pause are accepted by the CRD and read back.
	rr = dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPatch, path, "application/json", `{"defaultTTL":600,"paused":true}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("patch status = %d, want 200; body=%s", rr.Code, rr.Body.String())
	}
	got := decodeDNSEnv(t, rr)
	if got["defaultTTL"] != float64(600) || got["paused"] != true {
		t.Fatalf("patched view = %v", got)
	}
	rr = dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodGet, path, "", "")
	if got := decodeDNSEnv(t, rr); rr.Code != http.StatusOK || got["defaultTTL"] != float64(600) || got["paused"] != true {
		t.Fatalf("stored view = %d %v", rr.Code, got)
	}

	// The test route stamps the annotation with a real merge patch.
	rr = dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, path+"/test", "", "")
	if rr.Code != http.StatusOK || decodeDNSEnv(t, rr)["state"] != "Pending" {
		t.Fatalf("test status = %d; body=%s", rr.Code, rr.Body.String())
	}
	obj, err := kubeC.Dynamic.Resource(kube.GVRDNSZone).Get(t.Context(), name, metav1.GetOptions{})
	if err != nil || obj.GetAnnotations()[dnsTestAnnotation] == "" {
		t.Fatalf("zone annotations = %v, %v, want the test annotation", obj.GetAnnotations(), err)
	}

	// A plain delete removes the zone and leaves the credentials Secret for the hub finalizer.
	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodDelete, path, "", ""); rr.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d, want 204; body=%s", rr.Code, rr.Body.String())
	}
	if _, err := kubeC.Dynamic.Resource(kube.GVRDNSZone).Get(t.Context(), name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("zone still present after delete: %v", err)
	}
	if _, err := kubeC.Typed.CoreV1().Secrets(dnsProviderSecretNamespace(ns, "cloudflare")).Get(t.Context(), dnsSecretName(name), metav1.GetOptions{}); err != nil {
		t.Fatalf("credentials Secret removed with the zone: %v", err)
	}
}

// TestDNSZones_DuplicateAndUnknownClusterCreate checks, against a real
// apiserver, three decisions that the handler makes itself: a second create of
// the same zone is refused, a repeated cluster id collapses to one create, and
// an unregistered cluster id is refused.
func TestDNSZones_DuplicateAndUnknownClusterCreate(t *testing.T) {
	h, ns := dnsEnvRouter(t)
	zone := dnsEnvZone(t)
	dnsEnvCleanupZone(t, zone, ns)
	body := fmt.Sprintf(`{"zone":%q,"kind":"Hosted","hosted":%s,"clusters":["local","local"]}`, zone, dnsEnvHostedJSON)

	rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, "/dns/zones", "application/json", body)
	if rr.Code != http.StatusCreated || decodeDNSEnv(t, rr)["zone"] != zone {
		t.Fatalf("create status = %d, want one zone view; body=%s", rr.Code, rr.Body.String())
	}
	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, "/dns/zones", "application/json", body); rr.Code != http.StatusConflict {
		t.Fatalf("second create status = %d, want 409; body=%s", rr.Code, rr.Body.String())
	}

	other := fmt.Sprintf(`{"zone":%q,"kind":"Hosted","hosted":%s,"clusters":["nope"]}`, dnsEnvZone(t), dnsEnvHostedJSON)
	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, "/dns/zones", "application/json", other); rr.Code != http.StatusBadRequest {
		t.Fatalf("unknown cluster status = %d, want 400; body=%s", rr.Code, rr.Body.String())
	}
}

// TestDNSZones_HostedPatchAndDeleteAgainstRealCRD replaces the hosted block,
// then removes the zone with and without keep_records.
func TestDNSZones_HostedPatchAndDeleteAgainstRealCRD(t *testing.T) {
	h, ns := dnsEnvRouter(t)
	zone := dnsEnvZone(t)
	dnsEnvCleanupZone(t, zone, ns)
	name := dnsEnvObjName(zone)
	path := "/dns/zones/" + name
	dnsMoreCreateZone(t, h, fmt.Sprintf(`{"zone":%q,"kind":"Hosted","hosted":%s}`, zone, dnsEnvHostedJSON))

	patch := `{"hosted":{"soa":{"mname":"ns9.example.com","rname":"h.example.com","refresh":7200,"retry":900,"expire":172800,"minimum":0},"nameservers":["ns9.example.com","ns10.example.com"]}}`
	rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPatch, path, "application/json", patch)
	if rr.Code != http.StatusOK {
		t.Fatalf("patch hosted status = %d, want 200; body=%s", rr.Code, rr.Body.String())
	}
	hosted, _ := decodeDNSEnv(t, rr)["hosted"].(map[string]any)
	if nss, _ := hosted["nameservers"].([]any); len(nss) != 2 {
		t.Fatalf("hosted after patch = %v, want the two new nameservers", hosted)
	}

	// Credentials do not apply to a Hosted zone.
	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPatch, path, "application/json", `{"credentials":{"apiToken":"t"}}`); rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("credentials on hosted status = %d, want 422", rr.Code)
	}

	// Two records, then a plain delete removes the zone and its admin set.
	base := path + "/records"
	for _, v := range []string{"192.0.2.31", "192.0.2.32"} {
		rec := fmt.Sprintf(`{"name":%q,"type":"A","values":[%q]}`, "h"+strings.ReplaceAll(v, ".", "-")+"."+zone, v)
		if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, base, "application/json", rec); rr.Code != http.StatusCreated {
			t.Fatalf("create record status = %d; body=%s", rr.Code, rr.Body.String())
		}
	}
	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodDelete, path, "", ""); rr.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d, want 204; body=%s", rr.Code, rr.Body.String())
	}
	if _, err := kubeC.Dynamic.Resource(kube.GVRDNSZone).Get(t.Context(), name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("zone still present after delete: %v", err)
	}
	if _, err := kubeC.Dynamic.Resource(kube.GVRDNSRecordSet).Namespace(ns).Get(t.Context(), adminSetName(name), metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("admin record set still present after a plain delete: %v", err)
	}

	// A Provider zone deleted with keep_records=true is paused first and then removed.
	pz := dnsEnvZone(t)
	dnsEnvCleanupZone(t, pz, ns)
	dnsMoreCreateZone(t, h, fmt.Sprintf(`{"zone":%q,"kind":"Provider","provider":"hetzner","credentials":{"apiToken":"t"}}`, pz))
	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodDelete, "/dns/zones/"+dnsEnvObjName(pz)+"?keep_records=true", "", ""); rr.Code != http.StatusNoContent {
		t.Fatalf("keep_records delete status = %d, want 204; body=%s", rr.Code, rr.Body.String())
	}
	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodDelete, "/dns/zones/"+dnsEnvObjName(pz)+"?keep_records=maybe", "", ""); rr.Code != http.StatusBadRequest {
		t.Fatalf("bad keep_records status = %d, want 400", rr.Code)
	}
	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodGet, "/dns/zones/"+dnsEnvObjName(pz), "", ""); rr.Code != http.StatusNotFound {
		t.Fatalf("get after delete status = %d, want 404", rr.Code)
	}
}

// TestDNSZones_ProviderZoneHasNoAdminRecords checks that record writes and the
// import are refused on a Provider zone, and that its list is empty.
func TestDNSZones_ProviderZoneHasNoAdminRecords(t *testing.T) {
	h, ns := dnsEnvRouter(t)
	zone := dnsEnvZone(t)
	dnsEnvCleanupZone(t, zone, ns)
	path := "/dns/zones/" + dnsEnvObjName(zone)
	dnsMoreCreateZone(t, h, fmt.Sprintf(`{"zone":%q,"kind":"Provider","provider":"cloudflare","credentials":{"apiToken":"t"}}`, zone))

	rec := fmt.Sprintf(`{"name":%q,"type":"A","values":["192.0.2.1"]}`, "a."+zone)
	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, path+"/records", "application/json", rec); rr.Code != http.StatusConflict {
		t.Fatalf("create record on provider zone status = %d, want 409; body=%s", rr.Code, rr.Body.String())
	}
	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, path+"/import", "text/plain", "a IN A 192.0.2.1\n"); rr.Code != http.StatusConflict {
		t.Fatalf("import into provider zone status = %d, want 409; body=%s", rr.Code, rr.Body.String())
	}
	rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodGet, path+"/records", "", "")
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"items":[]`) {
		t.Fatalf("list status = %d, want an empty items array; body=%s", rr.Code, rr.Body.String())
	}
	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPut, path+"/records/0123456789abcdef", "application/json", `{"values":["192.0.2.1"]}`); rr.Code != http.StatusNotFound {
		t.Fatalf("update unknown id status = %d, want 404", rr.Code)
	}
	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodDelete, path+"/records/0123456789abcdef", "", ""); rr.Code != http.StatusNotFound {
		t.Fatalf("delete unknown id status = %d, want 404", rr.Code)
	}
}

// TestDNSZones_ServerRecordIsReadOnly checks that a record owned by a GameServer
// is listed, and that changing or deleting it by id answers 403.
func TestDNSZones_ServerRecordIsReadOnly(t *testing.T) {
	h, ns := dnsEnvRouter(t)
	zone := dnsEnvZone(t)
	dnsEnvCleanupZone(t, zone, ns)
	path := "/dns/zones/" + dnsEnvObjName(zone)
	dnsMoreCreateZone(t, h, fmt.Sprintf(`{"zone":%q,"kind":"Hosted","hosted":%s}`, zone, dnsEnvHostedJSON))
	serverName := "game." + zone
	dnsMoreRouteServerRecord(t, ns, zone, serverName)
	id := dnsRecordID(serverName, "A")

	rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodGet, path+"/records", "", "")
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"owner":"gameplane"`) || !strings.Contains(rr.Body.String(), `"state":"Published"`) {
		t.Fatalf("list status = %d; body=%s", rr.Code, rr.Body.String())
	}
	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPut, path+"/records/"+id, "application/json", `{"values":["192.0.2.91"]}`); rr.Code != http.StatusForbidden {
		t.Fatalf("update server record status = %d, want 403; body=%s", rr.Code, rr.Body.String())
	}
	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodDelete, path+"/records/"+id, "", ""); rr.Code != http.StatusForbidden {
		t.Fatalf("delete server record status = %d, want 403; body=%s", rr.Code, rr.Body.String())
	}
	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodDelete, path+"/records/0123456789abcdef", "", ""); rr.Code != http.StatusNotFound {
		t.Fatalf("delete unknown id status = %d, want 404", rr.Code)
	}
}

// TestDNSZones_RecordLimitsAgreeWithTheCRD creates one record of every type,
// including values at the 1024 character limit, so the apiserver's validation of
// DNSRecordSet confirms that the handler's own checks let nothing through that
// the CRD would refuse, and nothing valid is refused by the handler.
func TestDNSZones_RecordLimitsAgreeWithTheCRD(t *testing.T) {
	h, ns := dnsEnvRouter(t)
	zone := dnsEnvZone(t)
	dnsEnvCleanupZone(t, zone, ns)
	path := "/dns/zones/" + dnsEnvObjName(zone)
	dnsMoreCreateZone(t, h, fmt.Sprintf(`{"zone":%q,"kind":"Hosted","hosted":%s}`, zone, dnsEnvHostedJSON))
	base := path + "/records"

	cases := []struct {
		name, typ string
		ttl       int64
		values    []string
	}{
		{"@", "TXT", 86400, []string{"v=spf1 -all"}},
		{"long." + zone, "TXT", 60, []string{strings.Repeat("t", 1024)}},
		{"_minecraft._tcp." + zone, "SRV", 300, []string{"10 5 25565 mc." + zone + "."}},
		{"mail." + zone, "A", 300, []string{"192.0.2.10", "192.0.2.11"}},
		{"mail6." + zone, "AAAA", 300, []string{"2001:db8::10"}},
		{"@", "MX", 300, []string{"10 mail." + zone}},
		{"@", "CAA", 300, []string{`0 issue "letsencrypt.org"`}},
		{"sub." + zone, "NS", 300, []string{"ns.other.net."}},
		{"www." + zone, "CNAME", 300, []string{"mail." + zone + "."}},
	}
	for i, c := range cases {
		vals := make([]string, 0, len(c.values))
		for _, v := range c.values {
			vals = append(vals, fmt.Sprintf("%q", v))
		}
		body := fmt.Sprintf(`{"name":%q,"type":%q,"ttl":%d,"values":[%s]}`, c.name, c.typ, c.ttl, strings.Join(vals, ","))
		rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, base, "application/json", body)
		if rr.Code != http.StatusCreated {
			t.Fatalf("case %d (%s %s): status = %d, want 201; body=%s", i, c.name, c.typ, rr.Code, rr.Body.String())
		}
	}

	rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodGet, base, "", "")
	items, _ := decodeDNSEnv(t, rr)["items"].([]any)
	if rr.Code != http.StatusOK || len(items) != len(cases) {
		t.Fatalf("list status = %d with %d items, want %d", rr.Code, len(items), len(cases))
	}
	for _, it := range items {
		m, _ := it.(map[string]any)
		if m["state"] != "Pending" || m["owner"] != "admin" {
			t.Fatalf("row = %v, want an admin row in the Pending state", m)
		}
	}

	// One value over the CRD limit is refused by the handler before the apiserver sees it.
	tooLong := fmt.Sprintf(`{"name":"over.%s","type":"TXT","values":[%q]}`, zone, strings.Repeat("t", 1025))
	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, base, "application/json", tooLong); rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("1025 character value status = %d, want 422; body=%s", rr.Code, rr.Body.String())
	}
}

// TestDNSZones_ImportRoundTrip imports a mixed zone file into a real zone and
// reads the result back through the list route.
func TestDNSZones_ImportRoundTrip(t *testing.T) {
	h, ns := dnsEnvRouter(t)
	zone := dnsEnvZone(t)
	dnsEnvCleanupZone(t, zone, ns)
	path := "/dns/zones/" + dnsEnvObjName(zone)
	dnsMoreCreateZone(t, h, fmt.Sprintf(`{"zone":%q,"kind":"Hosted","hosted":%s,"defaultTTL":900}`, zone, dnsEnvHostedJSON))

	file := strings.Join([]string{
		"$ORIGIN " + zone + ".",
		"@ IN SOA ns1 hostmaster ( 1 3600 600 86400 300 )",
		"@ IN NS ns1",
		"@ IN MX 10 mail",
		"mail 120 IN A 192.0.2.10",
		"     120 IN A 192.0.2.11",
		"www IN CNAME mail",
		"_minecraft._tcp IN SRV 0 5 25565 mail",
		"txt IN TXT \"v=spf1 ; -all\"",
		"bad IN A not-an-address",
		"other.net. IN A 192.0.2.99",
		"",
	}, "\n")
	rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, path+"/import", "text/plain", file)
	if rr.Code != http.StatusOK {
		t.Fatalf("import status = %d, want 200; body=%s", rr.Code, rr.Body.String())
	}
	res := decodeDNSEnv(t, rr)
	rejected, _ := res["rejected"].([]any)
	if res["parsed"] != float64(5) || res["ignored"] != float64(2) || len(rejected) != 2 {
		t.Fatalf("import result = %v, want parsed 5, ignored 2, two rejected", res)
	}

	rr = dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodGet, path+"/records", "", "")
	items, _ := decodeDNSEnv(t, rr)["items"].([]any)
	if rr.Code != http.StatusOK || len(items) != 5 {
		t.Fatalf("list status = %d with %d items, want 5; body=%s", rr.Code, len(items), rr.Body.String())
	}
	foundTXT := false
	checkedTargets := 0
	for _, it := range items {
		m, _ := it.(map[string]any)
		if m["name"] == "mail."+zone {
			vals, _ := m["values"].([]any)
			if len(vals) != 2 || m["ttl"] != float64(120) {
				t.Fatalf("mail row = %v, want two values at ttl 120", m)
			}
		}
		if m["name"] == "txt."+zone {
			foundTXT = true
		}
		// Relative targets of the file are stored as absolute names.
		wantTarget := map[string]string{
			zone + "|MX":                       "10 mail." + zone,
			"www." + zone + "|CNAME":           "mail." + zone,
			"_minecraft._tcp." + zone + "|SRV": "0 5 25565 mail." + zone,
		}[fmt.Sprint(m["name"], "|", m["type"])]
		if wantTarget != "" {
			if vals, _ := m["values"].([]any); len(vals) != 1 || vals[0] != wantTarget {
				t.Fatalf("row %v %v = %v, want the absolute target %q", m["name"], m["type"], m["values"], wantTarget)
			}
			checkedTargets++
		}
	}
	if checkedTargets != 3 {
		t.Fatalf("checked %d relative-target rows, want the MX, CNAME and SRV rows", checkedTargets)
	}
	if !foundTXT {
		t.Fatalf("items = %v, want the quoted TXT record", items)
	}

}
