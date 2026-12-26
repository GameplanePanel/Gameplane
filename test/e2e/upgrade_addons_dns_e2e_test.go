//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// legacyDNSTemplate renders the DNS objects as the main chart did before the
// split: the add-on's own render on this cluster, to be put into a copy of the
// main chart. The objects have the same names in both.
func legacyDNSTemplate(t *testing.T, clusterID string) string {
	t.Helper()
	chart := addonChartDir(dnsRelease)
	if out, err := addonHelm(t.Context(), "dependency", "build", chart); err != nil {
		t.Fatalf("helm dependency build %s: %v\n%s", chart, err, out)
	}
	out, err := addonHelm(t.Context(), "template", dnsRelease, chart, "--namespace", dnsSystemNS,
		"--dry-run=server", "--set", dnsLayerValues(clusterID))
	if err != nil {
		t.Fatalf("render the DNS objects: %v\n%s", err, out)
	}
	_, manifest, ok := strings.Cut(out, "---\n")
	if !ok || strings.Contains(manifest, "{{") {
		t.Fatalf("the DNS render cannot be used as a template:\n%s", out)
	}
	return manifest
}

// dnsKept describes everything the move must keep, one line per object:
// identity, certificates, credentials, the secondaries' Service address, the
// Secret namespaces, zones and record sets. Equal lines mean the same object
// (UID) with the same content.
func dnsKept(t *testing.T, fx dnsFixture) []string {
	t.Helper()
	ctx := t.Context()
	var kept []string
	add := func(kind, name, uid string, content any) {
		data, err := json.Marshal(content)
		if err != nil {
			t.Fatalf("encode %s %s: %v", kind, name, err)
		}
		kept = append(kept, fmt.Sprintf("%s %s uid=%s %s", kind, name, uid, data))
	}

	identity, err := envInstance.K8s.CoreV1().ConfigMaps(dnsSystemNS).Get(ctx, "gameplane-dns-identity", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get the DNS identity: %v", err)
	}
	add("identity", identity.Name, string(identity.UID), identity.Data)
	for _, name := range []string{"gameplane-dns-ca", "gameplane-dns-hub-tls", "gameplane-dns-rfc2136-tls", "gameplane-dns-zone-tls"} {
		s, err := envInstance.K8s.CoreV1().Secrets(dnsSystemNS).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			t.Fatalf("get Secret %s: %v", name, err)
		}
		add("certificate", name, string(s.UID), s.Data)
	}
	svc, err := envInstance.K8s.CoreV1().Services(dnsSystemNS).Get(ctx, dnsZoneService, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get Service %s: %v", dnsZoneService, err)
	}
	add("service", svc.Name, string(svc.UID), []any{svc.Spec.ClusterIP, svc.Spec.Type, svc.Spec.Ports})
	for _, name := range []string{fx.credNS, fx.credNS + "-rfc2136"} {
		ns, err := envInstance.K8s.CoreV1().Namespaces().Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			t.Fatalf("get namespace %s: %v", name, err)
		}
		add("namespace", name, string(ns.UID), ns.Status.Phase)
		secrets, err := envInstance.K8s.CoreV1().Secrets(name).List(ctx, metav1.ListOptions{})
		if err != nil {
			t.Fatalf("list the credentials in %s: %v", name, err)
		}
		if len(secrets.Items) == 0 {
			t.Fatalf("namespace %s holds no credentials", name)
		}
		for _, s := range secrets.Items {
			add("credentials", name+"/"+s.Name, string(s.UID), s.Data)
		}
	}
	for _, gvr := range []schema.GroupVersionResource{dnsZoneGVR, dnsRecordSetGVR} {
		list, err := envInstance.Dyn.Resource(gvr).List(ctx, metav1.ListOptions{})
		if err != nil {
			t.Fatalf("list %s: %v", gvr.Resource, err)
		}
		for _, item := range list.Items {
			if item.GetDeletionTimestamp() != nil {
				t.Fatalf("%s %s is being deleted", gvr.Resource, item.GetName())
			}
			add(gvr.Resource, item.GetNamespace()+"/"+item.GetName(), string(item.GetUID()), item.Object["spec"])
		}
	}
	slices.Sort(kept)
	return kept
}

// requireDNSKept compares two dnsKept results without printing Secret data.
func requireDNSKept(t *testing.T, when string, got, want []string) {
	t.Helper()
	if slices.Equal(got, want) {
		return
	}
	names := func(lines, other []string) []string {
		var out []string
		for _, line := range lines {
			if !slices.Contains(other, line) {
				fields := strings.Fields(line)
				out = append(out, strings.Join(fields[:3], " "))
			}
		}
		return out
	}
	t.Fatalf("DNS objects changed %s: before %v, now %v", when, names(want, got), names(got, want))
}

// providerRecords is every record of test.lan at the BIND primary, which plays
// the DNS provider. The SOA and the manager's own write check are left out.
func (fx dnsFixture) providerRecords(t *testing.T) []string {
	t.Helper()
	out, err := digIn(t, dnsProbePod, "+time=5", "+tries=2", "-y", "hmac-sha256:"+dnsUpdateKey+":"+fx.updateSecret,
		"@"+fx.bindIP, dnsRFCZone, "AXFR")
	if err != nil || strings.Contains(out, "Transfer failed") {
		t.Fatalf("transfer %s from the provider: %v\n%s", dnsRFCZone, err, out)
	}
	var records []string
	for _, line := range answerLines(out) {
		fields := strings.Fields(line)
		if len(fields) < 5 || fields[3] == "SOA" || fields[3] == "TSIG" || strings.HasPrefix(fields[0], "_gameplane-check") {
			continue
		}
		records = append(records, strings.Join(fields, " "))
	}
	slices.Sort(records)
	return records
}

// TestDNS_UpgradeSplit moves DNS from the main chart to its add-on (spec 058,
// SC-003). The bucket's release first renders the DNS objects itself, as it did
// before the split, and publishes a server's records at the BIND provider.
//
//   - the upgrade is refused while the old setting is on;
//   - without it, the upgrade removes the hub and the managers, keeps
//     everything they stored, and no published record changes;
//   - the add-on takes the same objects over and goes on publishing: a changed
//     port replaces one record, and nothing is duplicated or lost.
//
// It is not parallel, so it runs before the other tests of the bucket, which
// then use the add-on it leaves. The shared fixture makes the admin login.
func TestDNS_UpgradeSplit(t *testing.T) {
	dnsHelm := newSplitPanel(t, dnsSystemNS, "gameplane")
	var clusterID string
	layer := ensureDNSLayerWith(t, func(id string) {
		clusterID = id
		legacy := dnsHelm.legacyChart(legacyDNSTemplate(t, id))
		if out, err := dnsHelm.helm("upgrade", dnsHelm.release, legacy, "--reuse-values", "--wait", "--timeout", "6m"); err != nil {
			t.Fatalf("give the main release its DNS objects: %v\n%s", err, out)
		}
	})
	if clusterID == "" {
		t.Fatal("the DNS add-on was installed before this test, which must start from a release without it")
	}
	fx := ensureDNSFixture(t)

	suffix := time.Now().UnixNano() % 1_000_000_000
	tmpl := fmt.Sprintf("e2e-dns-split-tmpl-%d", suffix)
	gs := fmt.Sprintf("e2e-dns-split-gs-%d", suffix)
	host := gs + "." + dnsRFCZone
	srvName := "_minecraft._tcp." + host
	const addr = "203.0.113.20"
	applyDNSTemplate(t, tmpl)
	applyDNSGameServer(t, t, gs, tmpl, map[string]any{"hostname": host, "dns": dnsMapping(addr, 40100)})
	// Up to two minutes for the operator to notice DNS, then the publication.
	waitGSDNSRecord(t, gs, "A", 5*time.Minute, publishedWith(addr))
	waitGSDNSRecord(t, gs, "SRV", 3*time.Minute, publishedWith("0 0 40100 "+host+"."))
	fx.waitBindAnswer(t, "SRV", srvName, 2*time.Minute, "0 0 40100 "+host+".")

	hosted := dnsZoneObjectName(dnsHostedZone)
	kept := dnsKept(t, fx)
	records := fx.providerRecords(t)
	serial := dnsZoneSerial(t, hosted)
	revision := dnsHelm.revision()

	out, err := dnsHelm.helm("upgrade", dnsHelm.release, dnsHelm.chart, "--reuse-values", "--set", "dns.enabled=true")
	if err == nil {
		t.Fatalf("the upgrade with the old setting on succeeded\n%s", out)
	}
	for _, want := range []string{"dns.enabled=true", "helm install gameplane-dns oci://ghcr.io/gameplanepanel/charts/gameplane-dns"} {
		if !strings.Contains(out, want) {
			t.Fatalf("refusal lacks %q:\n%s", want, out)
		}
	}
	if got := dnsHelm.revision(); got != revision {
		t.Fatalf("release history = %s after the refusal, want %s", got, revision)
	}
	requireDNSKept(t, "in a refused upgrade", dnsKept(t, fx), kept)

	if out, err := dnsHelm.helm("upgrade", dnsHelm.release, dnsHelm.chart, "--reuse-values", "--wait", "--timeout", "6m"); err != nil {
		t.Fatalf("upgrade to the chart after the split: %v\n%s", err, out)
	}
	if !dnsHelm.handsOver() {
		t.Fatal("the upgrade had no hand-over step, want one for the DNS data")
	}
	for _, name := range []string{dnsHubDeploy, dnsRFCDeploy, dnsZoneDeploy} {
		envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
			_, err := envInstance.K8s.AppsV1().Deployments(dnsSystemNS).Get(t.Context(), name, metav1.GetOptions{})
			return apierrors.IsNotFound(err), fmt.Sprintf("get Deployment %s: %v, want it gone", name, err)
		})
	}
	requireDNSKept(t, "in the upgrade", dnsKept(t, fx), kept)
	if got := fx.providerRecords(t); !slices.Equal(got, records) {
		t.Fatalf("records at the provider = %q after the upgrade, want %q", got, records)
	}

	upgradeDNSAddon(t, dnsLayerValues(layer.clusterID))
	for _, name := range []string{dnsHubDeploy, dnsRFCDeploy, dnsZoneDeploy} {
		dnsRollout(t, name)
	}
	requireDNSKept(t, "in the add-on install", dnsKept(t, fx), kept)
	svc, err := envInstance.K8s.CoreV1().Services(dnsSystemNS).Get(t.Context(), dnsZoneService, metav1.GetOptions{})
	if err != nil || svc.Annotations["meta.helm.sh/release-name"] != dnsRelease || svc.Spec.Type != corev1.ServiceTypeNodePort {
		t.Fatalf("Service %s after the add-on install: err %v, want it a NodePort owned by %s", dnsZoneService, err, dnsRelease)
	}
	// The move replaces the hub as well as the zone manager. A new hub sends the
	// zone under a higher serial, so the secondaries keep following it; a lower
	// one would make them ignore the zone.
	envInstance.Eventually(t, 4*time.Minute, func() (bool, string) {
		got, ok := fx.zoneManagerSerial(t)
		status := dnsZoneSerial(t, hosted)
		return ok && got >= serial && got == status,
			fmt.Sprintf("hosted zone serial %d (answered=%v) from the add-on, want at least %d and the zone status's %d", got, ok, serial, status)
	})

	// The add-on does real work on the kept objects: only the port changes.
	patchDNSGameServer(t, gs, map[string]any{"dns": dnsMapping(addr, 40101)})
	fx.waitBindAnswer(t, "SRV", srvName, 5*time.Minute, "0 0 40101 "+host+".")
	waitGSDNSRecord(t, gs, "SRV", 2*time.Minute, publishedWith("0 0 40101 "+host+"."))
	want := make([]string, 0, len(records))
	for _, r := range records {
		want = append(want, strings.Replace(r, " SRV 0 0 40100 ", " SRV 0 0 40101 ", 1))
	}
	slices.Sort(want)
	if got := fx.providerRecords(t); !slices.Equal(got, want) {
		t.Fatalf("records at the provider = %q after a change through the add-on, want %q", got, want)
	}
}
