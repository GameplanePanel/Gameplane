//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// featureNetworkDNSServer creates a server under a connected zone and waits,
// at cleanup, until its records are withdrawn.
func featureNetworkDNSServer(t *testing.T, tmpl, zone string, networking map[string]any) (name, host string) {
	t.Helper()
	name = featureNetworkName("dns")
	host = name + "." + zone
	networking["hostname"] = host
	applyDNSGameServer(t, t, name, tmpl, networking)
	return name, host
}

// featureNetworkExternalIP keeps an ExternalIP on the node: kind's kubelet
// rewrites the addresses, so it is put back until the test ends.
func featureNetworkExternalIP(t *testing.T, ip string) {
	t.Helper()
	nodes, err := envInstance.K8s.CoreV1().Nodes().List(t.Context(), metav1.ListOptions{})
	if err != nil || len(nodes.Items) == 0 {
		t.Fatalf("list nodes: %v", err)
	}
	patch := []byte(`{"status":{"addresses":[{"type":"ExternalIP","address":"` + ip + `"}]}}`)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(300 * time.Millisecond)
		defer tick.Stop()
		for {
			for _, node := range nodes.Items {
				if _, err := envInstance.K8s.CoreV1().Nodes().Patch(ctx, node.Name, types.StrategicMergePatchType,
					patch, metav1.PatchOptions{}, "status"); err != nil && ctx.Err() == nil {
					t.Logf("patch node %s: %v", node.Name, err)
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
}

// featureNetworkRecords sends one request to a zone's records or import route.
// body is JSON unless it is a string, which goes as the zone file it is.
func featureNetworkRecords(t *testing.T, admin *APIClient, method, path string, body any, want int) []byte {
	t.Helper()
	path = "/dns/zones/" + dnsZoneObjectName(dnsHostedZone) + path
	var payload string
	contentType := "application/json"
	switch v := body.(type) {
	case nil:
	case string:
		payload, contentType = v, "text/dns"
	default:
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		payload = string(data)
	}
	send := func() (int, []byte) {
		// Cleanups call this too, after the test context has ended.
		req, err := http.NewRequestWithContext(context.WithoutCancel(t.Context()), method, admin.BaseURL+path, strings.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", contentType)
		req.Header.Set("X-Gameplane-CSRF", admin.CSRF)
		resp, err := admin.HTTP.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer func() { _ = resp.Body.Close() }()
		out, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("%s %s: read: %v", method, path, err)
		}
		return resp.StatusCode, out
	}
	status, out := send()
	// The DNS hub writes the zone's status between two edits; the API then
	// asks to try again.
	for range 5 {
		if status != http.StatusConflict || !strings.Contains(string(out), "conflict, retry") {
			break
		}
		time.Sleep(time.Second)
		status, out = send()
	}
	if status != want {
		t.Fatalf("%s %s: status %d, want %d: %s", method, path, status, want, out)
	}
	return out
}

// featureNetworkRecordID creates an admin record and returns its id.
func featureNetworkRecordID(t *testing.T, admin *APIClient, name, typ, value string) string {
	t.Helper()
	body := featureNetworkRecords(t, admin, http.MethodPost, "/records",
		map[string]any{"name": name, "type": typ, "ttl": 60, "values": []string{value}}, http.StatusCreated)
	var row struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &row); err != nil || row.ID == "" {
		t.Fatalf("record row %s: %v", body, err)
	}
	return row.ID
}

// Not parallel: it enables the DNS layer with helm and patches the node.
func TestFeatureNetwork_DNS(t *testing.T) {
	fx := ensureDNSFixture(t)
	admin := featureAdmin(t)
	tmpl := featureNetworkName("dns-tmpl")
	applyDNSTemplate(t, tmpl)

	t.Run("an_IPv6_address_publishes_an_AAAA_record_only", func(t *testing.T) {
		const addr = "2001:db8::7"
		name, host := featureNetworkDNSServer(t, tmpl, dnsRFCZone, map[string]any{"dns": dnsMapping(addr, 40100)})
		waitGSDNSRecord(t, name, "AAAA", 3*time.Minute, publishedWith(addr))
		fx.waitBindAnswer(t, "AAAA", host, 2*time.Minute, addr)
		fx.requireBindAnswer(t, "A", host)
	})

	t.Run("a_dual-stack_load_balancer_address_publishes_A_and_AAAA", func(t *testing.T) {
		const v4, v6 = "192.0.2.61", "2001:db8::61"
		name, host := featureNetworkDNSServer(t, tmpl, dnsRFCZone, map[string]any{
			"expose": "LoadBalancer", "loadBalancerClass": "e2e.gameplane.local/nobody",
		})
		// Stand in for the address manager, which would write this status.
		featureNetworkService(t, name)
		if _, err := envInstance.K8s.CoreV1().Services(dnsGamesNS).Patch(t.Context(), name, types.MergePatchType,
			[]byte(`{"status":{"loadBalancer":{"ingress":[{"ip":"`+v4+`"},{"ip":"`+v6+`"}]}}}`),
			metav1.PatchOptions{}, "status"); err != nil {
			t.Fatalf("give the Service its addresses: %v", err)
		}
		waitGSDNSRecord(t, name, "A", 3*time.Minute, publishedWith(v4))
		waitGSDNSRecord(t, name, "AAAA", time.Minute, publishedWith(v6))
		fx.waitBindAnswer(t, "A", host, 2*time.Minute, v4)
		fx.waitBindAnswer(t, "AAAA", host, 2*time.Minute, v6)
	})

	t.Run("a_NodePort_server_publishes_only_a_real_node_ExternalIP", func(t *testing.T) {
		const external = "192.0.2.77"
		name, host := featureNetworkDNSServer(t, tmpl, dnsRFCZone, map[string]any{"expose": "NodePort"})
		envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
			records, reason, err := gsDNSRecords(t, name)
			if err != nil {
				return false, err.Error()
			}
			return len(records) == 0 && strings.Contains(reason, "node address unknown"),
				fmt.Sprintf("records=%v reason=%q", records, reason)
		})
		fx.requireBindAnswer(t, "A", host)

		svc := featureNetworkService(t, name)
		if len(svc.Spec.Ports) != 1 || svc.Spec.Ports[0].NodePort == 0 {
			t.Fatalf("Service ports = %+v", svc.Spec.Ports)
		}
		port := strconv.Itoa(int(svc.Spec.Ports[0].NodePort))
		featureNetworkExternalIP(t, external)
		srv := "0 0 " + port + " " + host + "."
		fx.waitBindAnswer(t, "A", host, 4*time.Minute, external)
		fx.waitBindAnswer(t, "SRV", "_minecraft._tcp."+host, 2*time.Minute, srv)
	})

	t.Run("a_tunnel_address_and_its_public_port_are_published", func(t *testing.T) {
		const relay = "192.0.2.50"
		name, host := featureNetworkDNSServer(t, tmpl, dnsRFCZone, map[string]any{"tunnel": map[string]any{
			"enabled": true, "provider": "frp",
			"credentialsSecretRef": map[string]any{"name": "e2e-fn-no-such-token"},
			"frp": map[string]any{
				"serverAddr":  relay,
				"remotePorts": []any{map[string]any{"name": "game", "remotePort": int64(40200)}},
			},
		}})
		waitGSDNSRecord(t, name, "A", 3*time.Minute, publishedWith(relay))
		waitGSDNSRecord(t, name, "SRV", time.Minute, publishedWith("0 0 40200 "+host+"."))
		fx.waitBindAnswer(t, "A", host, 2*time.Minute, relay)
		fx.waitBindAnswer(t, "SRV", "_minecraft._tcp."+host, 2*time.Minute, "0 0 40200 "+host+".")
	})

	t.Run("a_hostname_goes_to_the_zone_with_the_longest_suffix", func(t *testing.T) {
		const sub, addr = "sub." + dnsRFCZone, "192.0.2.88"
		dnsCreateZone(t, admin, map[string]any{"zone": sub, "kind": "Hosted", "hosted": map[string]any{
			"soa": map[string]any{
				"mname": "ns1.test.lan", "rname": "hostmaster.test.lan",
				"refresh": 3600, "retry": 60, "expire": 1209600, "minimum": 60,
			},
			"nameservers": []string{"ns1.test.lan"},
			"secondaries": []map[string]string{{"address": fx.probeIP + "/32", "tsigSecretRef": dnsXfrSecretName}},
		}})
		t.Cleanup(func() {
			if status, body, err := featureStatus(admin, http.MethodDelete, "/dns/zones/"+dnsZoneObjectName(sub), nil); err != nil || status != http.StatusNoContent {
				t.Errorf("delete zone %s: %d %v %s", sub, status, err, body)
			}
		})
		waitDNSZoneState(t, dnsZoneObjectName(sub), "Connected", 3*time.Minute)
		// Cleanups run last first: the server goes before its zone.
		_, host := featureNetworkDNSServer(t, tmpl, sub, map[string]any{"dns": dnsMapping(addr, 40300)})
		envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
			out, err := digIn(t, dnsProbePod, "+time=5", "+tries=1", "-y", fx.tsigArg(), "@"+fx.zoneManagerIP, sub, "AXFR")
			return err == nil && strings.Contains(out, host+".") && strings.Contains(out, addr), out
		})
		// The shorter zone, on BIND, must not have been written.
		fx.requireBindAnswer(t, "A", host)
	})

	t.Run("only_the_provider_manager_can_read_its_credentials", func(t *testing.T) {
		secrets, err := envInstance.K8s.CoreV1().Secrets("").List(t.Context(), metav1.ListOptions{LabelSelector: dnsCredLabel + "=rfc2136"})
		if err != nil || len(secrets.Items) == 0 {
			t.Fatalf("no labelled rfc2136 credential Secret: %v", err)
		}
		canGet := func(secret corev1.Secret, account string) bool {
			review, err := envInstance.K8s.AuthorizationV1().SubjectAccessReviews().Create(t.Context(), &authorizationv1.SubjectAccessReview{
				Spec: authorizationv1.SubjectAccessReviewSpec{
					User: "system:serviceaccount:" + account,
					ResourceAttributes: &authorizationv1.ResourceAttributes{
						Namespace: secret.Namespace, Name: secret.Name, Verb: "get", Resource: "secrets",
					},
				},
			}, metav1.CreateOptions{})
			if err != nil {
				t.Fatalf("access review for %s: %v", account, err)
			}
			return review.Status.Allowed
		}
		for _, secret := range secrets.Items {
			if !canGet(secret, dnsSystemNS+":"+dnsRFCDeploy) {
				t.Errorf("the rfc2136 manager cannot read %s/%s", secret.Namespace, secret.Name)
			}
			for _, account := range []string{dnsSystemNS + ":" + dnsZoneDeploy, dnsSystemNS + ":" + dnsHubDeploy, dnsGamesNS + ":default"} {
				if canGet(secret, account) {
					t.Errorf("%s can read %s/%s", account, secret.Namespace, secret.Name)
				}
			}
		}
	})

	axfr := func(t *testing.T, key ...string) string {
		t.Helper()
		args := append([]string{"+time=5", "+tries=1"}, key...)
		out, _ := digIn(t, dnsProbePod, append(args, "@"+fx.zoneManagerIP, dnsHostedZone, "AXFR")...)
		return out
	}

	t.Run("a_transfer_from_an_allowed_address_still_needs_the_TSIG_key", func(t *testing.T) {
		if out := axfr(t, "-y", fx.tsigArg()); !strings.Contains(out, "XFR size") {
			t.Fatalf("signed AXFR failed:\n%s", out)
		}
		wrong := "hmac-sha256:" + dnsXfrKey + ":" + randomTSIGSecret(t)
		for what, out := range map[string]string{"unsigned": axfr(t), "wrongly signed": axfr(t, "-y", wrong)} {
			if !strings.Contains(out, "Transfer failed") || strings.Contains(out, "XFR size") {
				t.Errorf("%s AXFR was not refused:\n%s", what, out)
			}
		}
	})

	if !t.Run("admin_records_are_added_edited_and_deleted", func(t *testing.T) {
		txt, mx, cname := "txt."+dnsHostedZone, "mx."+dnsHostedZone, "alias."+dnsHostedZone
		txtID := featureNetworkRecordID(t, admin, txt, "TXT", "first")
		mxID := featureNetworkRecordID(t, admin, mx, "MX", "10 mail."+dnsHostedZone)
		cnameID := featureNetworkRecordID(t, admin, cname, "CNAME", mx)
		fx.waitBindAnswer(t, "TXT", txt, 2*time.Minute, `"first"`)
		fx.waitBindAnswer(t, "MX", mx, 2*time.Minute, "10 mail."+dnsHostedZone+".")
		fx.waitBindAnswer(t, "CNAME", cname, 2*time.Minute, mx+".")

		featureNetworkRecords(t, admin, http.MethodPut, "/records/"+txtID, map[string]any{"values": []string{"second"}}, http.StatusOK)
		fx.waitBindAnswer(t, "TXT", txt, 2*time.Minute, `"second"`)

		for _, id := range []string{txtID, mxID, cnameID} {
			featureNetworkRecords(t, admin, http.MethodDelete, "/records/"+id, nil, http.StatusNoContent)
		}
		fx.waitBindAnswer(t, "TXT", txt, 2*time.Minute)
		fx.waitBindAnswer(t, "MX", mx, 2*time.Minute)
		fx.waitBindAnswer(t, "CNAME", cname, 2*time.Minute)
	}) {
		return
	}

	if !t.Run("IXFR_sends_only_the_change", func(t *testing.T) {
		old, added := "ixfr-old."+dnsHostedZone, "ixfr-new."+dnsHostedZone
		var ids []string
		t.Cleanup(func() {
			for _, id := range ids {
				featureNetworkRecords(t, admin, http.MethodDelete, "/records/"+id, nil, http.StatusNoContent)
			}
		})
		ids = append(ids, featureNetworkRecordID(t, admin, old, "TXT", "unchanged"))
		fx.waitBindAnswer(t, "TXT", old, 2*time.Minute, `"unchanged"`)
		before, ok := fx.zoneManagerSerial(t)
		if !ok {
			t.Fatal("no serial from the zone manager")
		}
		ids = append(ids, featureNetworkRecordID(t, admin, added, "TXT", "added"))
		fx.waitBindAnswer(t, "TXT", added, 2*time.Minute, `"added"`)
		out, err := digIn(t, dnsProbePod, "+tcp", "+time=5", "+tries=1", "-y", fx.tsigArg(), "@"+fx.zoneManagerIP,
			dnsHostedZone, "IXFR="+strconv.FormatInt(before, 10))
		if err != nil {
			t.Fatalf("IXFR: %v\n%s", err, out)
		}
		var serials []int64
		for _, line := range answerLines(out) {
			fields := strings.Fields(line)
			if len(fields) >= 11 && fields[3] == "SOA" {
				serial, err := strconv.ParseInt(fields[6], 10, 64)
				if err != nil {
					t.Fatalf("SOA line %q: %v", line, err)
				}
				serials = append(serials, serial)
			}
		}
		if !slices.Contains(serials, before) || !strings.Contains(out, added+".") {
			t.Fatalf("IXFR from %d: SOA serials %v, want the old one and %s:\n%s", before, serials, added, out)
		}
		if strings.Contains(out, old+".") {
			t.Fatalf("IXFR repeated an unchanged record, so it was a full transfer:\n%s", out)
		}
	}) {
		return
	}

	t.Run("a_zone_file_is_imported_once", func(t *testing.T) {
		txt, mx := "imported."+dnsHostedZone, "post."+dnsHostedZone
		file := "$TTL 300\n" + txt + ". IN TXT \"from-file\"\npost IN MX 5 mail\n"
		body := featureNetworkRecords(t, admin, http.MethodPost, "/import", file, http.StatusOK)
		var result struct {
			Parsed   int   `json:"parsed"`
			Rejected []any `json:"rejected"`
		}
		if err := json.Unmarshal(body, &result); err != nil || result.Parsed != 2 || len(result.Rejected) != 0 {
			t.Fatalf("import result %s: %v", body, err)
		}
		fx.waitBindAnswer(t, "TXT", txt, 2*time.Minute, `"from-file"`)
		fx.waitBindAnswer(t, "MX", mx, 2*time.Minute, "5 mail."+dnsHostedZone+".")

		again := "second." + dnsHostedZone
		featureNetworkRecords(t, admin, http.MethodPost, "/import", again+". IN TXT \"again\"\n", http.StatusConflict)
		fx.requireBindAnswer(t, "TXT", again)
	})
}
