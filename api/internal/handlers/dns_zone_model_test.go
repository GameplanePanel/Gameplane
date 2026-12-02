// Unit tests (no build tag) of dns_zone_model.go: zone and credential
// validation, the create plan, the zone view and the credentials Secrets.

package handlers

import (
	"errors"
	"slices"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestNormalizeDNSZone(t *testing.T) {
	tooLong := strings.Repeat("abcdefghi.", 26) + "com"
	tests := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{name: "plain", in: "example.com", want: "example.com"},
		{name: "upper case and trailing dot", in: " Game.Example.COM. ", want: "game.example.com"},
		{name: "single label", in: "local", want: "local"},
		{name: "empty", in: "", wantErr: true},
		{name: "only a dot", in: ".", wantErr: true},
		{name: "leading hyphen", in: "-bad.example.com", wantErr: true},
		{name: "empty label", in: "a..example.com", wantErr: true},
		{name: "space inside", in: "ex ample.com", wantErr: true},
		{name: "underscore", in: "a_b.example.com", wantErr: true},
		{name: "over 253 characters", in: tooLong, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizeDNSZone(tc.in)
			if (err != nil) != tc.wantErr {
				t.Fatalf("normalizeDNSZone(%q) error = %v, wantErr %v", tc.in, err, tc.wantErr)
			}
			if got != tc.want {
				t.Fatalf("normalizeDNSZone(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestDNSObjectName(t *testing.T) {
	tests := []struct {
		name    string
		zone    string
		want    string
		wantErr bool
	}{
		{name: "dots become dashes", zone: "game.example.com", want: "game-example-com"},
		{name: "single label", zone: "local", want: "local"},
		{name: "63 characters is the limit", zone: strings.Repeat("a", 59) + ".com", want: strings.Repeat("a", 59) + "-com"},
		{name: "64 characters is refused", zone: strings.Repeat("a", 60) + ".com", wantErr: true},
		{name: "leading hyphen is not a label", zone: "-a.com", wantErr: true},
		{name: "trailing hyphen is not a label", zone: "a.com-", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := dnsObjectName(tc.zone)
			if (err != nil) != tc.wantErr {
				t.Fatalf("dnsObjectName(%q) error = %v, wantErr %v", tc.zone, err, tc.wantErr)
			}
			if got != tc.want {
				t.Fatalf("dnsObjectName(%q) = %q, want %q", tc.zone, got, tc.want)
			}
		})
	}
}

func TestDNSSecretName(t *testing.T) {
	if got := dnsSecretName("example-com"); got != "dns-example-com" {
		t.Fatalf("dnsSecretName = %q, want dns-example-com", got)
	}
}

func TestCheckDNSCredentials(t *testing.T) {
	ovh := map[string]string{"endpoint": "ovh-eu", "applicationKey": "ak", "applicationSecret": "as", "consumerKey": "ck"}
	rfc := map[string]string{"server": "ns.example.com:53", "tsigName": "key.", "tsigAlgorithm": "hmac-sha256", "tsigSecret": "c2VjcmV0"}
	tests := []struct {
		name     string
		provider string
		creds    map[string]string
		wantErr  string
	}{
		{name: "cloudflare", provider: "cloudflare", creds: map[string]string{"apiToken": "t"}},
		{name: "hetzner", provider: "hetzner", creds: map[string]string{"apiToken": "t"}},
		{name: "ovh", provider: "ovh", creds: ovh},
		{name: "rfc2136", provider: "rfc2136", creds: rfc},
		{name: "unknown provider", provider: "route53", creds: map[string]string{"apiToken": "t"}, wantErr: "provider must be one of"},
		{name: "empty provider", provider: "", creds: nil, wantErr: "provider must be one of"},
		{name: "missing key", provider: "cloudflare", creds: map[string]string{}, wantErr: "non-empty apiToken"},
		{name: "nil map", provider: "hetzner", creds: nil, wantErr: "non-empty apiToken"},
		{name: "blank value", provider: "cloudflare", creds: map[string]string{"apiToken": "  \t"}, wantErr: "non-empty apiToken"},
		{name: "one ovh key missing", provider: "ovh", creds: map[string]string{"endpoint": "ovh-eu", "applicationKey": "ak", "consumerKey": "ck"}, wantErr: "non-empty applicationSecret"},
		{name: "unknown key", provider: "cloudflare", creds: map[string]string{"apiToken": "t", "extra": "x"}, wantErr: "unknown key extra"},
		{name: "first unknown key in sort order", provider: "cloudflare", creds: map[string]string{"apiToken": "t", "zeta": "1", "alpha": "2"}, wantErr: "unknown key alpha"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := checkDNSCredentials(tc.provider, tc.creds)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("checkDNSCredentials = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("checkDNSCredentials = %v, want an error containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestCheckDNSCredentialsErrorsNeverCarryValues(t *testing.T) {
	const canary = "CANARY-secret-value-0451"
	err := checkDNSCredentials("cloudflare", map[string]string{"apiToken": canary, "stray": canary})
	if err == nil {
		t.Fatal("want an error for the unknown key")
	}
	if strings.Contains(err.Error(), canary) {
		t.Fatalf("error leaks a credential value: %v", err)
	}
}

// validHosted returns a hosted block that passes validateDNSHosted.
func validHosted() dnsHostedBody {
	return dnsHostedBody{
		SOA:         dnsSOABody{MName: "ns1.example.com", RName: "hostmaster.example.com", Refresh: 3600, Retry: 600, Expire: 86400, Minimum: 300},
		Nameservers: []string{"ns1.example.com"},
	}
}

func TestValidateDNSHosted(t *testing.T) {
	sixteenNS := make([]string, 16)
	for i := range sixteenNS {
		sixteenNS[i] = "ns.example.com"
	}
	sixteenSecondaries := make([]dnsSecondaryBody, 16)
	for i := range sixteenSecondaries {
		sixteenSecondaries[i] = dnsSecondaryBody{Address: "192.0.2.1", TSIGSecretRef: "tsig"}
	}
	tests := []struct {
		name    string
		mutate  func(h *dnsHostedBody)
		wantErr string
	}{
		{name: "valid", mutate: func(_ *dnsHostedBody) {}},
		{name: "minimum zero is valid", mutate: func(h *dnsHostedBody) { h.SOA.Minimum = 0 }},
		{name: "sixteen nameservers", mutate: func(h *dnsHostedBody) { h.Nameservers = sixteenNS }},
		{name: "sixteen secondaries", mutate: func(h *dnsHostedBody) { h.Secondaries = sixteenSecondaries }},
		{name: "empty mname", mutate: func(h *dnsHostedBody) { h.SOA.MName = "" }, wantErr: "soa mname and rname"},
		{name: "empty rname", mutate: func(h *dnsHostedBody) { h.SOA.RName = "" }, wantErr: "soa mname and rname"},
		{name: "long mname", mutate: func(h *dnsHostedBody) { h.SOA.MName = strings.Repeat("a", 254) }, wantErr: "soa mname and rname"},
		{name: "long rname", mutate: func(h *dnsHostedBody) { h.SOA.RName = strings.Repeat("a", 254) }, wantErr: "soa mname and rname"},
		{name: "refresh zero", mutate: func(h *dnsHostedBody) { h.SOA.Refresh = 0 }, wantErr: "refresh, retry and expire"},
		{name: "retry zero", mutate: func(h *dnsHostedBody) { h.SOA.Retry = 0 }, wantErr: "refresh, retry and expire"},
		{name: "expire zero", mutate: func(h *dnsHostedBody) { h.SOA.Expire = 0 }, wantErr: "refresh, retry and expire"},
		{name: "minimum negative", mutate: func(h *dnsHostedBody) { h.SOA.Minimum = -1 }, wantErr: "minimum at least 0"},
		{name: "no nameservers", mutate: func(h *dnsHostedBody) { h.Nameservers = nil }, wantErr: "between 1 and 16"},
		{name: "seventeen nameservers", mutate: func(h *dnsHostedBody) { h.Nameservers = append(slices.Clone(sixteenNS), "ns17.example.com") }, wantErr: "between 1 and 16"},
		{name: "empty nameserver", mutate: func(h *dnsHostedBody) { h.Nameservers = []string{"ns1.example.com", ""} }, wantErr: "each nameserver"},
		{name: "long nameserver", mutate: func(h *dnsHostedBody) { h.Nameservers = []string{strings.Repeat("a", 254)} }, wantErr: "each nameserver"},
		{name: "nameserver that is not a host name", mutate: func(h *dnsHostedBody) { h.Nameservers = []string{"not a host"} }, wantErr: "each nameserver"},
		{name: "nameserver with a trailing dot", mutate: func(h *dnsHostedBody) { h.Nameservers = []string{"ns1.example.com."} }},
		{name: "seventeen secondaries", mutate: func(h *dnsHostedBody) {
			h.Secondaries = append(slices.Clone(sixteenSecondaries), dnsSecondaryBody{Address: "192.0.2.2", TSIGSecretRef: "tsig"})
		}, wantErr: "at most 16 entries"},
		{name: "secondary without address", mutate: func(h *dnsHostedBody) {
			h.Secondaries = []dnsSecondaryBody{{TSIGSecretRef: "tsig"}}
		}, wantErr: "needs an address"},
		{name: "secondary with long address", mutate: func(h *dnsHostedBody) {
			h.Secondaries = []dnsSecondaryBody{{Address: strings.Repeat("1", 65), TSIGSecretRef: "tsig"}}
		}, wantErr: "needs an address"},
		{name: "secondary without tsig ref", mutate: func(h *dnsHostedBody) {
			h.Secondaries = []dnsSecondaryBody{{Address: "192.0.2.1"}}
		}, wantErr: "tsigSecretRef"},
		{name: "secondary with long tsig ref", mutate: func(h *dnsHostedBody) {
			h.Secondaries = []dnsSecondaryBody{{Address: "192.0.2.1", TSIGSecretRef: strings.Repeat("t", 254)}}
		}, wantErr: "tsigSecretRef"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := validHosted()
			tc.mutate(&h)
			err := validateDNSHosted(h)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("validateDNSHosted = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("validateDNSHosted = %v, want an error containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestDNSTTLOrDefault(t *testing.T) {
	tests := []struct {
		name    string
		in      int64
		want    int64
		wantErr bool
	}{
		{name: "omitted takes the default", in: 0, want: 300},
		{name: "lower bound", in: 60, want: 60},
		{name: "upper bound", in: 86400, want: 86400},
		{name: "below the range", in: 59, wantErr: true},
		{name: "above the range", in: 86401, wantErr: true},
		{name: "negative", in: -5, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := dnsTTLOrDefault(tc.in)
			if (err != nil) != tc.wantErr {
				t.Fatalf("dnsTTLOrDefault(%d) error = %v, wantErr %v", tc.in, err, tc.wantErr)
			}
			if tc.wantErr {
				if id := dnsFxMsgID(err); id != "server.dns.zone_invalid" {
					t.Fatalf("error id = %q, want server.dns.zone_invalid", id)
				}
				return
			}
			if got != tc.want {
				t.Fatalf("dnsTTLOrDefault(%d) = %d, want %d", tc.in, got, tc.want)
			}
		})
	}
}

func TestPlanDNSZoneRejects(t *testing.T) {
	hosted := validHosted()
	badHosted := validHosted()
	badHosted.SOA.MName = ""
	tests := []struct {
		name   string
		body   dnsZoneCreateBody
		wantID string
	}{
		{name: "invalid zone", body: dnsZoneCreateBody{Zone: "not a zone", Kind: "Hosted", Hosted: &hosted}, wantID: "server.dns.zone_invalid"},
		{name: "object name too long", body: dnsZoneCreateBody{Zone: strings.Repeat("a", 60) + ".com", Kind: "Hosted", Hosted: &hosted}, wantID: "server.dns.zone_invalid"},
		{name: "ttl out of range", body: dnsZoneCreateBody{Zone: "example.com", Kind: "Hosted", Hosted: &hosted, DefaultTTL: 30}, wantID: "server.dns.zone_invalid"},
		{name: "unknown kind", body: dnsZoneCreateBody{Zone: "example.com", Kind: "Delegated"}, wantID: "server.dns.zone_invalid"},
		{name: "kind is case sensitive", body: dnsZoneCreateBody{Zone: "example.com", Kind: "provider", Provider: "cloudflare"}, wantID: "server.dns.zone_invalid"},
		{name: "provider zone with hosted block", body: dnsZoneCreateBody{Zone: "example.com", Kind: "Provider", Provider: "cloudflare", Credentials: map[string]string{"apiToken": "t"}, Hosted: &hosted}, wantID: "server.dns.zone_invalid"},
		{name: "unknown provider", body: dnsZoneCreateBody{Zone: "example.com", Kind: "Provider", Provider: "route53", Credentials: map[string]string{"apiToken": "t"}}, wantID: "server.dns.zone_invalid"},
		{name: "missing credentials", body: dnsZoneCreateBody{Zone: "example.com", Kind: "Provider", Provider: "cloudflare"}, wantID: "server.dns.credentials_invalid"},
		{name: "unknown credential key", body: dnsZoneCreateBody{Zone: "example.com", Kind: "Provider", Provider: "cloudflare", Credentials: map[string]string{"apiToken": "t", "x": "y"}}, wantID: "server.dns.credentials_invalid"},
		{name: "hosted zone with provider", body: dnsZoneCreateBody{Zone: "example.com", Kind: "Hosted", Provider: "cloudflare", Hosted: &hosted}, wantID: "server.dns.zone_invalid"},
		{name: "hosted zone with credentials", body: dnsZoneCreateBody{Zone: "example.com", Kind: "Hosted", Credentials: map[string]string{"apiToken": "t"}, Hosted: &hosted}, wantID: "server.dns.zone_invalid"},
		{name: "hosted zone without hosted block", body: dnsZoneCreateBody{Zone: "example.com", Kind: "Hosted"}, wantID: "server.dns.zone_invalid"},
		{name: "hosted zone with invalid hosted block", body: dnsZoneCreateBody{Zone: "example.com", Kind: "Hosted", Hosted: &badHosted}, wantID: "server.dns.zone_invalid"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := planDNSZone(tc.body)
			if err == nil {
				t.Fatal("planDNSZone returned no error")
			}
			if id := dnsFxMsgID(err); id != tc.wantID {
				t.Fatalf("error id = %q, want %q (err=%v)", id, tc.wantID, err)
			}
		})
	}
}

func TestPlanDNSZoneProvider(t *testing.T) {
	plan, err := planDNSZone(dnsZoneCreateBody{
		Zone: "Game.Example.com.", Kind: "Provider", Provider: "cloudflare",
		Credentials: map[string]string{"apiToken": "tok"}, DefaultTTL: 120,
	})
	if err != nil {
		t.Fatalf("planDNSZone: %v", err)
	}
	if plan.zone != "game.example.com" || plan.objName != "game-example-com" || plan.kind != "Provider" || plan.provider != "cloudflare" {
		t.Fatalf("plan identity = %+v", plan)
	}
	if plan.secretName != "dns-game-example-com" {
		t.Fatalf("secretName = %q, want dns-game-example-com", plan.secretName)
	}
	if string(plan.secretData["apiToken"]) != "tok" || len(plan.secretData) != 1 {
		t.Fatalf("secretData = %v, want the one apiToken key", plan.secretData)
	}
	want := map[string]any{
		"zone": "game.example.com", "kind": "Provider", "provider": "cloudflare",
		"credentialsSecretRef": "dns-game-example-com", "defaultTTL": int64(120),
	}
	for k, v := range want {
		if plan.spec[k] != v {
			t.Fatalf("spec[%s] = %v, want %v", k, plan.spec[k], v)
		}
	}
	if _, ok := plan.spec["hosted"]; ok {
		t.Fatal("provider spec carries a hosted block")
	}
}

func TestPlanDNSZoneHosted(t *testing.T) {
	hosted := validHosted()
	hosted.Secondaries = []dnsSecondaryBody{{Address: "192.0.2.9", TSIGSecretRef: "tsig-a"}}
	plan, err := planDNSZone(dnsZoneCreateBody{Zone: "example.com", Kind: "Hosted", Hosted: &hosted})
	if err != nil {
		t.Fatalf("planDNSZone: %v", err)
	}
	if plan.secretName != "" || plan.secretData != nil || plan.provider != "" {
		t.Fatalf("hosted plan carries credentials: %+v", plan)
	}
	if plan.spec["defaultTTL"] != int64(300) || plan.spec["kind"] != "Hosted" {
		t.Fatalf("spec = %v, want defaultTTL 300 and kind Hosted", plan.spec)
	}
	h, ok := plan.spec["hosted"].(map[string]any)
	if !ok {
		t.Fatalf("spec.hosted = %T, want a map", plan.spec["hosted"])
	}
	soa, _ := h["soa"].(map[string]any)
	if soa["mname"] != "ns1.example.com" || soa["refresh"] != int64(3600) {
		t.Fatalf("hosted.soa = %v", soa)
	}
	if ns, _ := h["nameservers"].([]any); len(ns) != 1 || ns[0] != "ns1.example.com" {
		t.Fatalf("hosted.nameservers = %v", h["nameservers"])
	}
	if sec, _ := h["secondaries"].([]any); len(sec) != 1 {
		t.Fatalf("hosted.secondaries = %v, want one entry", h["secondaries"])
	}
}

func TestDNSZonePlanZoneObject(t *testing.T) {
	plan, err := planDNSZone(dnsZoneCreateBody{
		Zone: "example.com", Kind: "Provider", Provider: "hetzner", Credentials: map[string]string{"apiToken": "t"},
	})
	if err != nil {
		t.Fatalf("planDNSZone: %v", err)
	}
	obj := plan.zoneObject()
	if obj.GetKind() != "DNSZone" || obj.GetAPIVersion() != "gameplane.local/v1alpha1" || obj.GetName() != "example-com" {
		t.Fatalf("object = %s %s %s", obj.GetAPIVersion(), obj.GetKind(), obj.GetName())
	}
	if obj.GetNamespace() != "" {
		t.Fatalf("namespace = %q, want a cluster-scoped object", obj.GetNamespace())
	}
	if got := zoneSpecString(obj, "provider"); got != "hetzner" {
		t.Fatalf("spec.provider = %q, want hetzner", got)
	}
	if got := obj.GetAnnotations()[dnsDeleteCredentialsAnnotation]; got != "true" {
		t.Fatalf("annotation %s = %q, want true on a zone whose Secret the API creates", dnsDeleteCredentialsAnnotation, got)
	}
}

func TestZoneSpecAccessors(t *testing.T) {
	obj := dnsFxProviderZone("example.com", "ovh")
	zone, kind := zoneKind(obj)
	if zone != "example.com" || kind != "Provider" {
		t.Fatalf("zoneKind = %q, %q", zone, kind)
	}
	if got := zoneSpecString(obj, "missing"); got != "" {
		t.Fatalf("zoneSpecString(missing) = %q, want empty", got)
	}
	if got := zoneDefaultTTL(obj); got != 300 {
		t.Fatalf("zoneDefaultTTL = %d, want 300", got)
	}
	if err := unstructured.SetNestedField(obj.Object, int64(900), "spec", "defaultTTL"); err != nil {
		t.Fatalf("set ttl: %v", err)
	}
	if got := zoneDefaultTTL(obj); got != 900 {
		t.Fatalf("zoneDefaultTTL = %d, want 900", got)
	}
	unset := dnsFxZoneObj("z", "example.com", "Provider", nil)
	if got := zoneDefaultTTL(unset); got != dnsDefaultTTL {
		t.Fatalf("zoneDefaultTTL without spec.defaultTTL = %d, want %d", got, dnsDefaultTTL)
	}
}

func TestHostedOf(t *testing.T) {
	t.Run("absent", func(t *testing.T) {
		if got := hostedOf(dnsFxProviderZone("example.com", "ovh")); got != nil {
			t.Fatalf("hostedOf = %+v, want nil", got)
		}
	})
	t.Run("decoded", func(t *testing.T) {
		got := hostedOf(dnsFxHostedZone("example.com"))
		if got == nil {
			t.Fatal("hostedOf = nil, want the hosted block")
		}
		if got.SOA.MName != "ns1.example.com" || got.SOA.Refresh != 3600 || len(got.Nameservers) != 1 {
			t.Fatalf("hostedOf = %+v", got)
		}
	})
	t.Run("not a map", func(t *testing.T) {
		obj := dnsFxZoneObj("z", "example.com", "Hosted", map[string]any{"hosted": "oops"})
		if got := hostedOf(obj); got != nil {
			t.Fatalf("hostedOf = %+v, want nil for a non-map", got)
		}
	})
	t.Run("field of the wrong type", func(t *testing.T) {
		obj := dnsFxZoneObj("z", "example.com", "Hosted", map[string]any{"hosted": map[string]any{
			"soa": map[string]any{"refresh": "not-a-number"},
		}})
		if got := hostedOf(obj); got != nil {
			t.Fatalf("hostedOf = %+v, want nil when the block does not decode", got)
		}
	})
}

func TestStatusString(t *testing.T) {
	obj := dnsFxProviderZone("example.com", "ovh")
	if got := statusString(obj, "state"); got != "" {
		t.Fatalf("statusString without status = %q, want empty", got)
	}
	if err := unstructured.SetNestedField(obj.Object, "Ready", "status", "state"); err != nil {
		t.Fatalf("set status: %v", err)
	}
	if got := statusString(obj, "state"); got != "Ready" {
		t.Fatalf("statusString = %q, want Ready", got)
	}
}

func TestProviderCredentialsReady(t *testing.T) {
	zone := dnsFxProviderZone("example.com", "ovh")
	full := map[string][]byte{"endpoint": []byte("e"), "applicationKey": []byte("k"), "applicationSecret": []byte("s"), "consumerKey": []byte("c")}
	partial := map[string][]byte{"endpoint": []byte("e"), "applicationKey": []byte("k"), "applicationSecret": []byte("s")}
	tests := []struct {
		name string
		obj  *unstructured.Unstructured
		data map[string][]byte // nil means no Secret
		want bool
	}{
		{name: "all keys present", obj: zone, data: full, want: true},
		{name: "key missing", obj: zone, data: partial, want: false},
		{name: "key empty", obj: zone, data: map[string][]byte{"endpoint": []byte("e"), "applicationKey": []byte("k"), "applicationSecret": []byte("s"), "consumerKey": {}}, want: false},
		{name: "secret absent", obj: zone, data: nil, want: false},
		{name: "no secret ref", obj: dnsFxZoneObj("z", "example.com", "Provider", map[string]any{"provider": "ovh"}), data: full, want: false},
		{name: "no provider", obj: dnsFxZoneObj("z", "example.com", "Provider", map[string]any{"credentialsSecretRef": "dns-example-com"}), data: full, want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newDNSFx(t)
			if tc.data != nil {
				if _, err := f.typed.CoreV1().Secrets(dnsFxOVHNS).Create(t.Context(),
					dnsFxSecret(dnsFxOVHNS, "dns-example-com", dnsFxManagedLabels("ovh"), tc.data), metav1.CreateOptions{}); err != nil {
					t.Fatalf("create secret: %v", err)
				}
			}
			if got := f.target().providerCredentialsReady(t.Context(), tc.obj); got != tc.want {
				t.Fatalf("providerCredentialsReady = %v, want %v", got, tc.want)
			}
		})
	}

	t.Run("unreadable secret", func(t *testing.T) {
		f := newDNSFx(t)
		dnsFxFail(f.typed, "get", "secrets", errors.New("apiserver down"))
		if f.target().providerCredentialsReady(t.Context(), zone) {
			t.Fatal("providerCredentialsReady = true for an unreadable Secret")
		}
	})
}

func TestTSIGReady(t *testing.T) {
	two := &dnsHostedBody{Secondaries: []dnsSecondaryBody{
		{Address: "192.0.2.1", TSIGSecretRef: "tsig-a"},
		{Address: "192.0.2.2", TSIGSecretRef: "tsig-b"},
	}}
	tests := []struct {
		name    string
		h       *dnsHostedBody
		secrets []string
		want    bool
	}{
		{name: "no hosted block", h: nil, want: false},
		{name: "no secondaries", h: &dnsHostedBody{}, want: false},
		{name: "one secret missing", h: two, secrets: []string{"tsig-a"}, want: false},
		{name: "all secrets present", h: two, secrets: []string{"tsig-a", "tsig-b"}, want: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newDNSFx(t)
			for _, s := range tc.secrets {
				if _, err := f.typed.CoreV1().Secrets(dnsFxSecretNS).Create(t.Context(),
					dnsFxSecret(dnsFxSecretNS, s, nil, map[string][]byte{"key": []byte("k")}), metav1.CreateOptions{}); err != nil {
					t.Fatalf("create secret %s: %v", s, err)
				}
			}
			if got := f.target().tsigReady(t.Context(), tc.h); got != tc.want {
				t.Fatalf("tsigReady = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestZoneView(t *testing.T) {
	t.Run("provider zone with status", func(t *testing.T) {
		f := newDNSFx(t)
		obj := dnsFxProviderZone("example.com", "cloudflare")
		for path, v := range map[string]any{"state": "Ready", "message": "synced", "lastSyncTime": "2026-01-02T03:04:05Z"} {
			if err := unstructured.SetNestedField(obj.Object, v, "status", path); err != nil {
				t.Fatalf("set status.%s: %v", path, err)
			}
		}
		if err := unstructured.SetNestedField(obj.Object, int64(7), "status", "ownedRecords"); err != nil {
			t.Fatalf("set ownedRecords: %v", err)
		}
		if err := unstructured.SetNestedField(obj.Object, true, "spec", "paused"); err != nil {
			t.Fatalf("set paused: %v", err)
		}
		if _, err := f.typed.CoreV1().Secrets(dnsFxCloudflareNS).Create(t.Context(),
			dnsFxSecret(dnsFxCloudflareNS, "dns-example-com", dnsFxManagedLabels("cloudflare"), map[string][]byte{"apiToken": []byte("t")}), metav1.CreateOptions{}); err != nil {
			t.Fatalf("create secret: %v", err)
		}
		v := f.target().zoneView(t.Context(), obj)
		if v.Name != "example-com" || v.Zone != "example.com" || v.Kind != "Provider" || v.Provider != "cloudflare" {
			t.Fatalf("identity = %+v", v)
		}
		if v.State != "Ready" || v.Message != "synced" || v.OwnedRecords != 7 || !v.Paused || !v.CredentialsSet {
			t.Fatalf("status fields = %+v", v)
		}
		if v.LastSyncTime == nil || *v.LastSyncTime != "2026-01-02T03:04:05Z" {
			t.Fatalf("LastSyncTime = %v", v.LastSyncTime)
		}
		if v.Hosted != nil || v.Cluster != "local" || v.DefaultTTL != 300 {
			t.Fatalf("hosted/cluster/ttl = %+v", v)
		}
	})

	t.Run("fresh hosted zone is pending", func(t *testing.T) {
		f := newDNSFx(t)
		obj := dnsFxHostedZone("example.com")
		if err := unstructured.SetNestedField(obj.Object, int64(42), "status", "serial"); err != nil {
			t.Fatalf("set serial: %v", err)
		}
		v := f.target().zoneView(t.Context(), obj)
		if v.State != "Pending" || v.LastSyncTime != nil || v.Message != "" {
			t.Fatalf("fresh view = %+v, want Pending with no sync time", v)
		}
		if v.Hosted == nil || v.Hosted.SOA.MName != "ns1.example.com" || v.Serial != 42 {
			t.Fatalf("hosted view = %+v", v)
		}
		if v.CredentialsSet {
			t.Fatal("CredentialsSet = true for a hosted zone without secondaries")
		}
	})

	t.Run("hosted zone with TSIG secrets", func(t *testing.T) {
		f := newDNSFx(t)
		obj := dnsFxHostedZone("example.com")
		hosted := dnsFxHostedMap()
		hosted["secondaries"] = []any{map[string]any{"address": "192.0.2.5", "tsigSecretRef": "tsig-a"}}
		if err := unstructured.SetNestedField(obj.Object, hosted, "spec", "hosted"); err != nil {
			t.Fatalf("set hosted: %v", err)
		}
		if _, err := f.typed.CoreV1().Secrets(dnsFxSecretNS).Create(t.Context(),
			dnsFxSecret(dnsFxSecretNS, "tsig-a", nil, map[string][]byte{"key": []byte("k")}), metav1.CreateOptions{}); err != nil {
			t.Fatalf("create secret: %v", err)
		}
		if v := f.target().zoneView(t.Context(), obj); !v.CredentialsSet {
			t.Fatalf("CredentialsSet = false, want true with the TSIG Secret present: %+v", v)
		}
	})
}

func TestPutDNSCredentials(t *testing.T) {
	ctx := t.Context()
	const name = "dns-example-com"

	t.Run("creates a labelled Secret", func(t *testing.T) {
		f := newDNSFx(t)
		created, err := putDNSCredentials(ctx, f.target(), name, "cloudflare", map[string][]byte{"apiToken": []byte("t1")})
		if err != nil || !created {
			t.Fatalf("putDNSCredentials = %v, %v, want created", created, err)
		}
		sec, err := f.typed.CoreV1().Secrets(dnsFxSecretNS).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			t.Fatalf("get secret: %v", err)
		}
		if sec.Labels[dnsProviderLabel] != "cloudflare" || sec.Labels[ManagedByLabel] != managedByValue || string(sec.Data["apiToken"]) != "t1" {
			t.Fatalf("secret = labels %v data %v", sec.Labels, sec.Data)
		}
	})

	t.Run("replaces the whole data map of a managed Secret", func(t *testing.T) {
		f := newDNSFx(t)
		old := dnsFxSecret(dnsFxSecretNS, name, dnsFxManagedLabels("ovh"), map[string][]byte{"endpoint": []byte("old"), "consumerKey": []byte("old")})
		if _, err := f.typed.CoreV1().Secrets(dnsFxSecretNS).Create(ctx, old, metav1.CreateOptions{}); err != nil {
			t.Fatalf("seed secret: %v", err)
		}
		created, err := putDNSCredentials(ctx, f.target(), name, "cloudflare", map[string][]byte{"apiToken": []byte("new")})
		if err != nil || created {
			t.Fatalf("putDNSCredentials = %v, %v, want an update", created, err)
		}
		sec, err := f.typed.CoreV1().Secrets(dnsFxSecretNS).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			t.Fatalf("get secret: %v", err)
		}
		if len(sec.Data) != 1 || string(sec.Data["apiToken"]) != "new" {
			t.Fatalf("data = %v, want only the new apiToken", sec.Data)
		}
		if sec.Labels[dnsProviderLabel] != "cloudflare" {
			t.Fatalf("provider label = %q, want cloudflare", sec.Labels[dnsProviderLabel])
		}
	})

	notManaged := []struct {
		label  string
		labels map[string]string
	}{
		{"no labels", nil},
		{"managed-by label only", map[string]string{ManagedByLabel: managedByValue}},
		{"credentials label only", map[string]string{dnsProviderLabel: "ovh"}},
		{"managed-by of another manager", map[string]string{ManagedByLabel: "someone-else", dnsProviderLabel: "ovh"}},
	}
	for _, nm := range notManaged {
		label, labels := nm.label, nm.labels
		t.Run("refuses a Secret that is not managed: "+label, func(t *testing.T) {
			f := newDNSFx(t)
			if _, err := f.typed.CoreV1().Secrets(dnsFxSecretNS).Create(ctx,
				dnsFxSecret(dnsFxSecretNS, name, labels, map[string][]byte{"keep": []byte("me")}), metav1.CreateOptions{}); err != nil {
				t.Fatalf("seed secret: %v", err)
			}
			_, err := putDNSCredentials(ctx, f.target(), name, "cloudflare", map[string][]byte{"apiToken": []byte("x")})
			if id := dnsFxMsgID(err); id != "server.dns.secret_not_managed" {
				t.Fatalf("error = %v, want server.dns.secret_not_managed", err)
			}
			sec, getErr := f.typed.CoreV1().Secrets(dnsFxSecretNS).Get(ctx, name, metav1.GetOptions{})
			if getErr != nil || string(sec.Data["keep"]) != "me" {
				t.Fatalf("existing Secret was changed: %v %v", sec, getErr)
			}
		})
	}

	t.Run("create error other than exists", func(t *testing.T) {
		f := newDNSFx(t)
		boom := errors.New("quota exceeded")
		dnsFxFail(f.typed, "create", "secrets", boom)
		_, err := putDNSCredentials(ctx, f.target(), name, "cloudflare", map[string][]byte{"apiToken": []byte("x")})
		if !errors.Is(err, boom) {
			t.Fatalf("error = %v, want the create error", err)
		}
	})

	t.Run("read error after exists", func(t *testing.T) {
		f := newDNSFx(t)
		dnsFxFail(f.typed, "create", "secrets", apierrors.NewAlreadyExists(schema.GroupResource{Resource: "secrets"}, name))
		boom := errors.New("read failed")
		dnsFxFail(f.typed, "get", "secrets", boom)
		_, err := putDNSCredentials(ctx, f.target(), name, "cloudflare", map[string][]byte{"apiToken": []byte("x")})
		if !errors.Is(err, boom) {
			t.Fatalf("error = %v, want the get error", err)
		}
	})

	t.Run("update error", func(t *testing.T) {
		f := newDNSFx(t)
		if _, err := f.typed.CoreV1().Secrets(dnsFxSecretNS).Create(ctx,
			dnsFxSecret(dnsFxSecretNS, name, dnsFxManagedLabels("cloudflare"), map[string][]byte{"apiToken": []byte("o")}), metav1.CreateOptions{}); err != nil {
			t.Fatalf("seed secret: %v", err)
		}
		boom := errors.New("update failed")
		dnsFxFail(f.typed, "update", "secrets", boom)
		_, err := putDNSCredentials(ctx, f.target(), name, "cloudflare", map[string][]byte{"apiToken": []byte("x")})
		if !errors.Is(err, boom) {
			t.Fatalf("error = %v, want the update error", err)
		}
	})
}

func TestCreateDNSCredentials(t *testing.T) {
	ctx := t.Context()
	f := newDNSFx(t)
	if err := createDNSCredentials(ctx, f.target(), "dns-a", "hetzner", map[string][]byte{"apiToken": []byte("t")}); err != nil {
		t.Fatalf("createDNSCredentials: %v", err)
	}
	sec, err := f.typed.CoreV1().Secrets(dnsFxSecretNS).Get(ctx, "dns-a", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get secret: %v", err)
	}
	if sec.Labels[dnsProviderLabel] != "hetzner" || sec.Labels[ManagedByLabel] != managedByValue || string(sec.Data["apiToken"]) != "t" {
		t.Fatalf("secret = labels %v data %v", sec.Labels, sec.Data)
	}

	err = createDNSCredentials(ctx, f.target(), "dns-a", "hetzner", map[string][]byte{"apiToken": []byte("other")})
	if !apierrors.IsAlreadyExists(err) {
		t.Fatalf("second create error = %v, want AlreadyExists through the wrap", err)
	}
	if !strings.Contains(err.Error(), "create credentials secret dns-a") {
		t.Fatalf("error %q does not name the Secret", err)
	}
	sec, err = f.typed.CoreV1().Secrets(dnsFxSecretNS).Get(ctx, "dns-a", metav1.GetOptions{})
	if err != nil || string(sec.Data["apiToken"]) != "t" {
		t.Fatalf("second create overwrote the Secret: %v %v", sec, err)
	}
}

func TestPreflightDNSSecret(t *testing.T) {
	ctx := t.Context()
	t.Run("free name", func(t *testing.T) {
		f := newDNSFx(t)
		if err := preflightDNSSecret(ctx, f.target(), "dns-free"); err != nil {
			t.Fatalf("preflightDNSSecret = %v, want nil", err)
		}
	})
	t.Run("taken name", func(t *testing.T) {
		f := newDNSFx(t)
		if _, err := f.typed.CoreV1().Secrets(dnsFxSecretNS).Create(ctx,
			dnsFxSecret(dnsFxSecretNS, "dns-taken", nil, nil), metav1.CreateOptions{}); err != nil {
			t.Fatalf("seed secret: %v", err)
		}
		err := preflightDNSSecret(ctx, f.target(), "dns-taken")
		if id := dnsFxMsgID(err); id != "server.dns.credentials_secret_exists" {
			t.Fatalf("error = %v, want server.dns.credentials_secret_exists", err)
		}
	})
	t.Run("read error", func(t *testing.T) {
		f := newDNSFx(t)
		boom := errors.New("read failed")
		dnsFxFail(f.typed, "get", "secrets", boom)
		if err := preflightDNSSecret(ctx, f.target(), "dns-x"); !errors.Is(err, boom) {
			t.Fatalf("preflightDNSSecret = %v, want the read error", err)
		}
	})
}
