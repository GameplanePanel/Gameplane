// Unit tests (no build tag) of the /dns/zones routes of dns_zones.go over fake
// dynamic and typed clients: access checks, cluster selection, create with
// rollback, patch, delete and the test route.

package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	clienttesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

const (
	dnsFxCloudflareBody = `{"zone":"example.com","kind":"Provider","provider":"cloudflare","credentials":{"apiToken":"CANARY-token-1"}}`
	dnsFxZonePath       = "/dns/zones/example-com"
)

// dnsFxCapturePatches records the body of every patch of resource, without handling it.
func dnsFxCapturePatches(c dnsFxReactorTarget, resource string) *[]string {
	got := []string{}
	c.PrependReactor("patch", resource, func(a clienttesting.Action) (bool, runtime.Object, error) {
		if p, ok := a.(clienttesting.PatchAction); ok {
			got = append(got, string(p.GetPatch()))
		}
		return false, nil, nil
	})
	return &got
}

func TestDNSRoutesAreAdminOnly(t *testing.T) {
	routes := []struct{ method, path, body string }{
		{http.MethodGet, "/dns/zones", ""},
		{http.MethodPost, "/dns/zones", dnsFxCloudflareBody},
		{http.MethodGet, dnsFxZonePath, ""},
		{http.MethodPatch, dnsFxZonePath, `{"paused":true}`},
		{http.MethodDelete, dnsFxZonePath, ""},
		{http.MethodPost, dnsFxZonePath + "/test", ""},
		{http.MethodGet, dnsFxZonePath + "/records", ""},
		{http.MethodPost, dnsFxZonePath + "/records", `{"name":"a.example.com","type":"A","values":["192.0.2.1"]}`},
		{http.MethodPut, dnsFxZonePath + "/records/0123456789abcdef", `{"values":["192.0.2.1"]}`},
		{http.MethodDelete, dnsFxZonePath + "/records/0123456789abcdef", ""},
		{http.MethodPost, dnsFxZonePath + "/import", "www IN A 192.0.2.1"},
	}
	callers := []struct {
		name string
		user *auth.User
	}{
		{name: "viewer", user: dnsFxViewer()},
		{name: "anonymous", user: nil},
	}
	for _, c := range callers {
		for _, rt := range routes {
			t.Run(c.name+" "+rt.method+" "+rt.path, func(t *testing.T) {
				f := newDNSFx(t, dnsFxHostedZone("example.com"))
				rr := f.do(c.user, rt.method, rt.path, rt.body)
				dnsFxWant(t, rr, http.StatusForbidden, "server.forbidden")
			})
		}
	}

	t.Run("an admin of the home cluster only is refused on another cluster", func(t *testing.T) {
		f := newDNSFx(t)
		f.addCluster("edge", "gp-edge")
		rr := f.do(dnsFxHomeAdmin(), http.MethodGet, "/dns/zones?cluster=edge", "")
		dnsFxWant(t, rr, http.StatusForbidden, "server.forbidden")
		rr = f.do(dnsFxHomeAdmin(), http.MethodGet, "/dns/zones", "")
		dnsFxWant(t, rr, http.StatusOK, "")
	})
}

func TestDNSClusterSelection(t *testing.T) {
	t.Run("unknown cluster", func(t *testing.T) {
		f := newDNSFx(t)
		dnsFxWant(t, f.admin(http.MethodGet, "/dns/zones?cluster=nope", ""), http.StatusBadRequest, "server.cluster_forbidden")
	})

	t.Run("cluster without a client", func(t *testing.T) {
		f := newDNSFx(t)
		f.reg.Set("bare", &kube.Client{})
		dnsFxWant(t, f.admin(http.MethodGet, "/dns/zones?cluster=bare", ""), http.StatusBadGateway, "")
	})

	t.Run("cluster without a registration", func(t *testing.T) {
		f := newDNSFx(t)
		c, _, _ := dnsFxNewClient()
		f.reg.Set("ghost", c)
		dnsFxWant(t, f.admin(http.MethodGet, "/dns/zones?cluster=ghost", ""), http.StatusBadGateway, "")
	})

	t.Run("remote cluster with its own namespace", func(t *testing.T) {
		f := newDNSFx(t, dnsFxProviderZone("home.example.com", "cloudflare"))
		_, typed := f.addCluster("edge", "gp-edge", dnsFxProviderZone("edge.example.com", "cloudflare"))
		if _, err := typed.CoreV1().Secrets("gp-edge-dns-cloudflare").Create(t.Context(),
			dnsFxSecret("gp-edge-dns-cloudflare", "dns-edge-example-com", dnsFxManagedLabels("cloudflare"), map[string][]byte{"apiToken": []byte("t")}), metav1.CreateOptions{}); err != nil {
			t.Fatalf("seed secret: %v", err)
		}
		rr := f.admin(http.MethodGet, "/dns/zones?cluster=edge", "")
		dnsFxWant(t, rr, http.StatusOK, "")
		items, _ := dnsFxJSON(t, rr)["items"].([]any)
		if len(items) != 1 {
			t.Fatalf("items = %v, want only the edge zone", items)
		}
		item, _ := items[0].(map[string]any)
		if item["zone"] != "edge.example.com" || item["cluster"] != "edge" || item["credentialsSet"] != true {
			t.Fatalf("item = %v", item)
		}
	})

	t.Run("remote cluster without a namespace uses the default one", func(t *testing.T) {
		f := newDNSFx(t)
		_, typed := f.addCluster("edge", "", dnsFxProviderZone("edge.example.com", "cloudflare"))
		if _, err := typed.CoreV1().Secrets(dnsProviderSecretNamespace(defaultRemoteControlPlaneNamespace, "cloudflare")).Create(t.Context(),
			dnsFxSecret(dnsProviderSecretNamespace(defaultRemoteControlPlaneNamespace, "cloudflare"), "dns-edge-example-com", dnsFxManagedLabels("cloudflare"), map[string][]byte{"apiToken": []byte("t")}), metav1.CreateOptions{}); err != nil {
			t.Fatalf("seed secret: %v", err)
		}
		rr := f.admin(http.MethodGet, "/dns/zones/edge-example-com?cluster=edge", "")
		dnsFxWant(t, rr, http.StatusOK, "")
		if got := dnsFxJSON(t, rr)["credentialsSet"]; got != true {
			t.Fatalf("credentialsSet = %v, want true from the default namespace", got)
		}
	})
}

func TestDNSZonesList(t *testing.T) {
	t.Run("lists every zone with its credentials flag", func(t *testing.T) {
		f := newDNSFx(t, dnsFxProviderZone("a.example.com", "cloudflare"), dnsFxHostedZone("b.example.com"))
		if _, err := f.typed.CoreV1().Secrets(dnsFxCloudflareNS).Create(t.Context(),
			dnsFxSecret(dnsFxCloudflareNS, "dns-a-example-com", dnsFxManagedLabels("cloudflare"), map[string][]byte{"apiToken": []byte("t")}), metav1.CreateOptions{}); err != nil {
			t.Fatalf("seed secret: %v", err)
		}
		rr := f.admin(http.MethodGet, "/dns/zones", "")
		dnsFxWant(t, rr, http.StatusOK, "")
		items, _ := dnsFxJSON(t, rr)["items"].([]any)
		if len(items) != 2 {
			t.Fatalf("items = %v, want two zones", items)
		}
		byZone := map[string]map[string]any{}
		for _, it := range items {
			m, _ := it.(map[string]any)
			byZone[m["zone"].(string)] = m
		}
		if byZone["a.example.com"]["credentialsSet"] != true || byZone["b.example.com"]["credentialsSet"] != false {
			t.Fatalf("credentialsSet flags = %v", byZone)
		}
		if byZone["b.example.com"]["kind"] != "Hosted" || byZone["b.example.com"]["state"] != "Pending" {
			t.Fatalf("hosted item = %v", byZone["b.example.com"])
		}
	})

	t.Run("no zones is an empty array", func(t *testing.T) {
		f := newDNSFx(t)
		rr := f.admin(http.MethodGet, "/dns/zones", "")
		dnsFxWant(t, rr, http.StatusOK, "")
		if !strings.Contains(rr.Body.String(), `"items":[]`) {
			t.Fatalf("body = %s, want an empty items array", rr.Body.String())
		}
	})

	t.Run("list error", func(t *testing.T) {
		f := newDNSFx(t)
		dnsFxFail(f.dyn, "list", "dnszones", errors.New("apiserver down"))
		dnsFxWant(t, f.admin(http.MethodGet, "/dns/zones", ""), http.StatusInternalServerError, "")
	})

	t.Run("missing DNS CRD reads as not found", func(t *testing.T) {
		f := newDNSFx(t)
		dnsFxFail(f.dyn, "list", "dnszones", &meta.NoResourceMatchError{PartialResource: kube.GVRDNSZone})
		dnsFxWant(t, f.admin(http.MethodGet, "/dns/zones", ""), http.StatusNotFound, "")
	})

	t.Run("DNS layer off: a 403 on DNSZone reads as not found", func(t *testing.T) {
		f := newDNSFx(t)
		dnsFxFail(f.dyn, "list", "dnszones", apierrors.NewForbidden(kube.GVRDNSZone.GroupResource(), "", errors.New("no rule")))
		dnsFxWant(t, f.admin(http.MethodGet, "/dns/zones", ""), http.StatusNotFound, "")
	})

	t.Run("a 403 on another resource stays forbidden", func(t *testing.T) {
		f := newDNSFx(t)
		dnsFxFail(f.dyn, "list", "dnszones", apierrors.NewForbidden(kube.GVRDNSRecordSet.GroupResource(), "", errors.New("no rule")))
		dnsFxWant(t, f.admin(http.MethodGet, "/dns/zones", ""), http.StatusForbidden, "")
	})
}

func TestDNSZonesGet(t *testing.T) {
	f := newDNSFx(t, dnsFxHostedZone("example.com"))
	rr := f.admin(http.MethodGet, dnsFxZonePath, "")
	dnsFxWant(t, rr, http.StatusOK, "")
	got := dnsFxJSON(t, rr)
	if got["zone"] != "example.com" || got["kind"] != "Hosted" || got["cluster"] != "local" {
		t.Fatalf("view = %v", got)
	}
	dnsFxWant(t, f.admin(http.MethodGet, "/dns/zones/absent", ""), http.StatusNotFound, "")
}

func TestDNSZonesCreateRejects(t *testing.T) {
	tests := []struct {
		name   string
		body   string
		status int
		msgID  string
	}{
		{name: "malformed json", body: `{"zone":`, status: http.StatusBadRequest, msgID: "server.common.invalid_json"},
		{name: "unknown field", body: `{"zone":"example.com","kind":"Hosted","extra":1}`, status: http.StatusBadRequest, msgID: "server.common.invalid_json"},
		{name: "invalid zone", body: `{"zone":"-x","kind":"Hosted"}`, status: http.StatusUnprocessableEntity, msgID: "server.dns.zone_invalid"},
		{name: "missing credentials", body: `{"zone":"example.com","kind":"Provider","provider":"cloudflare"}`, status: http.StatusUnprocessableEntity, msgID: "server.dns.credentials_invalid"},
		{name: "unregistered cluster", body: `{"zone":"example.com","kind":"Provider","provider":"cloudflare","credentials":{"apiToken":"t"},"clusters":["nope"]}`, status: http.StatusBadRequest, msgID: "server.cluster_forbidden"},
		{name: "hosted zone on two clusters", body: fmt.Sprintf(`{"zone":"example.com","kind":"Hosted","hosted":%s,"clusters":["local","edge"]}`, dnsFxHosted), status: http.StatusUnprocessableEntity, msgID: "server.dns.hosted_single_cluster"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newDNSFx(t)
			f.addCluster("edge", "gp-edge")
			dnsFxWant(t, f.admin(http.MethodPost, "/dns/zones", tc.body), tc.status, tc.msgID)
			if f.zoneExists("example-com") || f.secretExists("dns-example-com") {
				t.Fatal("a refused create wrote the zone or its credentials")
			}
		})
	}
}

func TestDNSZonesCreateProvider(t *testing.T) {
	const canary = "CANARY-token-1"
	f := newDNSFx(t)
	rr := f.admin(http.MethodPost, "/dns/zones", dnsFxCloudflareBody)
	dnsFxWant(t, rr, http.StatusCreated, "")
	if strings.Contains(rr.Body.String(), canary) {
		t.Fatal("create response leaks the credential value")
	}
	got := dnsFxJSON(t, rr)
	if got["credentialsSet"] != true || got["provider"] != "cloudflare" || got["state"] != "Pending" || got["defaultTTL"] != float64(300) {
		t.Fatalf("view = %v", got)
	}
	sec, err := f.typed.CoreV1().Secrets(dnsFxCloudflareNS).Get(t.Context(), "dns-example-com", metav1.GetOptions{})
	if err != nil || string(sec.Data["apiToken"]) != canary || sec.Labels[dnsProviderLabel] != "cloudflare" {
		t.Fatalf("secret = %v, %v", sec, err)
	}
	zone, err := f.dyn.Resource(kube.GVRDNSZone).Get(t.Context(), "example-com", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get zone: %v", err)
	}
	if ref := zoneSpecString(zone, "credentialsSecretRef"); ref != "dns-example-com" {
		t.Fatalf("credentialsSecretRef = %q", ref)
	}
}

func TestDNSZonesCreateHosted(t *testing.T) {
	f := newDNSFx(t)
	body := fmt.Sprintf(`{"zone":"Example.COM.","kind":"Hosted","defaultTTL":120,"hosted":%s}`, dnsFxHosted)
	rr := f.admin(http.MethodPost, "/dns/zones", body)
	dnsFxWant(t, rr, http.StatusCreated, "")
	got := dnsFxJSON(t, rr)
	if got["zone"] != "example.com" || got["kind"] != "Hosted" || got["defaultTTL"] != float64(120) {
		t.Fatalf("view = %v", got)
	}
	hosted, _ := got["hosted"].(map[string]any)
	if ns, _ := hosted["nameservers"].([]any); len(ns) != 1 {
		t.Fatalf("hosted = %v", hosted)
	}
	list, err := f.typed.CoreV1().Secrets(metav1.NamespaceAll).List(t.Context(), metav1.ListOptions{})
	if err != nil || len(list.Items) != 0 {
		t.Fatalf("a hosted zone wrote %d Secrets, %v", len(list.Items), err)
	}
}

func TestDNSZonesCreateDuplicateClusterIDsCollapse(t *testing.T) {
	f := newDNSFx(t)
	body := `{"zone":"example.com","kind":"Provider","provider":"hetzner","credentials":{"apiToken":"t"},"clusters":["local","local"]}`
	rr := f.admin(http.MethodPost, "/dns/zones", body)
	dnsFxWant(t, rr, http.StatusCreated, "")
	if got := dnsFxJSON(t, rr); got["zone"] != "example.com" {
		t.Fatalf("response = %v, want a single zone view for one distinct cluster", got)
	}
}

func TestDNSZonesCreateMultiCluster(t *testing.T) {
	f := newDNSFx(t)
	edgeDyn, edgeTyped := f.addCluster("edge", "gp-edge")
	body := `{"zone":"example.com","kind":"Provider","provider":"cloudflare","credentials":{"apiToken":"t"},"clusters":["local","edge"]}`
	rr := f.admin(http.MethodPost, "/dns/zones", body)
	dnsFxWant(t, rr, http.StatusCreated, "")
	items, _ := dnsFxJSON(t, rr)["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("items = %v, want one entry per cluster", items)
	}
	first, _ := items[0].(map[string]any)
	second, _ := items[1].(map[string]any)
	if first["cluster"] != "local" || second["cluster"] != "edge" {
		t.Fatalf("clusters = %v, %v", first["cluster"], second["cluster"])
	}
	if !f.zoneExists("example-com") || !f.secretExists("dns-example-com") {
		t.Fatal("home cluster is missing the zone or its Secret")
	}
	if _, err := edgeDyn.Resource(kube.GVRDNSZone).Get(t.Context(), "example-com", metav1.GetOptions{}); err != nil {
		t.Fatalf("edge zone: %v", err)
	}
	if _, err := edgeTyped.CoreV1().Secrets("gp-edge-dns-cloudflare").Get(t.Context(), "dns-example-com", metav1.GetOptions{}); err != nil {
		t.Fatalf("edge Secret in its own control-plane namespace: %v", err)
	}
}

func TestDNSZonesCreateRefusesBeforeAnyWrite(t *testing.T) {
	multi := `{"zone":"example.com","kind":"Provider","provider":"cloudflare","credentials":{"apiToken":"t"},"clusters":["local","edge"]}`

	t.Run("target is not permitted", func(t *testing.T) {
		f := newDNSFx(t)
		f.addCluster("edge", "gp-edge")
		rr := f.do(dnsFxHomeAdmin(), http.MethodPost, "/dns/zones", multi)
		dnsFxWant(t, rr, http.StatusForbidden, "server.forbidden")
		if f.zoneExists("example-com") || f.secretExists("dns-example-com") {
			t.Fatal("create wrote to the home cluster before checking the target clusters")
		}
	})

	t.Run("target is unavailable", func(t *testing.T) {
		f := newDNSFx(t)
		c, _, _ := dnsFxNewClient()
		f.reg.Set("edge", c) // no Cluster registration, so no namespace
		dnsFxWant(t, f.admin(http.MethodPost, "/dns/zones", multi), http.StatusBadGateway, "")
		if f.zoneExists("example-com") || f.secretExists("dns-example-com") {
			t.Fatal("create wrote to the home cluster before checking the target clusters")
		}
	})

	t.Run("zone already exists on one cluster", func(t *testing.T) {
		f := newDNSFx(t)
		f.addCluster("edge", "gp-edge", dnsFxProviderZone("example.com", "cloudflare"))
		dnsFxWant(t, f.admin(http.MethodPost, "/dns/zones", multi), http.StatusConflict, "server.dns.zone_exists")
		if f.zoneExists("example-com") || f.secretExists("dns-example-com") {
			t.Fatal("create wrote to the home cluster although the edge zone exists")
		}
	})

	t.Run("zone read error", func(t *testing.T) {
		f := newDNSFx(t)
		dnsFxFail(f.dyn, "get", "dnszones", errors.New("apiserver down"))
		dnsFxWant(t, f.admin(http.MethodPost, "/dns/zones", dnsFxCloudflareBody), http.StatusInternalServerError, "")
	})

	t.Run("credentials Secret name is taken by another manager", func(t *testing.T) {
		f := newDNSFx(t)
		if _, err := f.typed.CoreV1().Secrets(dnsFxCloudflareNS).Create(t.Context(),
			dnsFxSecret(dnsFxCloudflareNS, "dns-example-com", nil, map[string][]byte{"apiToken": []byte("theirs")}), metav1.CreateOptions{}); err != nil {
			t.Fatalf("seed secret: %v", err)
		}
		rr := f.admin(http.MethodPost, "/dns/zones", dnsFxCloudflareBody)
		dnsFxWant(t, rr, http.StatusConflict, "server.dns.credentials_secret_exists")
		if body := rr.Body.String(); !strings.Contains(body, "dns-example-com") || !strings.Contains(body, dnsFxCloudflareNS) {
			t.Fatalf("body = %s, want the Secret and its namespace named", body)
		}
		sec, err := f.typed.CoreV1().Secrets(dnsFxCloudflareNS).Get(t.Context(), "dns-example-com", metav1.GetOptions{})
		if err != nil || string(sec.Data["apiToken"]) != "theirs" {
			t.Fatalf("existing Secret was changed: %v, %v", sec, err)
		}
		if f.zoneExists("example-com") {
			t.Fatal("zone created although its Secret name is taken")
		}
	})

	t.Run("credentials Secret read error", func(t *testing.T) {
		f := newDNSFx(t)
		dnsFxFail(f.typed, "get", "secrets", errors.New("apiserver down"))
		dnsFxWant(t, f.admin(http.MethodPost, "/dns/zones", dnsFxCloudflareBody), http.StatusInternalServerError, "")
	})
}

func TestDNSZonesCreateRollback(t *testing.T) {
	multi := `{"zone":"example.com","kind":"Provider","provider":"cloudflare","credentials":{"apiToken":"t"},"clusters":["local","edge"]}`
	exists := apierrors.NewAlreadyExists(schema.GroupResource{Resource: "x"}, "x")

	t.Run("second cluster zone create fails", func(t *testing.T) {
		f := newDNSFx(t)
		edgeDyn, edgeTyped := f.addCluster("edge", "gp-edge")
		dnsFxFail(edgeDyn, "create", "dnszones", errors.New("edge apiserver down"))
		dnsFxWant(t, f.admin(http.MethodPost, "/dns/zones", multi), http.StatusInternalServerError, "")
		if f.zoneExists("example-com") || f.secretExists("dns-example-com") {
			t.Fatal("rollback left the home zone or Secret behind")
		}
		if _, err := edgeTyped.CoreV1().Secrets("gp-edge-dns-cloudflare").Get(t.Context(), "dns-example-com", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			t.Fatalf("edge Secret still present after rollback: %v", err)
		}
	})

	t.Run("second cluster Secret create fails", func(t *testing.T) {
		f := newDNSFx(t)
		_, edgeTyped := f.addCluster("edge", "gp-edge")
		dnsFxFail(edgeTyped, "create", "secrets", errors.New("edge apiserver down"))
		dnsFxWant(t, f.admin(http.MethodPost, "/dns/zones", multi), http.StatusInternalServerError, "")
		if f.zoneExists("example-com") || f.secretExists("dns-example-com") {
			t.Fatal("rollback left the home zone or Secret behind")
		}
	})

	t.Run("second cluster Secret appears in a race", func(t *testing.T) {
		f := newDNSFx(t)
		_, edgeTyped := f.addCluster("edge", "gp-edge")
		dnsFxFail(edgeTyped, "create", "secrets", exists)
		dnsFxWant(t, f.admin(http.MethodPost, "/dns/zones", multi), http.StatusConflict, "server.dns.credentials_secret_exists")
		if f.zoneExists("example-com") || f.secretExists("dns-example-com") {
			t.Fatal("rollback left the home zone or Secret behind")
		}
	})

	t.Run("zone appears in a race", func(t *testing.T) {
		f := newDNSFx(t)
		dnsFxFail(f.dyn, "create", "dnszones", exists)
		dnsFxWant(t, f.admin(http.MethodPost, "/dns/zones", dnsFxCloudflareBody), http.StatusConflict, "server.dns.zone_exists")
		if f.secretExists("dns-example-com") {
			t.Fatal("the Secret written for the refused zone was not removed")
		}
	})

	t.Run("zone create fails", func(t *testing.T) {
		f := newDNSFx(t)
		dnsFxFail(f.dyn, "create", "dnszones", errors.New("apiserver down"))
		dnsFxWant(t, f.admin(http.MethodPost, "/dns/zones", dnsFxCloudflareBody), http.StatusInternalServerError, "")
		if f.secretExists("dns-example-com") {
			t.Fatal("the Secret written for the failed zone was not removed")
		}
	})

	t.Run("Secret removal failure is logged and does not change the answer", func(t *testing.T) {
		f := newDNSFx(t)
		dnsFxFail(f.dyn, "create", "dnszones", errors.New("apiserver down"))
		dnsFxFail(f.typed, "delete", "secrets", errors.New("delete denied"))
		dnsFxWant(t, f.admin(http.MethodPost, "/dns/zones", dnsFxCloudflareBody), http.StatusInternalServerError, "")
		if !f.secretExists("dns-example-com") {
			t.Fatal("test setup: the failing delete should leave the Secret in place")
		}
	})

	t.Run("rollback deletes that fail are logged", func(t *testing.T) {
		f := newDNSFx(t)
		edgeDyn, _ := f.addCluster("edge", "gp-edge")
		dnsFxFail(edgeDyn, "create", "dnszones", errors.New("edge apiserver down"))
		dnsFxFail(f.dyn, "delete", "dnszones", errors.New("delete denied"))
		dnsFxFail(f.typed, "delete", "secrets", errors.New("delete denied"))
		dnsFxWant(t, f.admin(http.MethodPost, "/dns/zones", multi), http.StatusInternalServerError, "")
		if !f.zoneExists("example-com") {
			t.Fatal("test setup: the failing delete should leave the home zone in place")
		}
	})
}

func TestCredentialsFlag(t *testing.T) {
	if got := credentialsFlag(""); got != "none" {
		t.Fatalf("credentialsFlag(\"\") = %q, want none", got)
	}
	if got := credentialsFlag("dns-x"); got != "set" {
		t.Fatalf("credentialsFlag(dns-x) = %q, want set", got)
	}
}

func TestDNSZonesUpdateRejects(t *testing.T) {
	tests := []struct {
		name   string
		zone   *unstructured.Unstructured
		path   string
		body   string
		status int
		msgID  string
	}{
		{name: "malformed json", zone: dnsFxHostedZone("example.com"), body: `{"paused":`, status: http.StatusBadRequest, msgID: "server.common.invalid_json"},
		{name: "unknown field", zone: dnsFxHostedZone("example.com"), body: `{"zone":"other.com"}`, status: http.StatusBadRequest, msgID: "server.common.invalid_json"},
		{name: "empty patch", zone: dnsFxHostedZone("example.com"), body: `{}`, status: http.StatusBadRequest},
		{name: "unknown zone", zone: dnsFxHostedZone("example.com"), path: "/dns/zones/absent", body: `{"paused":true}`, status: http.StatusNotFound},
		{name: "ttl below range", zone: dnsFxHostedZone("example.com"), body: `{"defaultTTL":30}`, status: http.StatusUnprocessableEntity, msgID: "server.dns.zone_invalid"},
		{name: "ttl above range", zone: dnsFxHostedZone("example.com"), body: `{"defaultTTL":86401}`, status: http.StatusUnprocessableEntity, msgID: "server.dns.zone_invalid"},
		{name: "credentials on a hosted zone", zone: dnsFxHostedZone("example.com"), body: `{"credentials":{"apiToken":"t"}}`, status: http.StatusUnprocessableEntity, msgID: "server.dns.zone_invalid"},
		{name: "empty credentials", zone: dnsFxProviderZone("example.com", "cloudflare"), body: `{"credentials":{}}`, status: http.StatusUnprocessableEntity, msgID: "server.dns.credentials_invalid"},
		{name: "unknown credential key", zone: dnsFxProviderZone("example.com", "cloudflare"), body: `{"credentials":{"apiToken":"t","extra":"x"}}`, status: http.StatusUnprocessableEntity, msgID: "server.dns.credentials_invalid"},
		{name: "hosted block on a provider zone", zone: dnsFxProviderZone("example.com", "cloudflare"), body: fmt.Sprintf(`{"hosted":%s}`, dnsFxHosted), status: http.StatusUnprocessableEntity, msgID: "server.dns.zone_invalid"},
		{name: "invalid hosted block", zone: dnsFxHostedZone("example.com"), body: `{"hosted":{"soa":{"mname":"","rname":"h.example.com","refresh":1,"retry":1,"expire":1,"minimum":1},"nameservers":["ns1.example.com"]}}`, status: http.StatusUnprocessableEntity, msgID: "server.dns.zone_invalid"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newDNSFx(t, tc.zone)
			path := tc.path
			if path == "" {
				path = dnsFxZonePath
			}
			dnsFxWant(t, f.admin(http.MethodPatch, path, tc.body), tc.status, tc.msgID)
		})
	}
}

func TestDNSZonesUpdateFields(t *testing.T) {
	t.Run("default ttl is set and an explicit zero resets it", func(t *testing.T) {
		f := newDNSFx(t, dnsFxProviderZone("example.com", "cloudflare"))
		rr := f.admin(http.MethodPatch, dnsFxZonePath, `{"defaultTTL":600}`)
		dnsFxWant(t, rr, http.StatusOK, "")
		if got := dnsFxJSON(t, rr)["defaultTTL"]; got != float64(600) {
			t.Fatalf("defaultTTL = %v, want 600", got)
		}
		rr = f.admin(http.MethodPatch, dnsFxZonePath, `{"defaultTTL":0}`)
		dnsFxWant(t, rr, http.StatusOK, "")
		if got := dnsFxJSON(t, rr)["defaultTTL"]; got != float64(300) {
			t.Fatalf("defaultTTL after zero = %v, want the default 300", got)
		}
	})

	t.Run("paused toggles", func(t *testing.T) {
		f := newDNSFx(t, dnsFxHostedZone("example.com"))
		rr := f.admin(http.MethodPatch, dnsFxZonePath, `{"paused":true}`)
		dnsFxWant(t, rr, http.StatusOK, "")
		if got := dnsFxJSON(t, rr)["paused"]; got != true {
			t.Fatalf("paused = %v, want true", got)
		}
		rr = f.admin(http.MethodPatch, dnsFxZonePath, `{"paused":false}`)
		dnsFxWant(t, rr, http.StatusOK, "")
		if got := dnsFxJSON(t, rr)["paused"]; got != false {
			t.Fatalf("paused = %v, want false", got)
		}
	})

	t.Run("hosted block is replaced", func(t *testing.T) {
		f := newDNSFx(t, dnsFxHostedZone("example.com"))
		body := `{"hosted":{"soa":{"mname":"ns9.example.com","rname":"h.example.com","refresh":7200,"retry":900,"expire":172800,"minimum":120},"nameservers":["ns9.example.com","ns10.example.com"]}}`
		rr := f.admin(http.MethodPatch, dnsFxZonePath, body)
		dnsFxWant(t, rr, http.StatusOK, "")
		hosted, _ := dnsFxJSON(t, rr)["hosted"].(map[string]any)
		if ns, _ := hosted["nameservers"].([]any); len(ns) != 2 {
			t.Fatalf("hosted = %v, want the two new nameservers", hosted)
		}
		zone, err := f.dyn.Resource(kube.GVRDNSZone).Get(t.Context(), "example-com", metav1.GetOptions{})
		if err != nil {
			t.Fatalf("get zone: %v", err)
		}
		if got := hostedOf(zone); got == nil || got.SOA.MName != "ns9.example.com" || got.SOA.Refresh != 7200 {
			t.Fatalf("stored hosted = %+v", got)
		}
	})

	t.Run("several fields in one patch", func(t *testing.T) {
		f := newDNSFx(t, dnsFxHostedZone("example.com"))
		body := fmt.Sprintf(`{"defaultTTL":120,"paused":true,"hosted":%s}`, dnsFxHosted)
		rr := f.admin(http.MethodPatch, dnsFxZonePath, body)
		dnsFxWant(t, rr, http.StatusOK, "")
		got := dnsFxJSON(t, rr)
		if got["defaultTTL"] != float64(120) || got["paused"] != true {
			t.Fatalf("view = %v", got)
		}
	})
}

func TestDNSZonesUpdateCredentials(t *testing.T) {
	const newValue = "CANARY-rotated-9"

	t.Run("replaces the Secret data and never echoes it", func(t *testing.T) {
		f := newDNSFx(t, dnsFxProviderZone("example.com", "ovh"))
		old := dnsFxSecret(dnsFxOVHNS, "dns-example-com", dnsFxManagedLabels("ovh"), map[string][]byte{
			"endpoint": []byte("o"), "applicationKey": []byte("o"), "applicationSecret": []byte("o"), "consumerKey": []byte("o"),
		})
		if _, err := f.typed.CoreV1().Secrets(dnsFxOVHNS).Create(t.Context(), old, metav1.CreateOptions{}); err != nil {
			t.Fatalf("seed secret: %v", err)
		}
		body := fmt.Sprintf(`{"credentials":{"endpoint":"ovh-eu","applicationKey":"k","applicationSecret":%q,"consumerKey":"c"}}`, newValue)
		rr := f.admin(http.MethodPatch, dnsFxZonePath, body)
		dnsFxWant(t, rr, http.StatusOK, "")
		if strings.Contains(rr.Body.String(), newValue) {
			t.Fatal("update response leaks a credential value")
		}
		if got := dnsFxJSON(t, rr)["credentialsSet"]; got != true {
			t.Fatalf("credentialsSet = %v, want true", got)
		}
		sec, err := f.typed.CoreV1().Secrets(dnsFxOVHNS).Get(t.Context(), "dns-example-com", metav1.GetOptions{})
		if err != nil || string(sec.Data["applicationSecret"]) != newValue || string(sec.Data["endpoint"]) != "ovh-eu" {
			t.Fatalf("secret = %v, %v", sec, err)
		}
	})

	t.Run("creates the Secret named after the zone when the spec has no reference", func(t *testing.T) {
		// A Provider zone without credentialsSecretRef cannot be created through
		// the API or past the CRD rule; this case only guards the fallback.
		zone := dnsFxZoneObj("example-com", "example.com", "Provider", map[string]any{"provider": "cloudflare"})
		f := newDNSFx(t, zone)
		rr := f.admin(http.MethodPatch, dnsFxZonePath, `{"credentials":{"apiToken":"t"}}`)
		dnsFxWant(t, rr, http.StatusOK, "")
		sec, err := f.typed.CoreV1().Secrets(dnsFxCloudflareNS).Get(t.Context(), "dns-example-com", metav1.GetOptions{})
		if err != nil || string(sec.Data["apiToken"]) != "t" || sec.Labels[ManagedByLabel] != managedByValue {
			t.Fatalf("secret = %v, %v", sec, err)
		}
	})

	t.Run("refuses to replace a Secret that is not managed", func(t *testing.T) {
		f := newDNSFx(t, dnsFxProviderZone("example.com", "cloudflare"))
		if _, err := f.typed.CoreV1().Secrets(dnsFxCloudflareNS).Create(t.Context(),
			dnsFxSecret(dnsFxCloudflareNS, "dns-example-com", nil, map[string][]byte{"apiToken": []byte("theirs")}), metav1.CreateOptions{}); err != nil {
			t.Fatalf("seed secret: %v", err)
		}
		rr := f.admin(http.MethodPatch, dnsFxZonePath, `{"credentials":{"apiToken":"mine"},"paused":true}`)
		dnsFxWant(t, rr, http.StatusConflict, "server.dns.secret_not_managed")
		sec, err := f.typed.CoreV1().Secrets(dnsFxCloudflareNS).Get(t.Context(), "dns-example-com", metav1.GetOptions{})
		if err != nil || string(sec.Data["apiToken"]) != "theirs" {
			t.Fatalf("foreign Secret was changed: %v, %v", sec, err)
		}
		zone, err := f.dyn.Resource(kube.GVRDNSZone).Get(t.Context(), "example-com", metav1.GetOptions{})
		if err != nil {
			t.Fatalf("get zone: %v", err)
		}
		if paused, _, _ := unstructured.NestedBool(zone.Object, "spec", "paused"); paused {
			t.Fatal("the zone was updated although the credentials write failed")
		}
	})

	t.Run("Secret write error", func(t *testing.T) {
		f := newDNSFx(t, dnsFxProviderZone("example.com", "cloudflare"))
		dnsFxFail(f.typed, "create", "secrets", errors.New("quota exceeded"))
		dnsFxWant(t, f.admin(http.MethodPatch, dnsFxZonePath, `{"credentials":{"apiToken":"t"}}`), http.StatusInternalServerError, "")
	})

	t.Run("Secret read error is refused before any write", func(t *testing.T) {
		f := newDNSFx(t, dnsFxProviderZone("example.com", "cloudflare"))
		dnsFxFail(f.typed, "get", "secrets", errors.New("apiserver down"))
		dnsFxWant(t, f.admin(http.MethodPatch, dnsFxZonePath, `{"credentials":{"apiToken":"t"},"paused":true}`), http.StatusInternalServerError, "")
		zone, err := f.dyn.Resource(kube.GVRDNSZone).Get(t.Context(), "example-com", metav1.GetOptions{})
		if err != nil {
			t.Fatalf("get zone: %v", err)
		}
		if paused, _, _ := unstructured.NestedBool(zone.Object, "spec", "paused"); paused {
			t.Fatal("the zone was updated although the Secret could not be read")
		}
	})

	t.Run("a failed zone write leaves the credentials alone", func(t *testing.T) {
		f := newDNSFx(t, dnsFxProviderZone("example.com", "cloudflare"))
		old := dnsFxSecret(dnsFxCloudflareNS, "dns-example-com", dnsFxManagedLabels("cloudflare"), map[string][]byte{"apiToken": []byte("old")})
		if _, err := f.typed.CoreV1().Secrets(dnsFxCloudflareNS).Create(t.Context(), old, metav1.CreateOptions{}); err != nil {
			t.Fatalf("seed secret: %v", err)
		}
		dnsFxFail(f.dyn, "update", "dnszones", apierrors.NewConflict(schema.GroupResource{Group: "gameplane.local", Resource: "dnszones"}, "example-com", errors.New("object was modified")))
		dnsFxWant(t, f.admin(http.MethodPatch, dnsFxZonePath, `{"credentials":{"apiToken":"new"},"defaultTTL":600}`), http.StatusConflict, "")
		sec, err := f.typed.CoreV1().Secrets(dnsFxCloudflareNS).Get(t.Context(), "dns-example-com", metav1.GetOptions{})
		if err != nil || string(sec.Data["apiToken"]) != "old" {
			t.Fatalf("secret = %v, %v, want the old token after a failed zone write", sec, err)
		}
	})
}

func TestDNSZonesUpdateSaveErrors(t *testing.T) {
	t.Run("update error", func(t *testing.T) {
		f := newDNSFx(t, dnsFxHostedZone("example.com"))
		dnsFxFail(f.dyn, "update", "dnszones", errors.New("apiserver down"))
		dnsFxWant(t, f.admin(http.MethodPatch, dnsFxZonePath, `{"paused":true}`), http.StatusInternalServerError, "")
	})
	t.Run("conflicting update is a retryable 409", func(t *testing.T) {
		f := newDNSFx(t, dnsFxHostedZone("example.com"))
		dnsFxFail(f.dyn, "update", "dnszones", apierrors.NewConflict(schema.GroupResource{Group: "gameplane.local", Resource: "dnszones"}, "example-com", errors.New("object was modified")))
		dnsFxWant(t, f.admin(http.MethodPatch, dnsFxZonePath, `{"paused":true}`), http.StatusConflict, "")
	})
}

func TestParseKeepRecords(t *testing.T) {
	tests := []struct {
		in      string
		want    bool
		wantErr bool
	}{
		{in: ""},
		{in: "false"},
		{in: "true", want: true},
		{in: "TRUE", wantErr: true},
		{in: "1", wantErr: true},
		{in: "yes", wantErr: true},
	}
	for _, tc := range tests {
		got, err := parseKeepRecords(tc.in)
		if (err != nil) != tc.wantErr || got != tc.want {
			t.Errorf("parseKeepRecords(%q) = %v, %v, want %v (err %v)", tc.in, got, err, tc.want, tc.wantErr)
		}
	}
}

func TestDNSZonesRemove(t *testing.T) {
	adminSet := func() *unstructured.Unstructured {
		return dnsFxAdminSet("example.com", []any{dnsFxRec("www.example.com", "A", 300, "192.0.2.1")}, nil)
	}
	setExists := func(f *dnsFx) bool {
		set, err := getAdminSet(t.Context(), f.target(), "example-com")
		return err == nil && set != nil
	}

	t.Run("bad keep_records", func(t *testing.T) {
		f := newDNSFx(t, dnsFxHostedZone("example.com"))
		dnsFxWant(t, f.admin(http.MethodDelete, dnsFxZonePath+"?keep_records=maybe", ""), http.StatusBadRequest, "")
		if !f.zoneExists("example-com") {
			t.Fatal("zone deleted by a malformed request")
		}
	})

	t.Run("unknown zone", func(t *testing.T) {
		f := newDNSFx(t)
		dnsFxWant(t, f.admin(http.MethodDelete, "/dns/zones/absent", ""), http.StatusNotFound, "")
	})

	t.Run("default removes the admin set and the zone", func(t *testing.T) {
		f := newDNSFx(t, dnsFxHostedZone("example.com"), adminSet())
		dnsFxWant(t, f.admin(http.MethodDelete, dnsFxZonePath, ""), http.StatusNoContent, "")
		if f.zoneExists("example-com") || setExists(f) {
			t.Fatal("zone or admin set still present")
		}
	})

	t.Run("explicit keep_records=false behaves as the default", func(t *testing.T) {
		f := newDNSFx(t, dnsFxHostedZone("example.com"), adminSet())
		dnsFxWant(t, f.admin(http.MethodDelete, dnsFxZonePath+"?keep_records=false", ""), http.StatusNoContent, "")
		if f.zoneExists("example-com") || setExists(f) {
			t.Fatal("zone or admin set still present")
		}
	})

	t.Run("a zone without an admin set is deleted", func(t *testing.T) {
		f := newDNSFx(t, dnsFxProviderZone("example.com", "cloudflare"))
		dnsFxWant(t, f.admin(http.MethodDelete, dnsFxZonePath, ""), http.StatusNoContent, "")
		if f.zoneExists("example-com") {
			t.Fatal("zone still present")
		}
	})

	t.Run("keep_records pauses the zone and keeps the admin set", func(t *testing.T) {
		f := newDNSFx(t, dnsFxHostedZone("example.com"), adminSet())
		patches := dnsFxCapturePatches(f.dyn, "dnszones")
		dnsFxWant(t, f.admin(http.MethodDelete, dnsFxZonePath+"?keep_records=true", ""), http.StatusNoContent, "")
		if len(*patches) != 1 || (*patches)[0] != `{"spec":{"paused":true}}` {
			t.Fatalf("patches = %v, want one pause patch", *patches)
		}
		if f.zoneExists("example-com") {
			t.Fatal("zone still present")
		}
		if !setExists(f) {
			t.Fatal("admin set removed although records are kept")
		}
	})

	t.Run("pause error keeps the zone", func(t *testing.T) {
		f := newDNSFx(t, dnsFxHostedZone("example.com"))
		dnsFxFail(f.dyn, "patch", "dnszones", errors.New("apiserver down"))
		dnsFxWant(t, f.admin(http.MethodDelete, dnsFxZonePath+"?keep_records=true", ""), http.StatusInternalServerError, "")
		if !f.zoneExists("example-com") {
			t.Fatal("zone deleted although it could not be paused")
		}
	})

	t.Run("admin set delete error after the zone deletion is reported", func(t *testing.T) {
		f := newDNSFx(t, dnsFxHostedZone("example.com"), adminSet())
		dnsFxFail(f.dyn, "delete", "dnsrecordsets", errors.New("apiserver down"))
		dnsFxWant(t, f.admin(http.MethodDelete, dnsFxZonePath, ""), http.StatusInternalServerError, "")
		if f.zoneExists("example-com") {
			t.Fatal("zone kept although its deletion comes first")
		}
	})

	t.Run("zone delete error keeps the admin set", func(t *testing.T) {
		f := newDNSFx(t, dnsFxHostedZone("example.com"), adminSet())
		dnsFxFail(f.dyn, "delete", "dnszones", errors.New("apiserver down"))
		dnsFxWant(t, f.admin(http.MethodDelete, dnsFxZonePath, ""), http.StatusInternalServerError, "")
		if !setExists(f) {
			t.Fatal("admin set removed although the zone deletion failed")
		}
	})

	t.Run("writes are bound to the zone that was read", func(t *testing.T) {
		zone := dnsFxHostedZone("example.com")
		zone.SetResourceVersion("41")
		zone.SetUID("uid-1")
		f := newDNSFx(t, zone)
		patches := dnsFxCapturePatches(f.dyn, "dnszones")
		var preconditions *metav1.Preconditions
		f.dyn.PrependReactor("delete", "dnszones", func(a clienttesting.Action) (bool, runtime.Object, error) {
			if d, ok := a.(clienttesting.DeleteAction); ok {
				preconditions = d.GetDeleteOptions().Preconditions
			}
			return false, nil, nil
		})
		dnsFxWant(t, f.admin(http.MethodDelete, dnsFxZonePath+"?keep_records=true", ""), http.StatusNoContent, "")
		if len(*patches) != 1 || (*patches)[0] != `{"metadata":{"resourceVersion":"41"},"spec":{"paused":true}}` {
			t.Fatalf("patches = %v, want the pause bound to resourceVersion 41", *patches)
		}
		if preconditions == nil || preconditions.UID == nil || *preconditions.UID != "uid-1" {
			t.Fatalf("delete preconditions = %+v, want UID uid-1", preconditions)
		}
	})
}

func TestDNSZonesTest(t *testing.T) {
	t.Run("unknown zone", func(t *testing.T) {
		f := newDNSFx(t)
		dnsFxWant(t, f.admin(http.MethodPost, "/dns/zones/absent/test", ""), http.StatusNotFound, "")
	})

	t.Run("stamps the annotation and answers the pending state", func(t *testing.T) {
		f := newDNSFx(t, dnsFxProviderZone("example.com", "cloudflare"))
		rr := f.admin(http.MethodPost, dnsFxZonePath+"/test", "")
		dnsFxWant(t, rr, http.StatusOK, "")
		got := dnsFxJSON(t, rr)
		if got["state"] != "Pending" || got["message"] != "" {
			t.Fatalf("answer = %v, want Pending with no message", got)
		}
		zone, err := f.dyn.Resource(kube.GVRDNSZone).Get(t.Context(), "example-com", metav1.GetOptions{})
		if err != nil {
			t.Fatalf("get zone: %v", err)
		}
		if stamp := zone.GetAnnotations()[dnsTestAnnotation]; stamp == "" {
			t.Fatalf("annotations = %v, want %s stamped", zone.GetAnnotations(), dnsTestAnnotation)
		}
	})

	t.Run("answers the current status", func(t *testing.T) {
		zone := dnsFxProviderZone("example.com", "cloudflare")
		if err := unstructured.SetNestedField(zone.Object, "Ready", "status", "state"); err != nil {
			t.Fatalf("set state: %v", err)
		}
		if err := unstructured.SetNestedField(zone.Object, "all records in sync", "status", "message"); err != nil {
			t.Fatalf("set message: %v", err)
		}
		f := newDNSFx(t, zone)
		rr := f.admin(http.MethodPost, dnsFxZonePath+"/test", "")
		dnsFxWant(t, rr, http.StatusOK, "")
		got := dnsFxJSON(t, rr)
		if got["state"] != "Ready" || got["message"] != "all records in sync" {
			t.Fatalf("answer = %v", got)
		}
	})

	t.Run("patch error", func(t *testing.T) {
		f := newDNSFx(t, dnsFxProviderZone("example.com", "cloudflare"))
		dnsFxFail(f.dyn, "patch", "dnszones", errors.New("apiserver down"))
		dnsFxWant(t, f.admin(http.MethodPost, dnsFxZonePath+"/test", ""), http.StatusInternalServerError, "")
	})
}

func TestDNSTargetForRequiresConfiguredNamespace(t *testing.T) {
	f := newDNSFx(t)
	f.reg.SetControlPlaneNamespace("")
	dnsFxWant(t, f.admin(http.MethodGet, "/dns/zones", ""), http.StatusBadGateway, "")
}

func TestDNSZonesAuditTargetNeverHoldsCredentials(t *testing.T) {
	const canary1 = "CANARY-audit-create-1"
	const canary2 = "CANARY-audit-rotate-2"
	f := newDNSFx(t)
	send := func(method, path, body string) (*httptest.ResponseRecorder, string) {
		t.Helper()
		ctx, holder := auth.WithActorHolder(auth.WithUser(t.Context(), dnsFxAdmin()))
		req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
		req.Header.Set("Accept", "application/problem+json")
		rr := httptest.NewRecorder()
		f.h.ServeHTTP(rr, req)
		return rr, holder.Target()
	}

	rr, target := send(http.MethodPost, "/dns/zones",
		fmt.Sprintf(`{"zone":"example.com","kind":"Provider","provider":"cloudflare","credentials":{"apiToken":%q}}`, canary1))
	dnsFxWant(t, rr, http.StatusCreated, "")
	if !strings.Contains(target, "example.com") {
		t.Fatalf("create audit target = %q, want it to name the zone", target)
	}
	if strings.Contains(target, canary1) {
		t.Fatalf("create audit target leaks a credential value: %q", target)
	}

	rr, target = send(http.MethodPatch, dnsFxZonePath, fmt.Sprintf(`{"credentials":{"apiToken":%q}}`, canary2))
	dnsFxWant(t, rr, http.StatusOK, "")
	if !strings.Contains(target, "example.com") {
		t.Fatalf("rotate audit target = %q, want it to name the zone", target)
	}
	if strings.Contains(target, canary2) || strings.Contains(target, canary1) {
		t.Fatalf("rotate audit target leaks a credential value: %q", target)
	}
}

func TestDecodeDNSBodyRefusesTrailingData(t *testing.T) {
	tests := []struct {
		body string
		ok   bool
	}{
		{`{"paused":true}`, true},
		{"{\"paused\":true}\n  \t", true},
		{`{"paused":true} {}`, false},
		{`{"paused":true}{"paused":false}`, false},
		{`{"paused":true} x`, false},
	}
	for _, tc := range tests {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPatch, "/", strings.NewReader(tc.body))
		rr := httptest.NewRecorder()
		var v dnsZonePatchBody
		if got := decodeDNSBody(rr, req, &v); got != tc.ok {
			t.Errorf("decodeDNSBody(%q) = %v, want %v", tc.body, got, tc.ok)
		}
		if !tc.ok && rr.Code != http.StatusBadRequest {
			t.Errorf("decodeDNSBody(%q) status = %d, want 400", tc.body, rr.Code)
		}
	}
}

func TestDNSCleanupContextOutlivesTheRequest(t *testing.T) {
	parent, cancel := context.WithCancel(t.Context())
	cancel()
	ctx, stop := dnsCleanupContext(parent)
	defer stop()
	if err := ctx.Err(); err != nil {
		t.Fatalf("cleanup context err = %v, want a live context after the request is cancelled", err)
	}
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > dnsCleanupTimeout {
		t.Fatalf("cleanup deadline = %v, %v, want one within %v", deadline, ok, dnsCleanupTimeout)
	}
}
