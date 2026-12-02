//go:build envtest

// Modelled on security_settings_envtest_test.go: a dedicated router, a real
// apiserver (envtest) with the DNSZone and DNSRecordSet CRDs, and a user placed
// on the request context.

package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// dnsEnvAdmin holds the admin wildcard on every cluster.
func dnsEnvAdmin() *auth.User {
	return &auth.User{
		ID:       501,
		Username: "dns-admin",
		Role:     rbac.RoleAdmin,
		Perms: map[string]map[string]map[string]struct{}{
			"*": {"*": {"*": {}}},
		},
	}
}

// dnsEnvViewer holds an unrelated permission and no DNS access.
func dnsEnvViewer() *auth.User {
	return &auth.User{
		ID:       502,
		Username: "dns-viewer",
		Role:     rbac.RoleViewer,
		Perms: map[string]map[string]map[string]struct{}{
			"*": {"*": {"templates:read": {}}},
		},
	}
}

// dnsEnvRouter mounts the DNS routes on a dedicated router whose home cluster is
// the envtest apiserver. Its control-plane namespace is unique to the test.
func dnsEnvRouter(t *testing.T) (chi.Router, string) {
	t.Helper()
	ns := uniqueResourceName("dns-cp")
	if _, err := kubeC.Typed.CoreV1().Namespaces().Create(t.Context(),
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create control-plane namespace %s: %v", ns, err)
	}
	// The chart creates the DNS Secrets namespaces next to the control-plane one: TSIG
	// keys (OD-10) and one per provider (review 3, F14).
	for _, secretNS := range []string{dnsSecretNamespace(ns),
		dnsProviderSecretNamespace(ns, "cloudflare"), dnsProviderSecretNamespace(ns, "ovh"),
		dnsProviderSecretNamespace(ns, "hetzner"), dnsProviderSecretNamespace(ns, "rfc2136")} {
		if _, err := kubeC.Typed.CoreV1().Namespaces().Create(t.Context(),
			&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: secretNS}}, metav1.CreateOptions{}); err != nil {
			t.Fatalf("create DNS secrets namespace %s: %v", secretNS, err)
		}
	}
	reg := kube.NewRegistry(scope.DefaultCluster)
	reg.Set(scope.DefaultCluster, kubeC)
	reg.SetControlPlaneNamespace(ns)
	r := chi.NewRouter()
	MountDNS(r, reg)
	return r, ns
}

// dnsEnvDo sends one request to the router as u (nil for no user).
func dnsEnvDo(t *testing.T, h http.Handler, u *auth.User, method, path, contentType, body string) *httptest.ResponseRecorder {
	t.Helper()
	ctx := t.Context()
	if u != nil {
		ctx = auth.WithUser(ctx, u)
	}
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	req := httptest.NewRequestWithContext(ctx, method,
		path+sep+"cluster="+scope.DefaultCluster, strings.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Accept", "application/problem+json")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

// dnsEnvZone returns a unique lower-case zone under example.com.
func dnsEnvZone(t *testing.T) string {
	t.Helper()
	return uniqueResourceName("dz") + ".example.com"
}

// dnsEnvObjName is the DNSZone object name of a zone (dots become dashes).
func dnsEnvObjName(zone string) string {
	return strings.ReplaceAll(zone, ".", "-")
}

// dnsEnvCleanupZone deletes the zone object and its Admin set at test end.
// Cleanup runs after t.Context is cancelled, so it uses its own context.
func dnsEnvCleanupZone(t *testing.T, zone, ns string) {
	t.Cleanup(func() {
		ctx := context.Background()
		_ = kubeC.Dynamic.Resource(kube.GVRDNSRecordSet).Namespace(ns).
			Delete(ctx, adminSetName(dnsEnvObjName(zone)), metav1.DeleteOptions{})
		_ = kubeC.Dynamic.Resource(kube.GVRDNSZone).Delete(ctx, dnsEnvObjName(zone), metav1.DeleteOptions{})
	})
}

// hostedBody is a valid hosted block for tests.
const dnsEnvHostedJSON = `{"soa":{"mname":"ns1.example.com","rname":"hostmaster.example.com","refresh":3600,"retry":600,"expire":86400,"minimum":300},"nameservers":["ns1.example.com"]}`

func decodeDNSEnv(t *testing.T, rr *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %q: %v", rr.Body.String(), err)
	}
	return out
}

// TestDNSZones_CreateProviderNeverLeaksCredentials covers create, the
// credentialsSet flag, and the rule that no credential value reaches a response.
func TestDNSZones_CreateProviderNeverLeaksCredentials(t *testing.T) {
	h, ns := dnsEnvRouter(t)
	zone := dnsEnvZone(t)
	dnsEnvCleanupZone(t, zone, ns)
	const secret = "CANARY-api-token-7f3a"

	body := fmt.Sprintf(`{"zone":%q,"kind":"Provider","provider":"cloudflare","credentials":{"apiToken":%q}}`, zone, secret)
	rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, "/dns/zones", "application/json", body)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201; body=%s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), secret) {
		t.Fatal("create response leaks the credential value")
	}
	if got := decodeDNSEnv(t, rr)["credentialsSet"]; got != true {
		t.Fatalf("credentialsSet = %v, want true", got)
	}

	sec, err := kubeC.Typed.CoreV1().Secrets(dnsProviderSecretNamespace(ns, "cloudflare")).Get(t.Context(), dnsSecretName(dnsEnvObjName(zone)), metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get credentials secret: %v", err)
	}
	if sec.Labels[dnsProviderLabel] != "cloudflare" || sec.Labels[ManagedByLabel] != managedByValue {
		t.Fatalf("secret labels = %v, want the credentials and managed-by labels", sec.Labels)
	}

	rr = dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodGet, "/dns/zones/"+dnsEnvObjName(zone), "", "")
	if rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), secret) {
		t.Fatalf("get status = %d or leaked value; body=%s", rr.Code, rr.Body.String())
	}
}

// TestDNSZones_RejectsMissingCredentialKey checks that a 422 names the key and never the value.
func TestDNSZones_RejectsMissingCredentialKey(t *testing.T) {
	h, _ := dnsEnvRouter(t)
	zone := dnsEnvZone(t)
	body := fmt.Sprintf(`{"zone":%q,"kind":"Provider","provider":"ovh","credentials":{"endpoint":"ovh-eu","consumerKey":"CANARY-ck-91"}}`, zone)
	rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, "/dns/zones", "application/json", body)
	if rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422; body=%s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), "CANARY-ck-91") {
		t.Fatal("validation error leaks a credential value")
	}
}

// TestDNSZones_NonAdminForbidden checks that a signed-in user without the admin wildcard gets 403.
func TestDNSZones_NonAdminForbidden(t *testing.T) {
	h, _ := dnsEnvRouter(t)
	rr := dnsEnvDo(t, h, dnsEnvViewer(), http.MethodGet, "/dns/zones", "", "")
	if rr.Code != http.StatusForbidden {
		t.Fatalf("GET status = %d, want 403; body=%s", rr.Code, rr.Body.String())
	}
}

// TestDNSZones_DeleteKeepRecordsKeepsAdminSet checks that DELETE with keep_records=true
// removes the zone object and leaves its Admin record set in place. It does not
// observe the pause: the zone is gone by the time the response is read.
func TestDNSZones_DeleteKeepRecordsKeepsAdminSet(t *testing.T) {
	h, ns := dnsEnvRouter(t)
	zone := dnsEnvZone(t)
	dnsEnvCleanupZone(t, zone, ns)
	body := fmt.Sprintf(`{"zone":%q,"kind":"Hosted","hosted":%s}`, zone, dnsEnvHostedJSON)
	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, "/dns/zones", "application/json", body); rr.Code != http.StatusCreated {
		t.Fatalf("create hosted status = %d; body=%s", rr.Code, rr.Body.String())
	}
	rec := fmt.Sprintf(`{"name":%q,"type":"A","ttl":300,"values":["192.0.2.10"]}`, "www."+zone)
	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, "/dns/zones/"+dnsEnvObjName(zone)+"/records", "application/json", rec); rr.Code != http.StatusCreated {
		t.Fatalf("create record status = %d; body=%s", rr.Code, rr.Body.String())
	}

	rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodDelete, "/dns/zones/"+dnsEnvObjName(zone)+"?keep_records=true", "", "")
	if rr.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d, want 204; body=%s", rr.Code, rr.Body.String())
	}
	if _, err := kubeC.Dynamic.Resource(kube.GVRDNSZone).Get(t.Context(), dnsEnvObjName(zone), metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("zone still present after delete: %v", err)
	}
	if _, err := kubeC.Dynamic.Resource(kube.GVRDNSRecordSet).Namespace(ns).Get(t.Context(), adminSetName(dnsEnvObjName(zone)), metav1.GetOptions{}); err != nil {
		t.Fatalf("admin record set removed with keep_records=true: %v", err)
	}
}

// TestDNSZones_HostedRecordsCRUD walks one hosted record through create,
// duplicate refusal, update and delete.
func TestDNSZones_HostedRecordsCRUD(t *testing.T) {
	h, ns := dnsEnvRouter(t)
	zone := dnsEnvZone(t)
	dnsEnvCleanupZone(t, zone, ns)
	body := fmt.Sprintf(`{"zone":%q,"kind":"Hosted","hosted":%s}`, zone, dnsEnvHostedJSON)
	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, "/dns/zones", "application/json", body); rr.Code != http.StatusCreated {
		t.Fatalf("create hosted status = %d; body=%s", rr.Code, rr.Body.String())
	}
	base := "/dns/zones/" + dnsEnvObjName(zone) + "/records"
	mc := "mc." + zone

	rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, base, "application/json",
		fmt.Sprintf(`{"name":%q,"type":"A","ttl":300,"values":["192.0.2.20"]}`, mc))
	if rr.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201; body=%s", rr.Code, rr.Body.String())
	}
	id, _ := decodeDNSEnv(t, rr)["id"].(string)
	if id == "" {
		t.Fatal("created row has no id")
	}

	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, base, "application/json",
		fmt.Sprintf(`{"name":%q,"type":"A","ttl":300,"values":["192.0.2.21"]}`, mc)); rr.Code != http.StatusConflict {
		t.Fatalf("duplicate create status = %d, want 409", rr.Code)
	}

	rr = dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodGet, base, "", "")
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"owner":"admin"`) {
		t.Fatalf("list status = %d; body=%s", rr.Code, rr.Body.String())
	}

	rr = dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPut, base+"/"+id, "application/json", `{"ttl":600,"values":["192.0.2.22"]}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("update status = %d, want 200; body=%s", rr.Code, rr.Body.String())
	}

	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodDelete, base+"/"+id, "", ""); rr.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d, want 204; body=%s", rr.Code, rr.Body.String())
	}
}

// TestDNSZones_UpdateRecordKeepsTTLWhenOmitted checks that a PUT without ttl keeps
// the record's existing TTL, and that a non-zero ttl in the request overwrites it.
func TestDNSZones_UpdateRecordKeepsTTLWhenOmitted(t *testing.T) {
	h, ns := dnsEnvRouter(t)
	zone := dnsEnvZone(t)
	dnsEnvCleanupZone(t, zone, ns)
	body := fmt.Sprintf(`{"zone":%q,"kind":"Hosted","hosted":%s}`, zone, dnsEnvHostedJSON)
	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, "/dns/zones", "application/json", body); rr.Code != http.StatusCreated {
		t.Fatalf("create hosted status = %d; body=%s", rr.Code, rr.Body.String())
	}
	base := "/dns/zones/" + dnsEnvObjName(zone) + "/records"

	rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, base, "application/json",
		fmt.Sprintf(`{"name":%q,"type":"A","ttl":900,"values":["192.0.2.70"]}`, "ttl."+zone))
	if rr.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201; body=%s", rr.Code, rr.Body.String())
	}
	id, _ := decodeDNSEnv(t, rr)["id"].(string)

	rr = dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPut, base+"/"+id, "application/json", `{"values":["192.0.2.71"]}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("update without ttl status = %d, want 200; body=%s", rr.Code, rr.Body.String())
	}
	if got := decodeDNSEnv(t, rr)["ttl"]; got != float64(900) {
		t.Fatalf("ttl after update without ttl = %v, want the existing 900", got)
	}

	rr = dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPut, base+"/"+id, "application/json", `{"ttl":600,"values":["192.0.2.72"]}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("update with ttl status = %d, want 200; body=%s", rr.Code, rr.Body.String())
	}
	if got := decodeDNSEnv(t, rr)["ttl"]; got != float64(600) {
		t.Fatalf("ttl after update with ttl 600 = %v, want 600", got)
	}
}

// TestDNSZones_CreateRefusesExistingCredentialsSecret checks that a Provider zone
// create refuses, with 409, when its credentials Secret name is already taken. The
// existing Secret keeps its data, so the create never overwrites it.
func TestDNSZones_CreateRefusesExistingCredentialsSecret(t *testing.T) {
	h, ns := dnsEnvRouter(t)
	zone := dnsEnvZone(t)
	dnsEnvCleanupZone(t, zone, ns)
	secName := dnsSecretName(dnsEnvObjName(zone))
	const oldValue = "OLD-api-token-1c9e"
	const newValue = "NEW-api-token-5d2b"

	pre := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      secName,
			Namespace: dnsProviderSecretNamespace(ns, "cloudflare"),
			Labels:    map[string]string{dnsProviderLabel: "cloudflare", ManagedByLabel: managedByValue},
		},
		Type: corev1.SecretTypeOpaque,
		Data: map[string][]byte{"apiToken": []byte(oldValue)},
	}
	if _, err := kubeC.Typed.CoreV1().Secrets(dnsProviderSecretNamespace(ns, "cloudflare")).Create(t.Context(), pre, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create existing credentials secret: %v", err)
	}
	t.Cleanup(func() {
		_ = kubeC.Typed.CoreV1().Secrets(dnsProviderSecretNamespace(ns, "cloudflare")).Delete(context.Background(), secName, metav1.DeleteOptions{})
	})

	body := fmt.Sprintf(`{"zone":%q,"kind":"Provider","provider":"cloudflare","credentials":{"apiToken":%q}}`, zone, newValue)
	rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, "/dns/zones", "application/json", body)
	if rr.Code != http.StatusConflict {
		t.Fatalf("create over existing secret status = %d, want 409; body=%s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), newValue) || strings.Contains(rr.Body.String(), oldValue) {
		t.Fatal("conflict response leaks a credential value")
	}

	sec, err := kubeC.Typed.CoreV1().Secrets(dnsProviderSecretNamespace(ns, "cloudflare")).Get(t.Context(), secName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get existing credentials secret: %v", err)
	}
	if got := string(sec.Data["apiToken"]); got != oldValue {
		t.Fatal("zone create overwrote a credentials Secret it did not create")
	}

	_, err = kubeC.Dynamic.Resource(kube.GVRDNSZone).Get(t.Context(), dnsEnvObjName(zone), metav1.GetOptions{})
	if !apierrors.IsNotFound(err) {
		t.Fatalf("zone created despite the refused secret: %v", err)
	}
}

// TestDNSZones_RejectsInvalidRecordValues checks the per-type value syntax on the
// record routes and on the import. A rejected value gets a 422 that names values[0].
func TestDNSZones_RejectsInvalidRecordValues(t *testing.T) {
	h, ns := dnsEnvRouter(t)
	zone := dnsEnvZone(t)
	dnsEnvCleanupZone(t, zone, ns)
	body := fmt.Sprintf(`{"zone":%q,"kind":"Hosted","hosted":%s}`, zone, dnsEnvHostedJSON)
	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, "/dns/zones", "application/json", body); rr.Code != http.StatusCreated {
		t.Fatalf("create hosted status = %d; body=%s", rr.Code, rr.Body.String())
	}
	importURL := "/dns/zones/" + dnsEnvObjName(zone) + "/import"

	// The import keeps the valid line and reports the invalid one.
	file := "bad IN AAAA 192.0.2.9\ngood IN A 192.0.2.50\n"
	rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, importURL, "text/plain", file)
	if rr.Code != http.StatusOK {
		t.Fatalf("import status = %d, want 200; body=%s", rr.Code, rr.Body.String())
	}
	res := decodeDNSEnv(t, rr)
	rejected, _ := res["rejected"].([]any)
	if res["parsed"] != float64(1) || len(rejected) != 1 {
		t.Fatalf("import result = %v, want parsed=1 and one rejected line", res)
	}

	base := "/dns/zones/" + dnsEnvObjName(zone) + "/records"
	bad := []struct{ typ, value string }{
		{"A", "2001:db8::1"},
		{"A", "::ffff:192.0.2.1"},
		{"A", "192.0.2"},
		{"AAAA", "192.0.2.1"},
		{"AAAA", "::ffff:192.0.2.1"},
		{"CNAME", "not a host!"},
		{"NS", "-bad-.example.com"},
		{"MX", "mail.example.com"},
		{"MX", "70000 mail.example.com"},
		{"SRV", "1 2 3"},
		{"SRV", "1 2 70000 target.example.com"},
	}
	for i, c := range bad {
		payload, err := json.Marshal(map[string]any{
			"name":   fmt.Sprintf("bad%d.%s", i, zone),
			"type":   c.typ,
			"ttl":    300,
			"values": []string{c.value},
		})
		if err != nil {
			t.Fatalf("encode case %d: %v", i, err)
		}
		rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, base, "application/json", string(payload))
		if rr.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s %q: status = %d, want 422; body=%s", c.typ, c.value, rr.Code, rr.Body.String())
		}
		if !strings.Contains(rr.Body.String(), "values[0]") {
			t.Fatalf("%s %q: 422 does not name the field; body=%s", c.typ, c.value, rr.Body.String())
		}
	}

	ok := fmt.Sprintf(`{"name":%q,"type":"A","ttl":300,"values":["192.0.2.80"]}`, "ok."+zone)
	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, base, "application/json", ok); rr.Code != http.StatusCreated {
		t.Fatalf("valid A create status = %d, want 201; body=%s", rr.Code, rr.Body.String())
	}
}

// TestDNSZones_AdminRecordCannotShadowServerRecord checks that an Admin record
// cannot take the name and type of a GameServer record routed to the same zone.
func TestDNSZones_AdminRecordCannotShadowServerRecord(t *testing.T) {
	h, ns := dnsEnvRouter(t)
	zone := dnsEnvZone(t)
	dnsEnvCleanupZone(t, zone, ns)
	body := fmt.Sprintf(`{"zone":%q,"kind":"Hosted","hosted":%s}`, zone, dnsEnvHostedJSON)
	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, "/dns/zones", "application/json", body); rr.Code != http.StatusCreated {
		t.Fatalf("create hosted status = %d; body=%s", rr.Code, rr.Body.String())
	}

	// A GameServer record set that the hub has routed to the zone (status.records).
	setName := uniqueResourceName("gs-www")
	serverSet := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "DNSRecordSet",
		"metadata":   map[string]any{"name": setName, "namespace": ns},
		"spec": map[string]any{
			"owner": map[string]any{"kind": "GameServer", "name": "mc-server"},
			"records": []any{map[string]any{
				"name": "www." + zone, "type": "A", "ttl": int64(300), "values": []any{"192.0.2.60"},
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
		"name": "www." + zone, "type": "A", "zone": zone, "state": "Published",
	}}}
	if _, err := sets.UpdateStatus(t.Context(), created, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("route gameserver record to zone: %v", err)
	}

	base := "/dns/zones/" + dnsEnvObjName(zone) + "/records"
	shadow := fmt.Sprintf(`{"name":%q,"type":"A","ttl":300,"values":["192.0.2.61"]}`, "www."+zone)
	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, base, "application/json", shadow); rr.Code != http.StatusConflict {
		t.Fatalf("create shadowing admin record status = %d, want 409; body=%s", rr.Code, rr.Body.String())
	}

	rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, base, "application/json",
		fmt.Sprintf(`{"name":%q,"type":"A","ttl":300,"values":["192.0.2.62"]}`, "mc."+zone))
	if rr.Code != http.StatusCreated {
		t.Fatalf("create admin record status = %d, want 201; body=%s", rr.Code, rr.Body.String())
	}
	id, _ := decodeDNSEnv(t, rr)["id"].(string)

	rename := fmt.Sprintf(`{"name":%q,"values":["192.0.2.63"]}`, "www."+zone)
	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPut, base+"/"+id, "application/json", rename); rr.Code != http.StatusConflict {
		t.Fatalf("rename onto server record status = %d, want 409; body=%s", rr.Code, rr.Body.String())
	}
}

// TestDNSZones_ImportOnceAndLimits covers the one-time import, the 1 MiB
// body limit, and the 64 record-set limit.
func TestDNSZones_ImportOnceAndLimits(t *testing.T) {
	h, ns := dnsEnvRouter(t)
	zone := dnsEnvZone(t)
	dnsEnvCleanupZone(t, zone, ns)
	body := fmt.Sprintf(`{"zone":%q,"kind":"Hosted","hosted":%s}`, zone, dnsEnvHostedJSON)
	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, "/dns/zones", "application/json", body); rr.Code != http.StatusCreated {
		t.Fatalf("create hosted status = %d; body=%s", rr.Code, rr.Body.String())
	}
	importURL := "/dns/zones/" + dnsEnvObjName(zone) + "/import"

	file := "$TTL 300\n@ IN SOA ns1 hostmaster ( 1 3600 600 86400 300 )\n@ IN NS ns1\nwww IN A 192.0.2.30\n\tIN A 192.0.2.31\n"
	rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, importURL, "text/plain", file)
	if rr.Code != http.StatusOK {
		t.Fatalf("import status = %d, want 200; body=%s", rr.Code, rr.Body.String())
	}
	res := decodeDNSEnv(t, rr)
	if res["parsed"] != float64(1) || res["ignored"] != float64(2) {
		t.Fatalf("import result = %v, want parsed=1 ignored=2 (SOA and apex NS)", res)
	}

	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, importURL, "text/plain", file); rr.Code != http.StatusConflict {
		t.Fatalf("second import status = %d, want 409", rr.Code)
	}

	oversize := strings.Repeat("a", 1<<20+1)
	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, importURL, "text/plain", oversize); rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize import status = %d, want 413", rr.Code)
	}

	// 65 distinct names exceed the 64 record-set limit: the whole import is refused.
	zone2 := dnsEnvZone(t)
	dnsEnvCleanupZone(t, zone2, ns)
	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, "/dns/zones", "application/json",
		fmt.Sprintf(`{"zone":%q,"kind":"Hosted","hosted":%s}`, zone2, dnsEnvHostedJSON)); rr.Code != http.StatusCreated {
		t.Fatalf("create second hosted status = %d; body=%s", rr.Code, rr.Body.String())
	}
	var many strings.Builder
	for i := range 65 {
		fmt.Fprintf(&many, "h%d IN A 192.0.2.%d\n", i, i+1)
	}
	if rr := dnsEnvDo(t, h, dnsEnvAdmin(), http.MethodPost, "/dns/zones/"+dnsEnvObjName(zone2)+"/import", "text/plain", many.String()); rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("65-set import status = %d, want 422; body=%s", rr.Code, rr.Body.String())
	}
}
