//go:build e2e

package e2e

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// Spec 046 task T066: the cloud provider managers against real accounts.
// Each test skips unless its DNS_E2E_<PROVIDER>_* variables are set (CI
// passes them from repository secrets to the dns bucket only, so forks and
// local runs skip). The zone must be a test zone the account may write; the
// test writes only names under <clusterID>-<provider>.<zone> and the
// _gameplane-check TXT record of the write test.
//
// Every run uses its own dns.clusterID (ensureDNSLayer), so deleting the zone
// with keep_records=false withdraws only this run's records, never another
// run's. Records are read back from the zone's authoritative name servers
// (NS lookup through the runner's resolver, then direct queries to the first
// name server), so the check does not depend on any cache.
//
// Login tally: one e2e-admin login per test that runs.

// dnsProviderCase describes one provider: its credential keys (contracts/crds.md)
// and the environment variable each comes from.
type dnsProviderCase struct {
	provider string
	zoneEnv  string
	creds    map[string]string // credential key -> environment variable
}

var (
	dnsCloudflareCase = dnsProviderCase{
		provider: "cloudflare",
		zoneEnv:  "DNS_E2E_CLOUDFLARE_ZONE",
		creds:    map[string]string{"apiToken": "DNS_E2E_CLOUDFLARE_API_TOKEN"},
	}
	dnsOVHCase = dnsProviderCase{
		provider: "ovh",
		zoneEnv:  "DNS_E2E_OVH_ZONE",
		creds: map[string]string{
			"endpoint":          "DNS_E2E_OVH_ENDPOINT",
			"applicationKey":    "DNS_E2E_OVH_APPLICATION_KEY",
			"applicationSecret": "DNS_E2E_OVH_APPLICATION_SECRET",
			"consumerKey":       "DNS_E2E_OVH_CONSUMER_KEY",
		},
	}
	dnsHetznerCase = dnsProviderCase{
		provider: "hetzner",
		zoneEnv:  "DNS_E2E_HETZNER_ZONE",
		creds:    map[string]string{"apiToken": "DNS_E2E_HETZNER_API_TOKEN"},
	}
)

// configuredDNSProviders lists the providers whose test will run: the ones
// with every variable set.
func configuredDNSProviders() []string {
	var out []string
	for _, c := range []dnsProviderCase{dnsCloudflareCase, dnsOVHCase, dnsHetznerCase} {
		ready := strings.TrimSpace(os.Getenv(c.zoneEnv)) != ""
		for _, env := range c.creds {
			ready = ready && strings.TrimSpace(os.Getenv(env)) != ""
		}
		if ready {
			out = append(out, c.provider)
		}
	}
	return out
}

func TestDNS_ProviderCloudflare(t *testing.T) {
	t.Parallel()
	runDNSProviderCase(t, dnsCloudflareCase)
}

func TestDNS_ProviderOVH(t *testing.T) {
	t.Parallel()
	runDNSProviderCase(t, dnsOVHCase)
}

func TestDNS_ProviderHetzner(t *testing.T) {
	t.Parallel()
	runDNSProviderCase(t, dnsHetznerCase)
}

// runDNSProviderCase connects the zone, publishes, updates and withdraws one
// server's A and SRV records at the provider, then disconnects the zone.
func runDNSProviderCase(t *testing.T, c dnsProviderCase) {
	t.Helper()
	// Skip before touching the cluster; name missing variables, never values.
	var missing []string
	zone := strings.TrimSuffix(strings.TrimSpace(os.Getenv(c.zoneEnv)), ".")
	if zone == "" {
		missing = append(missing, c.zoneEnv)
	}
	creds := make(map[string]string, len(c.creds))
	for key, env := range c.creds {
		v := strings.TrimSpace(os.Getenv(env))
		if v == "" {
			missing = append(missing, env)
			continue
		}
		creds[key] = v
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		t.Skipf("%s: set %s to run against a real account", c.provider, strings.Join(missing, ", "))
	}

	layer := enableDNSManager(t, c.provider)
	ctx := t.Context()
	suffix := time.Now().UnixNano() % 1_000_000_000
	tmpl := fmt.Sprintf("e2e-dns-%s-tmpl-%d", c.provider, suffix)
	gs := fmt.Sprintf("e2e-dns-%s-gs-%d", c.provider, suffix)
	host := fmt.Sprintf("%s-%s.%s", layer.clusterID, c.provider, zone)
	srvName := "_minecraft._tcp." + host
	const addr = "203.0.113.10"

	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	// Not t.Context(): it ends before the cleanups run, and the zone is
	// disconnected in one.
	admin := envInstance.apiClientContext(context.Background(), t, adminUsername, adminPassword)
	t.Cleanup(admin.Close)

	dnsCreateZone(t, admin, map[string]any{"zone": zone, "kind": "Provider", "provider": c.provider, "credentials": creds})
	zoneObj := dnsZoneObjectFor(t, zone)
	// Registered after admin.Close, so it runs first (cleanups are LIFO).
	t.Cleanup(func() {
		resp, body, err := admin.DoContext(context.Background(), http.MethodDelete,
			"/dns/zones/"+zoneObj+"?keep_records=false", nil)
		if err != nil {
			t.Errorf("disconnect %s: %v", zone, err)
			return
		}
		_ = resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			t.Errorf("disconnect %s: status %d, body %s", zone, resp.StatusCode, body)
		}
	})
	// US2 scenario 1: Connected after the write test at the provider.
	waitDNSZoneState(t, zoneObj, "Connected", 3*time.Minute)

	authoritative := authoritativeResolver(t, zone)
	lookupSRV := func(name string) ([]string, error) {
		lctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		_, srvs, err := authoritative.LookupSRV(lctx, "", "", name+".")
		var out []string
		for _, s := range srvs {
			out = append(out, fmt.Sprintf("%d %d %d %s", s.Priority, s.Weight, s.Port, s.Target))
		}
		return out, err
	}
	lookupHost := func(name string) ([]string, error) {
		lctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		return authoritative.LookupHost(lctx, name+".")
	}
	lookupTXT := func(name string) ([]string, error) {
		lctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		return authoritative.LookupTXT(lctx, name+".")
	}

	owner := t
	applyDNSTemplate(t, tmpl)

	if !t.Run("publish", func(t *testing.T) {
		applyDNSGameServer(t, owner, gs, tmpl, map[string]any{"hostname": host, "dns": dnsMapping(addr, 40020)})
		waitGSDNSRecord(t, gs, "A", 3*time.Minute, publishedWith(addr))
		waitGSDNSRecord(t, gs, "SRV", 3*time.Minute, publishedWith("0 0 40020 "+host+"."))
		envInstance.Eventually(t, 5*time.Minute, func() (bool, string) {
			ips, err := lookupHost(host)
			if err != nil || !slices.Equal(ips, []string{addr}) {
				return false, fmt.Sprintf("A %s at the provider = %v (err=%v), want [%s]", host, ips, err, addr)
			}
			srv, err := lookupSRV(srvName)
			want := []string{"0 0 40020 " + host + "."}
			if err != nil || !slices.Equal(srv, want) {
				return false, fmt.Sprintf("SRV %s at the provider = %v (err=%v), want %v", srvName, srv, err, want)
			}
			txt, err := lookupTXT("_gameplane-owner." + host)
			if err != nil || !slices.ContainsFunc(txt, func(v string) bool {
				return strings.Contains(v, "cluster="+layer.clusterID+";ref="+dnsGamesNS+"/"+gs+";type=A")
			}) {
				return false, fmt.Sprintf("ownership marker of %s at the provider = %v (err=%v)", host, txt, err)
			}
			return true, ""
		})
	}) {
		return
	}

	if !t.Run("update", func(t *testing.T) {
		patchDNSGameServer(t, gs, map[string]any{"dns": dnsMapping(addr, 40021)})
		waitGSDNSRecord(t, gs, "SRV", 3*time.Minute, publishedWith("0 0 40021 "+host+"."))
		envInstance.Eventually(t, 5*time.Minute, func() (bool, string) {
			srv, err := lookupSRV(srvName)
			want := []string{"0 0 40021 " + host + "."}
			return err == nil && slices.Equal(srv, want),
				fmt.Sprintf("SRV %s at the provider = %v (err=%v), want only %v", srvName, srv, err, want)
		})
	}) {
		return
	}

	t.Run("withdraw", func(t *testing.T) {
		deleteDNSGameServer(t, gs, 5*time.Minute)
		envInstance.Eventually(t, 5*time.Minute, func() (bool, string) {
			ips, hostErr := lookupHost(host)
			srv, srvErr := lookupSRV(srvName)
			txt, txtErr := lookupTXT("_gameplane-owner." + host)
			return isNotFound(hostErr) && isNotFound(srvErr) && isNotFound(txtErr),
				fmt.Sprintf("still at the provider: A %v (%v), SRV %v (%v), marker %v (%v)", ips, hostErr, srv, srvErr, txt, txtErr)
		})
	})
}

// enableDNSManager waits for the manager of one provider, which ensureDNSLayer
// turned on together with the DNS layer.
func enableDNSManager(t *testing.T, provider string) dnsLayer {
	t.Helper()
	layer := ensureDNSLayer(t)
	dnsRollout(t, "gameplane-dns-"+provider)
	return layer
}

// authoritativeResolver returns a resolver that asks the zone's first
// authoritative name server directly.
func authoritativeResolver(t *testing.T, zone string) *net.Resolver {
	t.Helper()
	lctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	nss, err := net.DefaultResolver.LookupNS(lctx, zone+".")
	if err != nil || len(nss) == 0 {
		t.Fatalf("look up the name servers of %s: %v", zone, err)
	}
	server := net.JoinHostPort(strings.TrimSuffix(nss[0].Host, "."), "53")
	return &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, server)
		},
	}
}

// isNotFound reports an authoritative "no such name or no such record" answer.
func isNotFound(err error) bool {
	var dnsErr *net.DNSError
	return err != nil && errors.As(err, &dnsErr) && dnsErr.IsNotFound
}
