//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"text/template"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	"github.com/GameplanePanel/gameplane/test/e2e/internal/minecraft-java/minecraftproto"
)

// Spec 046 (DNS record managers), tasks T064 and T065.
//
// The dns bucket owns its kind cluster, like sftp: the first TestDNS_* test
// enables the DNS layer with `helm upgrade --reuse-values` (hub, RFC 2136
// manager, zone manager with a NodePort zone-dns Service, since kind has no
// cloud load balancer for it), then brings up the BIND fixture from
// testdata/dns/ and connects two zones through the panel API:
//
//   - test.lan, provider rfc2136: BIND is the primary, the rfc2136 manager
//     writes into it with dynamic updates signed by a TSIG key.
//   - hosted.lan and join.lan, Hosted: the zone manager is the hidden primary,
//     BIND is their secondary (zone transfer and NOTIFY signed with a second
//     TSIG key). join.lan carries only the Minecraft server of T065.
//
// The fixture is shared through sync.Once and never torn down: the cluster is
// discarded after the bucket. Login tally: one e2e-admin login for the
// fixture (the zone creates); the provider tests in dns_providers_e2e_test.go
// add one each when their secrets are set (at most 4 in all).

const (
	dnsSystemNS       = "gameplane-system"
	dnsGamesNS        = "gameplane-games"
	dnsFixtureNS      = "e2e-dns"
	dnsBindName       = "e2e-dns-bind"
	dnsBindConfSecret = "e2e-dns-bind-conf"
	dnsProbePod       = "e2e-dns-probe"
	dnsStrangerPod    = "e2e-dns-stranger"
	dnsHubDeploy      = "gameplane-dns-hub"
	dnsRFCDeploy      = "gameplane-dns-rfc2136"
	dnsZoneDeploy     = "gameplane-dns-zone"
	dnsZoneService    = "gameplane-dns-zone-dns"
	dnsRFCZone        = "test.lan"
	dnsHostedZone     = "hosted.lan"
	// dnsJoinZone is a second hosted zone for the Minecraft join (T065), so its
	// changes never race the serial checks on hosted.lan.
	dnsJoinZone       = "join.lan"
	dnsUpdateKey      = "gp-update"
	dnsXfrKey         = "gp-xfr"
	dnsXfrSecretName  = "e2e-dns-xfr"
	dnsTakenHost      = "taken.test.lan"
	dnsTakenAddr      = "198.51.100.99"
	dnsNotOwnedReason = "Not published: record exists and is not owned by Gameplane"
	dnsHintAnnotation = "external-dns.alpha.kubernetes.io/hostname"
	dnsCredLabel      = "gameplane.io/dns-credentials"
	// dnsMinecraftPort is the Service port of the Minecraft server in T065.
	// It is not 25565, so a client that ignores the SRV record cannot join.
	dnsMinecraftPort = 25599
)

var (
	dnsZoneGVR      = schema.GroupVersionResource{Group: "gameplane.local", Version: "v1alpha1", Resource: "dnszones"}
	dnsRecordSetGVR = schema.GroupVersionResource{Group: "gameplane.local", Version: "v1alpha1", Resource: "dnsrecordsets"}
)

// dnsLayer is what the chart install of the DNS layer gives the tests.
type dnsLayer struct {
	// clusterID is the add-on's clusterID: unique per CI run, so records left at a real
	// provider by another run are never this run's (dns_providers_e2e_test.go).
	clusterID string
	// credNS is the namespace of the zone manager's TSIG keys (OD-10), read
	// from the zone manager's --namespace flag so the test follows the chart.
	credNS string
}

// dnsFixture is the BIND fixture plus the two connected zones.
type dnsFixture struct {
	dnsLayer
	bindIP        string // ClusterIP of the BIND Service
	bindPodIP     string // the secondary's source address, on the hosted zone's allowed list
	zoneManagerIP string // ClusterIP of the zone manager's zone-dns Service
	probeIP       string // allowed secondary address (positive control)
	strangerIP    string // not on the allowed list
	xfrSecret     string // base64 TSIG secret of gp-xfr
	updateSecret  string // base64 TSIG secret of gp-update, which may also transfer test.lan
}

var (
	dnsLayerOnce    sync.Once
	dnsLayerReady   bool
	dnsLayerState   dnsLayer
	dnsFixtureOnce  sync.Once
	dnsFixtureReady bool
	dnsFixtureState dnsFixture
)

// TestDNS_RecordManagers is T064: RFC 2136 publish, update and withdraw of a
// game server's A and SRV records, refusal over a record Gameplane does not
// own, the ExternalDNS hint kept on the Service, a manager outage that keeps
// the published records, and the hosted zone (transfer to the BIND
// secondary, REFUSED for other addresses and for plain queries, serial kept
// across a zone manager restart).
func TestDNS_RecordManagers(t *testing.T) {
	t.Parallel()
	fx := ensureDNSFixture(t)

	t.Run("rfc2136", func(t *testing.T) {
		t.Parallel()
		dnsRFC2136Cases(t, fx)
	})
	t.Run("hosted", func(t *testing.T) {
		t.Parallel()
		dnsHostedCases(t, fx)
	})
}

func dnsRFC2136Cases(t *testing.T, fx dnsFixture) {
	suffix := time.Now().UnixNano() % 1_000_000_000
	tmpl := fmt.Sprintf("e2e-dns-rfc-tmpl-%d", suffix)
	gs := fmt.Sprintf("e2e-dns-rfc-gs-%d", suffix)
	taken := fmt.Sprintf("e2e-dns-taken-gs-%d", suffix)
	host := gs + "." + dnsRFCZone
	srvName := "_minecraft._tcp." + host
	const addr = "203.0.113.7"
	owner := t
	applyDNSTemplate(t, tmpl)

	if !t.Run("publish", func(t *testing.T) {
		applyDNSGameServer(t, owner, gs, tmpl, map[string]any{"hostname": host, "dns": dnsMapping(addr, 40000)})
		waitGSDNSRecord(t, gs, "A", 3*time.Minute, publishedWith(addr))
		waitGSDNSRecord(t, gs, "SRV", 3*time.Minute, publishedWith("0 0 40000 "+host+"."))
		fx.waitBindAnswer(t, "A", host, 2*time.Minute, addr)
		fx.waitBindAnswer(t, "SRV", srvName, 2*time.Minute, "0 0 40000 "+host+".")
		// FR-007: every record carries an ownership marker naming this cluster and server.
		ref := dnsGamesNS + "/" + gs
		fx.waitBindContains(t, "TXT", "_gameplane-owner."+host, 2*time.Minute,
			fmt.Sprintf("cluster=%s;ref=%s;type=A", fx.clusterID, ref))
		fx.waitBindContains(t, "TXT", "_gameplane-owner."+srvName, 2*time.Minute,
			fmt.Sprintf("cluster=%s;ref=%s;type=SRV", fx.clusterID, ref))
	}) {
		return
	}

	if !t.Run("hint-kept", func(t *testing.T) {
		requireExternalDNSHint(t, gs, host)
	}) {
		return
	}

	if !t.Run("update", func(t *testing.T) {
		patchDNSGameServer(t, gs, map[string]any{"dns": dnsMapping(addr, 40001)})
		// SC-002: the new port within 2 minutes, and no record with the old port left.
		fx.waitBindAnswer(t, "SRV", srvName, 2*time.Minute, "0 0 40001 "+host+".")
		waitGSDNSRecord(t, gs, "SRV", time.Minute, publishedWith("0 0 40001 "+host+"."))
		fx.waitBindAnswer(t, "A", host, time.Minute, addr)
	}) {
		return
	}

	if !t.Run("manager-down-keeps-records", func(t *testing.T) {
		zone := dnsZoneObjectName(dnsRFCZone)
		dnsScale(t, dnsRFCDeploy, 0)
		t.Cleanup(func() {
			// Never leave the manager down for the later subtests, even on failure.
			if out, err := envInstance.Kubectl(context.Background(), "-n", dnsSystemNS, "scale",
				"deployment/"+dnsRFCDeploy, "--replicas=1"); err != nil {
				t.Logf("restore %s: %v\n%s", dnsRFCDeploy, err, out)
			}
		})
		// US5: the hub marks the zone after 2 minutes of failed health checks.
		waitDNSZoneState(t, zone, "ManagerUnreachable", 4*time.Minute)

		// A change during the outage is queued (FR-013): the record is Pending and
		// the published records stay exactly as they were.
		patchDNSGameServer(t, gs, map[string]any{"dns": dnsMapping(addr, 40002)})
		waitGSDNSRecord(t, gs, "SRV", 2*time.Minute, func(r dnsRecordStatus) (bool, string) {
			return strings.HasPrefix(r.Reason, "Pending") || r.State == "Pending",
				fmt.Sprintf("SRV state=%q reason=%q, want Pending", r.State, r.Reason)
		})
		fx.requireBindAnswer(t, "A", host, addr)
		fx.requireBindAnswer(t, "SRV", srvName, "0 0 40001 "+host+".")

		dnsScale(t, dnsRFCDeploy, 1)
		waitDNSZoneState(t, zone, "Connected", 4*time.Minute)
		fx.waitBindAnswer(t, "SRV", srvName, 3*time.Minute, "0 0 40002 "+host+".")
		waitGSDNSRecord(t, gs, "SRV", time.Minute, publishedWith("0 0 40002 "+host+"."))
	}) {
		return
	}

	if !t.Run("unowned-record-refused", func(t *testing.T) {
		// taken.test.lan is in the BIND zone file with no ownership marker.
		applyDNSGameServer(t, t, taken, tmpl, map[string]any{"hostname": dnsTakenHost, "dns": dnsMapping("203.0.113.8", 40003)})
		waitGSDNSRecord(t, taken, "A", 3*time.Minute, func(r dnsRecordStatus) (bool, string) {
			return r.State == "NotPublished" && r.Reason == dnsNotOwnedReason,
				fmt.Sprintf("A state=%q reason=%q, want NotPublished %q", r.State, r.Reason, dnsNotOwnedReason)
		})
		waitGSDNSRecord(t, taken, "SRV", time.Minute, func(r dnsRecordStatus) (bool, string) {
			return r.State == "NotPublished", fmt.Sprintf("SRV state=%q reason=%q, want NotPublished", r.State, r.Reason)
		})
		fx.requireBindAnswer(t, "A", dnsTakenHost, dnsTakenAddr)
		fx.requireBindAnswer(t, "TXT", "_gameplane-owner."+dnsTakenHost)
		fx.requireBindAnswer(t, "SRV", "_minecraft._tcp."+dnsTakenHost)

		// Deleting the server must leave the hand-made record untouched (FR-007).
		deleteDNSGameServer(t, taken, 3*time.Minute)
		fx.requireBindAnswer(t, "A", dnsTakenHost, dnsTakenAddr)
	}) {
		return
	}

	t.Run("withdraw", func(t *testing.T) {
		patchDNSGameServer(t, gs, map[string]any{"dns": map[string]any{"publish": false}})
		fx.waitBindAnswer(t, "SRV", srvName, 2*time.Minute)
		fx.waitBindAnswer(t, "A", host, 2*time.Minute)
		fx.waitBindAnswer(t, "TXT", "_gameplane-owner."+host, 2*time.Minute)
		fx.waitBindAnswer(t, "TXT", "_gameplane-owner."+srvName, 2*time.Minute)
		envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
			_, err := envInstance.Dyn.Resource(dnsRecordSetGVR).Namespace(dnsGamesNS).Get(t.Context(), gs, metav1.GetOptions{})
			return apierrors.IsNotFound(err), fmt.Sprintf("DNSRecordSet %s still present (err=%v)", gs, err)
		})
		// OD-1 / FR-007a: the hint stays when publication is off.
		requireExternalDNSHint(t, gs, host)
	})
}

func dnsHostedCases(t *testing.T, fx dnsFixture) {
	ctx := t.Context()
	zone := dnsZoneObjectName(dnsHostedZone)
	suffix := time.Now().UnixNano() % 1_000_000_000
	tmpl := fmt.Sprintf("e2e-dns-hosted-tmpl-%d", suffix)
	gs := fmt.Sprintf("e2e-dns-hosted-gs-%d", suffix)
	host := gs + "." + dnsHostedZone
	srvName := "_minecraft._tcp." + host
	const addr = "203.0.113.9"
	owner := t
	applyDNSTemplate(t, tmpl)

	if !t.Run("zone-service-nodeport", func(t *testing.T) {
		// kind has no cloud load balancer for the zone manager; the chart's
		// NodePort mode serves 53 on TCP and UDP to the secondaries.
		svc, err := envInstance.K8s.CoreV1().Services(dnsSystemNS).Get(ctx, dnsZoneService, metav1.GetOptions{})
		if err != nil {
			t.Fatalf("get %s: %v", dnsZoneService, err)
		}
		if svc.Spec.Type != corev1.ServiceTypeNodePort {
			t.Fatalf("%s type = %s, want NodePort", dnsZoneService, svc.Spec.Type)
		}
		protocols := map[corev1.Protocol]bool{}
		for _, p := range svc.Spec.Ports {
			if p.Port == 53 && p.NodePort != 0 {
				protocols[p.Protocol] = true
			}
		}
		if !protocols[corev1.ProtocolTCP] || !protocols[corev1.ProtocolUDP] {
			t.Fatalf("%s ports = %+v, want port 53 TCP and UDP with node ports", dnsZoneService, svc.Spec.Ports)
		}
	}) {
		return
	}

	if !t.Run("axfr-to-bind", func(t *testing.T) {
		// The secondary holds the zone at the serial the hub stored (FR-016, FR-018).
		envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
			want := dnsZoneSerial(t, zone)
			got, ok := fx.bindSerial(t)
			return ok && want > 0 && got == want, fmt.Sprintf("BIND serial %d (answered=%v), zone status serial %d", got, ok, want)
		})
		fx.requireBindAnswer(t, "NS", dnsHostedZone, "ns1.test.lan.")
	}) {
		return
	}

	if !t.Run("publish-reaches-secondary", func(t *testing.T) {
		before := dnsZoneSerial(t, zone)
		applyDNSGameServer(t, owner, gs, tmpl, map[string]any{"hostname": host, "dns": dnsMapping(addr, 40010)})
		waitGSDNSRecord(t, gs, "A", 3*time.Minute, publishedWith(addr))
		waitGSDNSRecord(t, gs, "SRV", 3*time.Minute, publishedWith("0 0 40010 "+host+"."))
		// SC-005: the secondary serves the change within 2 minutes, through NOTIFY
		// (the SOA refresh is 3600 s).
		fx.waitBindAnswer(t, "A", host, 2*time.Minute, addr)
		fx.waitBindAnswer(t, "SRV", srvName, 2*time.Minute, "0 0 40010 "+host+".")
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			want := dnsZoneSerial(t, zone)
			got, ok := fx.bindSerial(t)
			return want > before && ok && got == want,
				fmt.Sprintf("zone serial %d (was %d, FR-017), BIND serial %d (answered=%v)", want, before, got, ok)
		})
	}) {
		return
	}

	if !t.Run("hidden-primary-refuses-queries", func(t *testing.T) {
		// FR-019: the zone manager never answers a plain query, even from an
		// allowed secondary's address.
		out, _ := digIn(t, dnsProbePod, "+tcp", "+time=3", "+tries=1", "@"+fx.zoneManagerIP, host, "A")
		if !strings.Contains(out, "status: REFUSED") {
			t.Fatalf("A query to the zone manager: want status REFUSED, got:\n%s", out)
		}
	}) {
		return
	}

	if !t.Run("axfr-refused-for-other-address", func(t *testing.T) {
		// Positive control: the allowed address with the key gets the whole zone.
		allowed, _ := digIn(t, dnsProbePod, "+time=5", "+tries=1", "-y", fx.tsigArg(), "@"+fx.zoneManagerIP, dnsHostedZone, "AXFR")
		if !strings.Contains(allowed, host+".") || !strings.Contains(allowed, addr) {
			t.Fatalf("AXFR from the allowed probe: want the zone with %s, got:\n%s", host, allowed)
		}
		// FR-016: the same key from an address not on the list is refused and logged.
		denied, _ := digIn(t, dnsStrangerPod, "+time=5", "+tries=1", "-y", fx.tsigArg(), "@"+fx.zoneManagerIP, dnsHostedZone, "AXFR")
		if strings.Contains(denied, addr) || !strings.Contains(denied, "Transfer failed") {
			t.Fatalf("AXFR from %s: want a failed transfer with no records, got:\n%s", fx.strangerIP, denied)
		}
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			logs, err := envInstance.Kubectl(t.Context(), "-n", dnsSystemNS, "logs", "deployment/"+dnsZoneDeploy, "--since=15m")
			if err != nil {
				return false, fmt.Sprintf("zone manager logs: %v", err)
			}
			for _, line := range strings.Split(logs, "\n") {
				if strings.Contains(line, fx.strangerIP) && strings.Contains(line, "AXFR") &&
					strings.Contains(line, "not an allowed secondary") {
					return true, ""
				}
			}
			return false, "no refusal logged for " + fx.strangerIP
		})
	}) {
		return
	}

	if !t.Run("restart-keeps-serial", func(t *testing.T) {
		serial := dnsZoneSerial(t, zone)
		if out, err := envInstance.Kubectl(t.Context(), "-n", dnsSystemNS, "rollout", "restart", "deployment/"+dnsZoneDeploy); err != nil {
			t.Fatalf("restart the zone manager: %v\n%s", err, out)
		}
		dnsRollout(t, dnsZoneDeploy)
		// FR-018 / US3 scenario 3: with no change in between, the restarted zone
		// manager serves the same serial again (the hub resends the content).
		envInstance.Eventually(t, 4*time.Minute, func() (bool, string) {
			got, ok := fx.zoneManagerSerial(t)
			return ok && got == serial, fmt.Sprintf("zone manager SOA serial %d (answered=%v), want %d", got, ok, serial)
		})
		if got := dnsZoneSerial(t, zone); got != serial {
			t.Fatalf("zone status serial %d after the restart, want %d", got, serial)
		}
		if got, ok := fx.bindSerial(t); !ok || got != serial {
			t.Fatalf("BIND serial %d (answered=%v) after the restart, want %d", got, ok, serial)
		}
		fx.requireBindAnswer(t, "A", host, addr)

		// The next change continues from the kept serial and reaches the secondary.
		patchDNSGameServer(t, gs, map[string]any{"dns": dnsMapping(addr, 40011)})
		fx.waitBindAnswer(t, "SRV", srvName, 2*time.Minute, "0 0 40011 "+host+".")
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			got, ok := fx.bindSerial(t)
			return ok && got > serial && got == dnsZoneSerial(t, zone),
				fmt.Sprintf("BIND serial %d (answered=%v), want more than %d and equal to the zone status", got, ok, serial)
		})
	}) {
		return
	}

	t.Run("withdraw", func(t *testing.T) {
		deleteDNSGameServer(t, gs, 3*time.Minute)
		fx.waitBindAnswer(t, "SRV", srvName, 2*time.Minute)
		fx.waitBindAnswer(t, "A", host, 2*time.Minute)
	})
}

// TestDNS_MinecraftJavaSRVJoin_Joined is T065: a real Minecraft Java server
// whose template declares _minecraft._tcp is published into the hosted zone
// join.lan; the test resolves the SRV record and the address through the BIND
// secondary (Go's resolver over TCP, as a client does) and completes a protocol
// login with the existing handshake client (minecraftproto) at the address and
// port it resolved.
//
// The server is a LoadBalancer (MetalLB in kind) with its game Service port
// moved to 25599, so a join that ignored the SRV port would fail. kind nodes
// have no ExternalIP, so NodePort exposure reports "node address unknown"
// there; the LoadBalancer path is the one a kind cluster can publish.
func TestDNS_MinecraftJavaSRVJoin_Joined(t *testing.T) {
	t.Parallel()
	skipUnlessGameInScope(t, "minecraft-java")
	// The hosted zone and its BIND secondary; the join resolves through BIND only.
	ensureDNSFixture(t)
	ctx := t.Context()

	spec := minecraftBotSpec()
	spec.Template = fmt.Sprintf("e2e-dns-mc-%d", time.Now().UnixNano()%1_000_000_000)
	spec.DisplayName = "E2E DNS Minecraft"
	spec.Expose = "LoadBalancer"
	spec.Env["PAUSE_WHEN_EMPTY_SECONDS"] = "-1"
	host := spec.Template + "-bot." + dnsJoinZone
	spec.SRV = []any{map[string]any{"service": "minecraft", "protocol": "tcp", "port": "game"}}
	spec.Networking = map[string]any{
		"hostname":      host,
		"portOverrides": []any{map[string]any{"name": "game", "servicePort": int64(dnsMinecraftPort)}},
	}
	gsName, ns := createGameBotServer(t, envInstance, spec)
	if ns != dnsGamesNS {
		t.Fatalf("game server namespace %s, want %s", ns, dnsGamesNS)
	}

	var lbIP string
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		svc, err := envInstance.K8s.CoreV1().Services(ns).Get(ctx, gsName, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		for _, ing := range svc.Status.LoadBalancer.Ingress {
			if ing.IP != "" {
				lbIP = ing.IP
				return true, ""
			}
		}
		return false, "the game Service has no load-balancer IP yet"
	})
	wantSRV := fmt.Sprintf("0 0 %d %s.", dnsMinecraftPort, host)
	waitGSDNSRecord(t, gsName, "A", 3*time.Minute, publishedWith(lbIP))
	waitGSDNSRecord(t, gsName, "SRV", 3*time.Minute, publishedWith(wantSRV))

	// Resolve through the BIND secondary only.
	local, stop := envInstance.PortForward(t, dnsFixtureNS, "svc/"+dnsBindName, 53)
	t.Cleanup(stop)
	resolver := dnsResolverVia(net.JoinHostPort("127.0.0.1", strconv.Itoa(local)))
	var joinAddr string
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		lctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		_, srvs, err := resolver.LookupSRV(lctx, "minecraft", "tcp", host+".")
		if err != nil || len(srvs) != 1 {
			return false, fmt.Sprintf("SRV lookup: %d answers, err=%v", len(srvs), err)
		}
		if srvs[0].Port != dnsMinecraftPort || srvs[0].Target != host+"." {
			return false, fmt.Sprintf("SRV %s:%d, want %s.:%d", srvs[0].Target, srvs[0].Port, host, dnsMinecraftPort)
		}
		addrs, err := resolver.LookupHost(lctx, srvs[0].Target)
		if err != nil || !slices.Contains(addrs, lbIP) {
			return false, fmt.Sprintf("A lookup of %s: %v err=%v, want %s", srvs[0].Target, addrs, err, lbIP)
		}
		joinAddr = net.JoinHostPort(lbIP, strconv.Itoa(int(srvs[0].Port)))
		return true, ""
	})

	// Negative control: the game's default port on the same address is not served.
	if conn, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(lbIP, "25565")); err == nil {
		_ = conn.Close()
		t.Fatalf("%s:25565 accepted a connection; the join would not prove the SRV port was used", lbIP)
	}

	envInstance.Eventually(t, 4*time.Minute, func() (bool, string) {
		jctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		_, res, err := minecraftproto.Connect(jctx, joinAddr, "gpdnsbot")
		if err != nil {
			return false, fmt.Sprintf("join %s: %v", joinAddr, err)
		}
		if res.Outcome != minecraftproto.Success {
			return false, fmt.Sprintf("join %s: outcome %d (%s), want Login Success", joinAddr, res.Outcome, res.Detail)
		}
		return true, ""
	})
}

// dnsRelease is the DNS add-on chart's fixed release name (spec 058).
const dnsRelease = "gameplane-dns"

// dnsLayerValues turns on the managers the shared fixture needs, and every
// provider manager this run has an account for. They all come with the first
// install, before any test starts restarting individual deployments: another
// Helm upgrade can restart them all.
func dnsLayerValues(clusterID string) string {
	values := "clusterID=" + clusterID +
		",managers.rfc2136.enabled=true,managers.zone.enabled=true,managers.zone.serviceType=NodePort"
	for _, provider := range configuredDNSProviders() {
		values += ",managers." + provider + ".enabled=true"
	}
	return values
}

// upgradeDNSAddon installs the DNS add-on beside the bucket's panel, or
// changes the installed one. Values set by an earlier call are kept.
func upgradeDNSAddon(t *testing.T, values string) {
	t.Helper()
	chart := addonChartDir(dnsRelease)
	if out, err := addonHelm(t.Context(), "dependency", "build", chart); err != nil {
		t.Fatalf("helm dependency build %s: %v\n%s", chart, err, out)
	}
	if out, err := addonHelm(t.Context(), "upgrade", "--install", dnsRelease, chart, "--namespace", dnsSystemNS,
		"--reuse-values", "--set", values, "--wait", "--timeout", "6m"); err != nil {
		t.Fatalf("helm upgrade --install %s (%s): %v\n%s", dnsRelease, values, err, out)
	}
}

// ensureDNSLayer installs the DNS add-on once per test process and returns
// what the tests need from it. A failure is reported by the test that ran the
// install; the others fail with a pointer to it.
func ensureDNSLayer(t *testing.T) dnsLayer {
	t.Helper()
	return ensureDNSLayerWith(t, func(clusterID string) { upgradeDNSAddon(t, dnsLayerValues(clusterID)) })
}

// ensureDNSLayerWith is ensureDNSLayer with another way to install the layer,
// for the test that starts from a release made before the split.
func ensureDNSLayerWith(t *testing.T, install func(clusterID string)) dnsLayer {
	t.Helper()
	dnsLayerOnce.Do(func() {
		id := dnsRunClusterID()
		install(id)
		// The hub and the managers are new. The operator keeps running and
		// notices the add-on by itself within two minutes.
		for _, d := range []string{"gameplane-operator", dnsHubDeploy, dnsRFCDeploy, dnsZoneDeploy} {
			dnsRollout(t, d)
		}
		dnsLayerState = dnsLayer{clusterID: id, credNS: dnsDeploymentArg(t, dnsZoneDeploy, "--namespace=")}
		dnsLayerReady = true
	})
	if !dnsLayerReady {
		t.Fatal("the DNS layer could not be enabled; see the log of the first TestDNS_* test")
	}
	return dnsLayerState
}

// ensureDNSFixture brings up the BIND fixture and connects test.lan and
// the hosted zones hosted.lan and join.lan once per test process.
func ensureDNSFixture(t *testing.T) dnsFixture {
	t.Helper()
	layer := ensureDNSLayer(t)
	dnsFixtureOnce.Do(func() {
		dnsFixtureState = setupDNSFixture(t, layer)
		dnsFixtureReady = true
	})
	if !dnsFixtureReady {
		t.Fatal("the DNS fixture could not be set up; see the log of the first TestDNS_* test")
	}
	return dnsFixtureState
}

func setupDNSFixture(t *testing.T, layer dnsLayer) dnsFixture {
	t.Helper()
	ctx := t.Context()
	fx := dnsFixture{dnsLayer: layer, xfrSecret: randomTSIGSecret(t)}
	fx.updateSecret = randomTSIGSecret(t)

	zm, err := envInstance.K8s.CoreV1().Services(dnsSystemNS).Get(ctx, dnsZoneService, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get the zone manager Service %s: %v", dnsZoneService, err)
	}
	fx.zoneManagerIP = zm.Spec.ClusterIP

	// Namespace and configuration first, so the BIND pod starts with its Secret.
	nsObj := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: dnsFixtureNS}}
	if _, err := envInstance.K8s.CoreV1().Namespaces().Create(ctx, nsObj, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
		t.Fatalf("create namespace %s: %v", dnsFixtureNS, err)
	}
	zoneFile, err := os.ReadFile(dnsTestdata(t, dnsRFCZone+".zone"))
	if err != nil {
		t.Fatalf("read the test.lan zone file: %v", err)
	}
	conf := renderNamedConf(t, map[string]any{
		"UpdateKey":     dnsUpdateKey,
		"UpdateSecret":  fx.updateSecret,
		"XfrKey":        dnsXfrKey,
		"XfrSecret":     fx.xfrSecret,
		"RFCZone":       dnsRFCZone,
		"HostedZones":   []string{dnsHostedZone, dnsJoinZone},
		"ZoneManagerIP": fx.zoneManagerIP,
	})
	putSecret(t, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: dnsBindConfSecret, Namespace: dnsFixtureNS},
		Data:       map[string][]byte{"named.conf": conf, dnsRFCZone + ".zone": zoneFile},
	})
	if out, err := envInstance.Kubectl(ctx, "apply", "-f", dnsTestdata(t, "bind.yaml")); err != nil {
		t.Fatalf("apply the BIND fixture: %v\n%s", err, out)
	}
	if out, err := envInstance.Kubectl(ctx, "-n", dnsFixtureNS, "rollout", "status", "deployment/"+dnsBindName, "--timeout=5m"); err != nil {
		t.Fatalf("BIND did not start: %v\n%s", err, out)
	}
	if out, err := envInstance.Kubectl(ctx, "-n", dnsFixtureNS, "wait", "--for=condition=Ready",
		"pod/"+dnsProbePod, "pod/"+dnsStrangerPod, "--timeout=5m"); err != nil {
		t.Fatalf("dig pods did not start: %v\n%s", err, out)
	}

	bindSvc, err := envInstance.K8s.CoreV1().Services(dnsFixtureNS).Get(ctx, dnsBindName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get the BIND Service: %v", err)
	}
	fx.bindIP = bindSvc.Spec.ClusterIP
	fx.bindPodIP = dnsRunningPodIP(t, "app.kubernetes.io/name="+dnsBindName)
	fx.probeIP = dnsRunningPodIP(t, "app.kubernetes.io/name="+dnsProbePod)
	fx.strangerIP = dnsRunningPodIP(t, "app.kubernetes.io/name="+dnsStrangerPod)

	// The zone manager's TSIG key for the secondaries. The admin creates it
	// (OD-9 #6); the zone manager reads it from the DNS credentials namespace.
	putSecret(t, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      dnsXfrSecretName,
			Namespace: layer.credNS,
			Labels:    map[string]string{dnsCredLabel: "zone"},
		},
		Data: map[string][]byte{
			"name":      []byte(dnsXfrKey),
			"algorithm": []byte("hmac-sha256"),
			"secret":    []byte(fx.xfrSecret),
		},
	})

	// Zones are connected through the panel API, as an admin does (US2, US3).
	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	admin := envInstance.APIClient(t, adminUsername, adminPassword)
	defer admin.Close()
	dnsCreateZone(t, admin, map[string]any{
		"zone":     dnsRFCZone,
		"kind":     "Provider",
		"provider": "rfc2136",
		"credentials": map[string]string{
			"server":        net.JoinHostPort(fx.bindIP, "53"),
			"tsigName":      dnsUpdateKey,
			"tsigAlgorithm": "hmac-sha256",
			"tsigSecret":    fx.updateSecret,
		},
	})
	for _, zone := range []string{dnsHostedZone, dnsJoinZone} {
		dnsCreateZone(t, admin, map[string]any{
			"zone": zone,
			"kind": "Hosted",
			"hosted": map[string]any{
				// refresh 3600: after the first load only NOTIFY brings changes in time.
				"soa": map[string]any{
					"mname": "ns1.test.lan", "rname": "hostmaster.test.lan",
					"refresh": 3600, "retry": 60, "expire": 1209600, "minimum": 60,
				},
				"nameservers": []string{"ns1.test.lan"},
				"secondaries": []map[string]string{
					{"address": fx.bindPodIP + "/32", "tsigSecretRef": dnsXfrSecretName},
					{"address": fx.probeIP + "/32", "tsigSecretRef": dnsXfrSecretName},
				},
			},
		})
	}
	// US2 scenario 1: Connected after the write test.
	for _, zone := range []string{dnsRFCZone, dnsHostedZone, dnsJoinZone} {
		waitDNSZoneState(t, dnsZoneObjectName(zone), "Connected", 3*time.Minute)
	}
	return fx
}

// dnsRunClusterID is the add-on's clusterID of this run: unique per CI run and
// attempt, random otherwise. It is a DNS label, as the chart requires.
func dnsRunClusterID() string {
	if run := os.Getenv("GITHUB_RUN_ID"); run != "" {
		return "e2e-" + run + "-" + getenvOr("GITHUB_RUN_ATTEMPT", "1")
	}
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return "e2e-" + hex.EncodeToString(b)
}

func randomTSIGSecret(t *testing.T) string {
	t.Helper()
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("generate a TSIG secret: %v", err)
	}
	return base64.StdEncoding.EncodeToString(b)
}

func dnsTestdata(t *testing.T, name string) string {
	t.Helper()
	p, err := filepath.Abs(filepath.Join("testdata", "dns", name))
	if err != nil {
		t.Fatalf("resolve testdata/dns/%s: %v", name, err)
	}
	return p
}

func renderNamedConf(t *testing.T, values map[string]any) []byte {
	t.Helper()
	tpl, err := template.ParseFiles(dnsTestdata(t, "named.conf.tmpl"))
	if err != nil {
		t.Fatalf("parse named.conf.tmpl: %v", err)
	}
	var buf bytes.Buffer
	if err := tpl.Execute(&buf, values); err != nil {
		t.Fatalf("render named.conf: %v", err)
	}
	return buf.Bytes()
}

// putSecret creates the Secret, or replaces its data and labels when it exists.
func putSecret(t *testing.T, s *corev1.Secret) {
	t.Helper()
	ctx := t.Context()
	secrets := envInstance.K8s.CoreV1().Secrets(s.Namespace)
	_, err := secrets.Create(ctx, s, metav1.CreateOptions{})
	if err == nil {
		return
	}
	if !apierrors.IsAlreadyExists(err) {
		t.Fatalf("create Secret %s/%s: %v", s.Namespace, s.Name, err)
	}
	cur, err := secrets.Get(ctx, s.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get Secret %s/%s: %v", s.Namespace, s.Name, err)
	}
	cur.Labels = s.Labels
	cur.Data = s.Data
	if _, err := secrets.Update(ctx, cur, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("update Secret %s/%s: %v", s.Namespace, s.Name, err)
	}
}

func dnsRunningPodIP(t *testing.T, selector string) string {
	t.Helper()
	pods, err := envInstance.K8s.CoreV1().Pods(dnsFixtureNS).List(t.Context(), metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		t.Fatalf("list pods %s: %v", selector, err)
	}
	for _, p := range pods.Items {
		if p.DeletionTimestamp == nil && p.Status.Phase == corev1.PodRunning && p.Status.PodIP != "" {
			return p.Status.PodIP
		}
	}
	t.Fatalf("no running pod with IP for %s", selector)
	return ""
}

func dnsRollout(t *testing.T, deployment string) {
	t.Helper()
	if out, err := envInstance.Kubectl(t.Context(), "-n", dnsSystemNS, "rollout", "status",
		"deployment/"+deployment, "--timeout=5m"); err != nil {
		t.Fatalf("rollout of %s: %v\n%s", deployment, err, out)
	}
}

func dnsScale(t *testing.T, deployment string, replicas int) {
	t.Helper()
	if out, err := envInstance.Kubectl(t.Context(), "-n", dnsSystemNS, "scale",
		"deployment/"+deployment, "--replicas="+strconv.Itoa(replicas)); err != nil {
		t.Fatalf("scale %s to %d: %v\n%s", deployment, replicas, err, out)
	}
	if replicas > 0 {
		dnsRollout(t, deployment)
	}
}

// dnsDeploymentArg returns the value of the flag prefix (for example
// "--namespace=") of the first container of a release Deployment.
func dnsDeploymentArg(t *testing.T, deployment, prefix string) string {
	t.Helper()
	d, err := envInstance.K8s.AppsV1().Deployments(dnsSystemNS).Get(t.Context(), deployment, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get deployment %s: %v", deployment, err)
	}
	for _, c := range d.Spec.Template.Spec.Containers {
		for _, arg := range c.Args {
			if v, ok := strings.CutPrefix(arg, prefix); ok && v != "" {
				return v
			}
		}
	}
	t.Fatalf("deployment %s has no %s argument", deployment, prefix)
	return ""
}

func dnsZoneObjectName(zone string) string {
	return strings.ReplaceAll(zone, ".", "-")
}

// dnsZoneObjectFor returns the name of the DNSZone object the API created for
// zone, read back from the cluster. Tests use it for zones named by the
// environment, so the API paths they call are built from what the cluster
// holds rather than from an environment value.
func dnsZoneObjectFor(t *testing.T, zone string) string {
	t.Helper()
	list, err := envInstance.Dyn.Resource(dnsZoneGVR).List(t.Context(), metav1.ListOptions{})
	if err != nil {
		t.Fatalf("list DNSZones: %v", err)
	}
	for _, item := range list.Items {
		if got, _, _ := unstructured.NestedString(item.Object, "spec", "zone"); strings.TrimSuffix(got, ".") == zone {
			return item.GetName()
		}
	}
	t.Fatalf("no DNSZone object for zone %s", zone)
	return ""
}

// dnsCreateZone posts a zone to the panel API and requires 201.
func dnsCreateZone(t *testing.T, admin *APIClient, body map[string]any) {
	t.Helper()
	resp, rb, err := admin.Post("/dns/zones", body)
	if err != nil {
		t.Fatalf("POST /dns/zones %v: %v", body["zone"], err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /dns/zones %v: status %d, body %s", body["zone"], resp.StatusCode, rb)
	}
	// US2 scenario 4: credentials are write-only. Name the key, never the value.
	if creds, ok := body["credentials"].(map[string]string); ok {
		for key, value := range creds {
			if value != "" && bytes.Contains(rb, []byte(value)) {
				t.Fatalf("POST /dns/zones %v: the response contains the value of credential %s", body["zone"], key)
			}
		}
	}
}

func dnsZoneStatus(t *testing.T, name string) (state, message string, serial int64, err error) {
	t.Helper()
	obj, err := envInstance.Dyn.Resource(dnsZoneGVR).Get(t.Context(), name, metav1.GetOptions{})
	if err != nil {
		return "", "", 0, err
	}
	state, _, _ = unstructured.NestedString(obj.Object, "status", "state")
	message, _, _ = unstructured.NestedString(obj.Object, "status", "message")
	raw, _, _ := unstructured.NestedFieldNoCopy(obj.Object, "status", "serial")
	switch s := raw.(type) {
	case int64:
		serial = s
	case float64:
		serial = int64(s)
	}
	return state, message, serial, nil
}

func waitDNSZoneState(t *testing.T, name, want string, timeout time.Duration) {
	t.Helper()
	envInstance.Eventually(t, timeout, func() (bool, string) {
		state, message, _, err := dnsZoneStatus(t, name)
		if err != nil {
			return false, fmt.Sprintf("get DNSZone %s: %v", name, err)
		}
		return state == want, fmt.Sprintf("DNSZone %s state=%q message=%q, want %s", name, state, message, want)
	})
}

func dnsZoneSerial(t *testing.T, name string) int64 {
	t.Helper()
	_, _, serial, err := dnsZoneStatus(t, name)
	if err != nil {
		t.Fatalf("get DNSZone %s: %v", name, err)
	}
	return serial
}

// applyDNSTemplate creates a busybox GameTemplate with one advertised TCP port
// "game" and the _minecraft._tcp SRV declaration (FR-020).
func applyDNSTemplate(t *testing.T, name string) {
	t.Helper()
	tmpl := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameTemplate",
		"metadata":   map[string]any{"name": name},
		"spec": map[string]any{
			"displayName": "E2E DNS (" + name + ")",
			"game":        "busybox",
			"version":     "1",
			"image":       "busybox:1.36",
			"command":     []any{"sh", "-c", "sleep 100000"},
			"ports": []any{
				map[string]any{"name": "game", "containerPort": int64(25565), "advertise": true, "protocol": "TCP"},
			},
			"srv": []any{
				map[string]any{"service": "minecraft", "protocol": "tcp", "port": "game"},
			},
		},
	}}
	if _, err := envInstance.Dyn.Resource(gameTemplateGVR).Create(t.Context(), tmpl, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create template %s: %v", name, err)
	}
	t.Cleanup(func() {
		_ = envInstance.Dyn.Resource(gameTemplateGVR).Delete(context.Background(), name, metav1.DeleteOptions{})
	})
}

// applyDNSGameServer creates the GameServer and deletes it when owner ends, so
// a server created in one subtest is still there for the next ones.
func applyDNSGameServer(t, owner *testing.T, name, tmpl string, networking map[string]any) {
	t.Helper()
	gs := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameServer",
		"metadata":   map[string]any{"name": name, "namespace": dnsGamesNS},
		"spec": map[string]any{
			"templateRef": map[string]any{"name": tmpl},
			"networking":  networking,
		},
	}}
	if _, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(dnsGamesNS).Create(t.Context(), gs, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create gameserver %s: %v", name, err)
	}
	owner.Cleanup(func() {
		_ = envInstance.Dyn.Resource(gameServerGVR).Namespace(dnsGamesNS).Delete(context.Background(), name, metav1.DeleteOptions{})
	})
}

// dnsMapping is spec.networking.dns with one public mapping of the port
// "game" (research R8). The mapping is the address source the operator uses
// first, so the records do not depend on what kind can expose.
func dnsMapping(addr string, port int64) map[string]any {
	return map[string]any{
		"publicMappings": []any{map[string]any{"port": "game", "address": addr, "publicPort": port}},
	}
}

// patchDNSGameServer merges networking into spec.networking.
func patchDNSGameServer(t *testing.T, name string, networking map[string]any) {
	t.Helper()
	patch, err := json.Marshal(map[string]any{"spec": map[string]any{"networking": networking}})
	if err != nil {
		t.Fatalf("encode patch: %v", err)
	}
	if _, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(dnsGamesNS).
		Patch(t.Context(), name, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
		t.Fatalf("patch gameserver %s with %s: %v", name, patch, err)
	}
}

// deleteDNSGameServer deletes a server and waits until it is gone, which
// includes the hub's withdraw finalizer on its DNSRecordSet.
func deleteDNSGameServer(t *testing.T, name string, timeout time.Duration) {
	t.Helper()
	res := envInstance.Dyn.Resource(gameServerGVR).Namespace(dnsGamesNS)
	if err := res.Delete(t.Context(), name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		t.Fatalf("delete gameserver %s: %v", name, err)
	}
	envInstance.Eventually(t, timeout, func() (bool, string) {
		_, err := res.Get(t.Context(), name, metav1.GetOptions{})
		_, rsErr := envInstance.Dyn.Resource(dnsRecordSetGVR).Namespace(dnsGamesNS).Get(t.Context(), name, metav1.GetOptions{})
		return apierrors.IsNotFound(err) && apierrors.IsNotFound(rsErr),
			fmt.Sprintf("gameserver %s err=%v, DNSRecordSet err=%v, want both gone", name, err, rsErr)
	})
}

func requireExternalDNSHint(t *testing.T, gs, host string) {
	t.Helper()
	envInstance.Eventually(t, time.Minute, func() (bool, string) {
		svc, err := envInstance.K8s.CoreV1().Services(dnsGamesNS).Get(t.Context(), gs, metav1.GetOptions{})
		if err != nil {
			return false, fmt.Sprintf("get Service %s: %v", gs, err)
		}
		got := svc.Annotations[dnsHintAnnotation]
		return got == host, fmt.Sprintf("Service %s %s=%q, want %q", gs, dnsHintAnnotation, got, host)
	})
}

// dnsRecordStatus is one entry of GameServer status.dns.records.
type dnsRecordStatus struct {
	Name          string   `json:"name"`
	Type          string   `json:"type"`
	State         string   `json:"state"`
	Reason        string   `json:"reason"`
	AppliedValues []string `json:"appliedValues"`
}

// gsDNSRecords returns status.dns.records of a server by record type, and status.dns.reason.
func gsDNSRecords(t *testing.T, name string) (map[string]dnsRecordStatus, string, error) {
	t.Helper()
	obj, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(dnsGamesNS).Get(t.Context(), name, metav1.GetOptions{})
	if err != nil {
		return nil, "", err
	}
	reason, _, _ := unstructured.NestedString(obj.Object, "status", "dns", "reason")
	raw, _, _ := unstructured.NestedSlice(obj.Object, "status", "dns", "records")
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, reason, fmt.Errorf("encode status.dns.records: %w", err)
	}
	var list []dnsRecordStatus
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, reason, fmt.Errorf("decode status.dns.records: %w", err)
	}
	out := make(map[string]dnsRecordStatus, len(list))
	for _, r := range list {
		out[r.Type] = r
	}
	return out, reason, nil
}

func waitGSDNSRecord(t *testing.T, gs, recType string, timeout time.Duration, ok func(dnsRecordStatus) (bool, string)) {
	t.Helper()
	envInstance.Eventually(t, timeout, func() (bool, string) {
		records, reason, err := gsDNSRecords(t, gs)
		if err != nil {
			return false, fmt.Sprintf("get gameserver %s: %v", gs, err)
		}
		r, found := records[recType]
		if !found {
			return false, fmt.Sprintf("gameserver %s has no %s record in status.dns (reason %q)", gs, recType, reason)
		}
		return ok(r)
	})
}

// publishedWith matches a Published record whose applied values are exactly values.
func publishedWith(values ...string) func(dnsRecordStatus) (bool, string) {
	return func(r dnsRecordStatus) (bool, string) {
		return r.State == "Published" && slices.Equal(r.AppliedValues, values),
			fmt.Sprintf("%s %s state=%q reason=%q applied=%v, want Published %v", r.Type, r.Name, r.State, r.Reason, r.AppliedValues, values)
	}
}

// digIn runs dig in one of the fixture's client pods. The error is that of
// kubectl exec (dig exits non-zero on a timeout or a failed transfer).
func digIn(t *testing.T, pod string, args ...string) (string, error) {
	t.Helper()
	all := append([]string{"-n", dnsFixtureNS, "exec", pod, "--", "dig"}, args...)
	return envInstance.Kubectl(t.Context(), all...)
}

// answerLines returns the non-comment, non-blank lines of dig output, sorted.
func answerLines(out string) []string {
	var lines []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, ";") {
			continue
		}
		lines = append(lines, line)
	}
	slices.Sort(lines)
	return lines
}

func (fx dnsFixture) tsigArg() string {
	return "hmac-sha256:" + dnsXfrKey + ":" + fx.xfrSecret
}

// bindAnswer is the answer data of the BIND server for name and type, sorted,
// as dig +short prints it. Only a NOERROR or NXDOMAIN response is an answer: a
// SERVFAIL or REFUSED response is an error, so a server that does not serve
// the zone never passes for an absent record.
func (fx dnsFixture) bindAnswer(t *testing.T, qtype, name string) ([]string, error) {
	t.Helper()
	out, err := digIn(t, dnsProbePod, "+noall", "+comments", "+answer", "+tcp", "+time=3", "+tries=2", "@"+fx.bindIP, name, qtype)
	if err != nil {
		return nil, fmt.Errorf("dig %s %s: %w: %s", qtype, name, err, out)
	}
	if status := digStatus(out); status != "NOERROR" && status != "NXDOMAIN" {
		return nil, fmt.Errorf("dig %s %s: status %q, want NOERROR or NXDOMAIN:\n%s", qtype, name, status, out)
	}
	var data []string
	for _, line := range answerLines(out) {
		// "name ttl class type data...": keep the data, as +short does.
		if fields := strings.Fields(line); len(fields) >= 5 {
			data = append(data, strings.Join(fields[4:], " "))
		}
	}
	slices.Sort(data)
	return data, nil
}

// digStatus is the response status in dig's header comment, such as NOERROR.
func digStatus(out string) string {
	_, rest, ok := strings.Cut(out, "status: ")
	if !ok {
		return ""
	}
	status, _, _ := strings.Cut(rest, ",")
	return strings.TrimSpace(status)
}

// waitBindAnswer waits until BIND answers exactly want (no answer when want is empty).
func (fx dnsFixture) waitBindAnswer(t *testing.T, qtype, name string, timeout time.Duration, want ...string) {
	t.Helper()
	slices.Sort(want)
	envInstance.Eventually(t, timeout, func() (bool, string) {
		got, err := fx.bindAnswer(t, qtype, name)
		if err != nil {
			return false, err.Error()
		}
		return slices.Equal(got, want), fmt.Sprintf("BIND %s %s = %q, want %q", qtype, name, got, want)
	})
}

// requireBindAnswer checks BIND answers exactly want now.
func (fx dnsFixture) requireBindAnswer(t *testing.T, qtype, name string, want ...string) {
	t.Helper()
	slices.Sort(want)
	got, err := fx.bindAnswer(t, qtype, name)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("BIND %s %s = %q, want %q", qtype, name, got, want)
	}
}

// waitBindContains waits until one answer line contains part.
func (fx dnsFixture) waitBindContains(t *testing.T, qtype, name string, timeout time.Duration, part string) {
	t.Helper()
	envInstance.Eventually(t, timeout, func() (bool, string) {
		got, err := fx.bindAnswer(t, qtype, name)
		if err != nil {
			return false, err.Error()
		}
		for _, line := range got {
			// dig prints ";" inside a TXT string as "\;".
			if strings.Contains(strings.ReplaceAll(line, `\;`, ";"), part) {
				return true, ""
			}
		}
		return false, fmt.Sprintf("BIND %s %s = %q, want a value containing %q", qtype, name, got, part)
	})
}

// bindSerial is the serial of hosted.lan at the BIND secondary.
func (fx dnsFixture) bindSerial(t *testing.T) (int64, bool) {
	t.Helper()
	got, err := fx.bindAnswer(t, "SOA", dnsHostedZone)
	if err != nil {
		return 0, false
	}
	return soaSerial(got)
}

// zoneManagerSerial asks the zone manager itself for the SOA of hosted.lan,
// signed with gp-xfr from the allowed probe address.
func (fx dnsFixture) zoneManagerSerial(t *testing.T) (int64, bool) {
	t.Helper()
	out, err := digIn(t, dnsProbePod, "+short", "+tcp", "+time=3", "+tries=1", "-y", fx.tsigArg(),
		"@"+fx.zoneManagerIP, dnsHostedZone, "SOA")
	if err != nil {
		return 0, false
	}
	return soaSerial(answerLines(out))
}

// soaSerial reads the serial of a dig +short SOA answer
// ("mname rname serial refresh retry expire minimum").
func soaSerial(lines []string) (int64, bool) {
	if len(lines) != 1 {
		return 0, false
	}
	fields := strings.Fields(lines[0])
	if len(fields) < 7 {
		return 0, false
	}
	serial, err := strconv.ParseInt(fields[2], 10, 64)
	return serial, err == nil
}

// dnsResolverVia returns a resolver that sends every query over TCP to addr,
// such as a kubectl port-forward to the BIND Service.
func dnsResolverVia(addr string) *net.Resolver {
	return &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", addr)
		},
	}
}
