package controller

import (
	"reflect"
	"testing"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// An address typed by hand in publicMappings reaches the record set in its
// canonical spelling, as the record type that spelling has.
func TestDesiredDNSRecordsCanonicalAddress(t *testing.T) {
	cases := []struct {
		name, address string
		want          gameplanev1alpha1.DNSRecord
	}{
		{"IPv4 written as IPv6", "::ffff:203.0.113.50", dnsTestARecord("203.0.113.50")},
		{"IPv6 with leading zeros", "2001:0DB8:0:0::0005", dnsTestAAAARecord("2001:db8::5")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gs := dnsTestServer("LoadBalancer")
			gs.Spec.Networking.DNS = &gameplanev1alpha1.GameServerDNS{
				PublicMappings: []gameplanev1alpha1.DNSPublicMapping{{Port: "game", Address: tc.address, PublicPort: 30000}},
			}
			got, reason := desiredDNSRecords(gs, dnsTestTemplate(nil, dnsTestMinecraftSRV("tcp")), nil,
				dnsTestLBService("203.0.113.5", ""), nil, dnsTestHost, defaultDNSRecordTTL)
			want := []gameplanev1alpha1.DNSRecord{tc.want, dnsTestSRVRecord("minecraft", "tcp", "0 0 30000 play.example.com.")}
			if reason != "" || !reflect.DeepEqual(got, want) {
				t.Fatalf("records = %+v (reason %q), want %+v", got, reason, want)
			}
		})
	}
}
