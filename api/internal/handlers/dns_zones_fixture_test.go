// Shared fixture of the DNS unit tests (no build tag): the /dns routes served
// over fake dynamic and typed clients, so handler branches that need no real
// apiserver run in plain `go test`.

package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

const (
	dnsFxNS = "gp-system"
	// dnsFxSecretNS is where the hosted zones' TSIG Secrets of the home cluster live (OD-10).
	dnsFxSecretNS = dnsFxNS + "-dns"
	// dnsFxCloudflareNS is where the home cluster's cloudflare credentials live (review 3, F14).
	dnsFxCloudflareNS = dnsFxNS + "-dns-cloudflare"
	// dnsFxOVHNS is where the home cluster's ovh credentials live (review 3, F14).
	dnsFxOVHNS  = dnsFxNS + "-dns-ovh"
	dnsFxHosted = `{"soa":{"mname":"ns1.example.com","rname":"hostmaster.example.com","refresh":3600,"retry":600,"expire":86400,"minimum":300},"nameservers":["ns1.example.com"]}`
)

// dnsFx is the home cluster of one test: fake clients behind a registry and a router.
type dnsFx struct {
	t     *testing.T
	reg   *kube.Registry
	dyn   *dynamicfake.FakeDynamicClient
	typed *kubefake.Clientset
	h     http.Handler
}

// dnsFxNewClient builds a kube.Client over fake dynamic and typed clients that
// know the DNS and Cluster resources.
func dnsFxNewClient(objs ...runtime.Object) (*kube.Client, *dynamicfake.FakeDynamicClient, *kubefake.Clientset) {
	gvkr := map[schema.GroupVersionResource]string{
		kube.GVRCluster:      "ClusterList",
		kube.GVRDNSZone:      "DNSZoneList",
		kube.GVRDNSRecordSet: "DNSRecordSetList",
	}
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), gvkr, objs...)
	typed := kubefake.NewClientset()
	return &kube.Client{Dynamic: dyn, Typed: typed}, dyn, typed
}

// newDNSFx mounts the DNS routes on a router whose home cluster holds objs.
func newDNSFx(t *testing.T, objs ...runtime.Object) *dnsFx {
	t.Helper()
	c, dyn, typed := dnsFxNewClient(objs...)
	reg := kube.NewRegistry(scope.DefaultCluster)
	reg.Set(scope.DefaultCluster, c)
	reg.SetControlPlaneNamespace(dnsFxNS)
	r := chi.NewRouter()
	MountDNS(r, reg)
	return &dnsFx{t: t, reg: reg, dyn: dyn, typed: typed, h: r}
}

// addCluster registers a remote cluster (its Cluster registration lives in the
// home cluster) and returns its fake clients.
func (f *dnsFx) addCluster(id, ns string, objs ...runtime.Object) (*dynamicfake.FakeDynamicClient, *kubefake.Clientset) {
	f.t.Helper()
	spec := map[string]any{}
	if ns != "" {
		spec["controlPlaneNamespace"] = ns
	}
	registration := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "Cluster",
		"metadata":   map[string]any{"name": id},
		"spec":       spec,
	}}
	if _, err := f.dyn.Resource(kube.GVRCluster).Create(f.t.Context(), registration, metav1.CreateOptions{}); err != nil {
		f.t.Fatalf("create cluster registration %s: %v", id, err)
	}
	c, dyn, typed := dnsFxNewClient(objs...)
	f.reg.Set(id, c)
	return dyn, typed
}

// target is the home cluster as the handlers' dnsTarget.
func (f *dnsFx) target() dnsTarget {
	return dnsTarget{id: scope.DefaultCluster, client: &kube.Client{Dynamic: f.dyn, Typed: f.typed}, ns: dnsFxNS, secretNS: dnsFxSecretNS}
}

// do sends one request as u (nil for no user). Bodies are JSON unless the path ends in /import.
func (f *dnsFx) do(u *auth.User, method, path, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	ctx := f.t.Context()
	if u != nil {
		ctx = auth.WithUser(ctx, u)
	}
	req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
	req.Header.Set("Accept", "application/problem+json")
	if body != "" && !strings.Contains(path, "/import") {
		req.Header.Set("Content-Type", "application/json")
	}
	rr := httptest.NewRecorder()
	f.h.ServeHTTP(rr, req)
	return rr
}

// admin sends one request as the cluster-wide admin.
func (f *dnsFx) admin(method, path, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.do(dnsFxAdmin(), method, path, body)
}

// dnsFxAdmin holds the admin wildcard on every cluster.
func dnsFxAdmin() *auth.User {
	return &auth.User{
		ID:       601,
		Username: "dnsfx-admin",
		Role:     rbac.RoleAdmin,
		Perms:    map[string]map[string]map[string]struct{}{"*": {"*": {"*": {}}}},
	}
}

// dnsFxHomeAdmin holds the admin wildcard on the home cluster only.
func dnsFxHomeAdmin() *auth.User {
	return &auth.User{
		ID:       602,
		Username: "dnsfx-home-admin",
		Role:     rbac.RoleAdmin,
		Perms:    map[string]map[string]map[string]struct{}{scope.DefaultCluster: {"*": {"*": {}}}},
	}
}

// dnsFxViewer holds no DNS access.
func dnsFxViewer() *auth.User {
	return &auth.User{
		ID:       603,
		Username: "dnsfx-viewer",
		Role:     rbac.RoleViewer,
		Perms:    map[string]map[string]map[string]struct{}{"*": {"*": {"templates:read": {}}}},
	}
}

// dnsFxWant fails the test unless rr has the status and, when msgID is set, the problem message id.
func dnsFxWant(t *testing.T, rr *httptest.ResponseRecorder, status int, msgID string) {
	t.Helper()
	if rr.Code != status {
		t.Fatalf("status = %d, want %d; body=%s", rr.Code, status, rr.Body.String())
	}
	if msgID == "" {
		return
	}
	var problem struct {
		MessageID string `json:"messageId"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &problem); err != nil {
		t.Fatalf("decode problem %q: %v", rr.Body.String(), err)
	}
	if problem.MessageID != msgID {
		t.Fatalf("messageId = %q, want %q; body=%s", problem.MessageID, msgID, rr.Body.String())
	}
}

// dnsFxJSON decodes a JSON object response.
func dnsFxJSON(t *testing.T, rr *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %q: %v", rr.Body.String(), err)
	}
	return out
}

// dnsFxMsgID is the message id of a *httperr.Message in err's chain, or "".
func dnsFxMsgID(err error) string {
	var m *httperr.Message
	if errors.As(err, &m) {
		return m.ID
	}
	return ""
}

// dnsFxReactorTarget is what both fake clients offer.
type dnsFxReactorTarget interface {
	PrependReactor(verb, resource string, reaction clienttesting.ReactionFunc)
}

// dnsFxFail makes every verb call on resource return err.
func dnsFxFail(c dnsFxReactorTarget, verb, resource string, err error) {
	c.PrependReactor(verb, resource, func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, err
	})
}

// dnsFxObjName is the DNSZone object name of a zone.
func dnsFxObjName(zone string) string {
	return strings.ReplaceAll(zone, ".", "-")
}

// dnsFxHostedMap is a valid spec.hosted map.
func dnsFxHostedMap() map[string]any {
	return map[string]any{
		"soa": map[string]any{
			"mname": "ns1.example.com", "rname": "hostmaster.example.com",
			"refresh": int64(3600), "retry": int64(600), "expire": int64(86400), "minimum": int64(300),
		},
		"nameservers": []any{"ns1.example.com"},
	}
}

// dnsFxZoneObj builds a DNSZone with the given spec fields on top of zone and kind.
func dnsFxZoneObj(name, zone, kind string, extra map[string]any) *unstructured.Unstructured {
	spec := map[string]any{"zone": zone, "kind": kind}
	for k, v := range extra {
		spec[k] = v
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "DNSZone",
		"metadata":   map[string]any{"name": name},
		"spec":       spec,
	}}
}

// dnsFxProviderZone is a Provider zone whose credentials Secret is dns-<name>.
func dnsFxProviderZone(zone, provider string) *unstructured.Unstructured {
	name := dnsFxObjName(zone)
	return dnsFxZoneObj(name, zone, "Provider", map[string]any{
		"provider": provider, "credentialsSecretRef": "dns-" + name, "defaultTTL": int64(300),
	})
}

// dnsFxHostedZone is a Hosted zone with a valid hosted block.
func dnsFxHostedZone(zone string) *unstructured.Unstructured {
	return dnsFxZoneObj(dnsFxObjName(zone), zone, "Hosted", map[string]any{
		"hosted": dnsFxHostedMap(), "defaultTTL": int64(300),
	})
}

// dnsFxSecret is a typed Secret.
func dnsFxSecret(ns, name string, labels map[string]string, data map[string][]byte) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: labels},
		Type:       corev1.SecretTypeOpaque,
		Data:       data,
	}
}

// dnsFxManagedLabels are the labels of a credentials Secret that Gameplane wrote.
func dnsFxManagedLabels(provider string) map[string]string {
	return map[string]string{dnsProviderLabel: provider, ManagedByLabel: managedByValue}
}

// dnsFxRec is one spec.records item as unstructured JSON values.
func dnsFxRec(name, typ string, ttl int64, values ...string) map[string]any {
	vs := make([]any, 0, len(values))
	for _, v := range values {
		vs = append(vs, v)
	}
	return map[string]any{"name": name, "type": typ, "ttl": ttl, "values": vs}
}

// dnsFxStatus is one status.records item.
func dnsFxStatus(zone, name, typ, state string) map[string]any {
	return map[string]any{"name": name, "type": typ, "zone": zone, "state": state}
}

// dnsFxSet builds a DNSRecordSet. status may be nil.
func dnsFxSet(ns, name, ownerKind, zone string, records, status []any) *unstructured.Unstructured {
	obj := map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "DNSRecordSet",
		"metadata":   map[string]any{"name": name, "namespace": ns},
		"spec": map[string]any{
			"owner":   map[string]any{"kind": ownerKind},
			"zone":    zone,
			"records": records,
		},
	}
	if status != nil {
		obj["status"] = map[string]any{"records": status}
	}
	return &unstructured.Unstructured{Object: obj}
}

// dnsFxAdminSet is the Admin record set of a zone, in the control-plane namespace.
func dnsFxAdminSet(zone string, records, status []any) *unstructured.Unstructured {
	return dnsFxSet(dnsFxNS, adminSetName(dnsFxObjName(zone)), "Admin", zone, records, status)
}

// dnsFxServerSet is a GameServer record set that the hub has routed to zone.
func dnsFxServerSet(setName, zone string, records, status []any) *unstructured.Unstructured {
	return dnsFxSet("games", setName, "GameServer", zone, records, status)
}

// adminRecords reads back the Admin record set of a zone.
func (f *dnsFx) adminRecords(ctx context.Context, zone string) []dnsRecord {
	f.t.Helper()
	set, err := getAdminSet(ctx, f.target(), dnsFxObjName(zone))
	if err != nil {
		f.t.Fatalf("get admin set: %v", err)
	}
	if set == nil {
		f.t.Fatalf("admin set of %s does not exist", zone)
	}
	recs, err := specRecords(set)
	if err != nil {
		f.t.Fatalf("decode admin records: %v", err)
	}
	return recs
}

// zoneExists reports whether a DNSZone object is stored on the home cluster.
func (f *dnsFx) zoneExists(name string) bool {
	f.t.Helper()
	_, err := f.dyn.Resource(kube.GVRDNSZone).Get(f.t.Context(), name, metav1.GetOptions{})
	return err == nil
}

// secretExists reports whether a Secret is stored in the DNS Secrets namespace of the home cluster.
func (f *dnsFx) secretExists(name string) bool {
	f.t.Helper()
	_, err := f.typed.CoreV1().Secrets(dnsFxCloudflareNS).Get(f.t.Context(), name, metav1.GetOptions{})
	return err == nil
}
