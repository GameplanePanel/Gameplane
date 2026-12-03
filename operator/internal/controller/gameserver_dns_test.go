package controller

import (
	"reflect"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

const dnsTestHost = "play.example.com"

// dnsTestLongHost is a valid 253-character hostname: with "_minecraft._tcp."
// in front the SRV owner name passes the 253-character limit.
var dnsTestLongHost = strings.Repeat(strings.Repeat("a", 61)+".", 4) + "bb.co"

// dnsTestTemplate returns a template with an advertised "game" port (25565)
// and the given extra ports, plus the SRV entries.
func dnsTestTemplate(ports []gameplanev1alpha1.GamePort, srv ...gameplanev1alpha1.GameTemplateSRV) *gameplanev1alpha1.GameTemplate {
	return &gameplanev1alpha1.GameTemplate{
		ObjectMeta: metav1.ObjectMeta{Name: "minecraft"},
		Spec: gameplanev1alpha1.GameTemplateSpec{
			Ports: append([]gameplanev1alpha1.GamePort{{
				Name: "game", ContainerPort: 25565, Protocol: corev1.ProtocolTCP, Advertise: true,
			}}, ports...),
			SRV: srv,
		},
	}
}

func dnsTestMinecraftSRV(proto string) gameplanev1alpha1.GameTemplateSRV {
	return gameplanev1alpha1.GameTemplateSRV{Service: "minecraft", Protocol: proto, Port: "game"}
}

func dnsTestServer(expose string) *gameplanev1alpha1.GameServer {
	return &gameplanev1alpha1.GameServer{
		ObjectMeta: metav1.ObjectMeta{Name: "smp", Namespace: "games"},
		Spec: gameplanev1alpha1.GameServerSpec{
			Networking: gameplanev1alpha1.GameServerNetworking{Expose: expose},
		},
	}
}

func dnsTestLBService(ip, hostname string, ports ...corev1.ServicePort) *corev1.Service {
	if len(ports) == 0 {
		ports = []corev1.ServicePort{{Name: "game", Port: 25565, Protocol: corev1.ProtocolTCP}}
	}
	ing := corev1.LoadBalancerIngress{IP: ip, Hostname: hostname}
	return &corev1.Service{
		Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeLoadBalancer, Ports: ports},
		Status: corev1.ServiceStatus{LoadBalancer: corev1.LoadBalancerStatus{
			Ingress: []corev1.LoadBalancerIngress{ing},
		}},
	}
}

func dnsTestARecord(ip string) gameplanev1alpha1.DNSRecord {
	return gameplanev1alpha1.DNSRecord{Name: dnsTestHost, Type: gameplanev1alpha1.DNSRecordTypeA, TTL: 300, Values: []string{ip}}
}

func dnsTestAAAARecord(ip string) gameplanev1alpha1.DNSRecord {
	return gameplanev1alpha1.DNSRecord{Name: dnsTestHost, Type: gameplanev1alpha1.DNSRecordTypeAAAA, TTL: 300, Values: []string{ip}}
}

func dnsTestSRVRecord(service, proto, value string) gameplanev1alpha1.DNSRecord {
	return gameplanev1alpha1.DNSRecord{
		Name:   "_" + service + "._" + proto + "." + dnsTestHost,
		Type:   gameplanev1alpha1.DNSRecordTypeSRV,
		TTL:    300,
		Values: []string{value},
	}
}

func TestDesiredDNSRecords(t *testing.T) {
	tcpSRV := dnsTestMinecraftSRV("tcp")
	srvSmp := dnsTestSRVRecord("minecraft", "tcp", "0 0 25565 play.example.com.")

	tests := []struct {
		name       string
		gs         *gameplanev1alpha1.GameServer
		tmpl       *gameplanev1alpha1.GameTemplate
		endpoints  []gameplanev1alpha1.GameServerEndpoint
		svc        *corev1.Service
		nodeIPs    []string
		hostname   string
		wantRec    []gameplanev1alpha1.DNSRecord
		wantReason string
	}{
		{
			name:     "LoadBalancer IP publishes A and SRV",
			gs:       dnsTestServer("LoadBalancer"),
			tmpl:     dnsTestTemplate(nil, tcpSRV),
			svc:      dnsTestLBService("203.0.113.5", ""),
			hostname: dnsTestHost,
			wantRec:  []gameplanev1alpha1.DNSRecord{dnsTestARecord("203.0.113.5"), srvSmp},
		},
		{
			name:       "LoadBalancer hostname only is not published",
			gs:         dnsTestServer("LoadBalancer"),
			tmpl:       dnsTestTemplate(nil, tcpSRV),
			svc:        dnsTestLBService("", "lb.provider.example.net"),
			hostname:   dnsTestHost,
			wantReason: "Not published: address is a hostname",
		},
		{
			name:     "LoadBalancer hostname equal to server hostname publishes SRV only",
			gs:       dnsTestServer("LoadBalancer"),
			tmpl:     dnsTestTemplate(nil, tcpSRV),
			svc:      dnsTestLBService("", dnsTestHost),
			hostname: dnsTestHost,
			wantRec:  []gameplanev1alpha1.DNSRecord{srvSmp},
		},
		{
			name:     "NodePort with node IP uses the node port",
			gs:       dnsTestServer("NodePort"),
			tmpl:     dnsTestTemplate(nil, tcpSRV),
			svc:      &corev1.Service{Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeNodePort, Ports: []corev1.ServicePort{{Name: "game", Port: 25565, NodePort: 31234}}}},
			nodeIPs:  []string{"198.51.100.7"},
			hostname: dnsTestHost,
			wantRec: []gameplanev1alpha1.DNSRecord{
				dnsTestARecord("198.51.100.7"),
				dnsTestSRVRecord("minecraft", "tcp", "0 0 31234 play.example.com."),
			},
		},
		{
			name: "Dual-stack LoadBalancer publishes A, AAAA and SRV",
			gs:   dnsTestServer("LoadBalancer"),
			tmpl: dnsTestTemplate(nil, tcpSRV),
			svc: &corev1.Service{
				Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeLoadBalancer, Ports: []corev1.ServicePort{{Name: "game", Port: 25565}}},
				Status: corev1.ServiceStatus{LoadBalancer: corev1.LoadBalancerStatus{Ingress: []corev1.LoadBalancerIngress{
					{IP: "2001:db8::5"}, {IP: "203.0.113.5"}, {IP: "203.0.113.6"},
				}}},
			},
			hostname: dnsTestHost,
			wantRec:  []gameplanev1alpha1.DNSRecord{dnsTestARecord("203.0.113.5"), dnsTestAAAARecord("2001:db8::5"), srvSmp},
		},
		{
			name:     "IPv6-only LoadBalancer publishes AAAA and SRV",
			gs:       dnsTestServer("LoadBalancer"),
			tmpl:     dnsTestTemplate(nil, tcpSRV),
			svc:      dnsTestLBService("2001:db8::5", ""),
			hostname: dnsTestHost,
			wantRec:  []gameplanev1alpha1.DNSRecord{dnsTestAAAARecord("2001:db8::5"), srvSmp},
		},
		{
			name:     "Dual-stack node publishes A and AAAA",
			gs:       dnsTestServer("NodePort"),
			tmpl:     dnsTestTemplate(nil, tcpSRV),
			svc:      &corev1.Service{Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeNodePort, Ports: []corev1.ServicePort{{Name: "game", Port: 25565, NodePort: 31234}}}},
			nodeIPs:  []string{"2001:db8::7", "198.51.100.7"},
			hostname: dnsTestHost,
			wantRec: []gameplanev1alpha1.DNSRecord{
				dnsTestARecord("198.51.100.7"),
				dnsTestAAAARecord("2001:db8::7"),
				dnsTestSRVRecord("minecraft", "tcp", "0 0 31234 play.example.com."),
			},
		},
		{
			name:       "NodePort without node IP is not published",
			gs:         dnsTestServer("NodePort"),
			tmpl:       dnsTestTemplate(nil, tcpSRV),
			svc:        &corev1.Service{Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeNodePort, Ports: []corev1.ServicePort{{Name: "game", Port: 25565, NodePort: 31234}}}},
			hostname:   dnsTestHost,
			wantReason: "Not published: node address unknown",
		},
		{
			name:     "Hostport uses the node IP and the container port",
			gs:       dnsTestServer("Hostport"),
			tmpl:     dnsTestTemplate(nil, tcpSRV),
			svc:      &corev1.Service{Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP}},
			nodeIPs:  []string{"198.51.100.8"},
			hostname: dnsTestHost,
			wantRec: []gameplanev1alpha1.DNSRecord{
				dnsTestARecord("198.51.100.8"),
				dnsTestSRVRecord("minecraft", "tcp", "0 0 25565 play.example.com."),
			},
		},
		{
			name: "frp endpoint with an IP",
			gs:   dnsTestServer("ClusterIP"),
			tmpl: dnsTestTemplate(nil, tcpSRV),
			svc:  &corev1.Service{Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP}},
			endpoints: []gameplanev1alpha1.GameServerEndpoint{
				{Name: "game", Host: "203.0.113.9", Port: 40000, TunnelProvider: "frp"},
			},
			hostname: dnsTestHost,
			wantRec: []gameplanev1alpha1.DNSRecord{
				dnsTestARecord("203.0.113.9"),
				dnsTestSRVRecord("minecraft", "tcp", "0 0 40000 play.example.com."),
			},
		},
		{
			name: "frp endpoint with a hostname is not published",
			gs:   dnsTestServer("ClusterIP"),
			tmpl: dnsTestTemplate(nil, tcpSRV),
			svc:  &corev1.Service{Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP}},
			endpoints: []gameplanev1alpha1.GameServerEndpoint{
				{Name: "game", Host: "relay.example.net", Port: 40000, TunnelProvider: "frp"},
			},
			hostname:   dnsTestHost,
			wantReason: "Not published: tunnel address is a hostname",
		},
		{
			name: "playit endpoint with an IP",
			gs:   dnsTestServer("ClusterIP"),
			tmpl: dnsTestTemplate(nil, tcpSRV),
			svc:  &corev1.Service{Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP}},
			endpoints: []gameplanev1alpha1.GameServerEndpoint{
				{Name: "game", Host: "192.0.2.4", Port: 19132, TunnelProvider: "playit"},
			},
			hostname: dnsTestHost,
			wantRec: []gameplanev1alpha1.DNSRecord{
				dnsTestARecord("192.0.2.4"),
				dnsTestSRVRecord("minecraft", "tcp", "0 0 19132 play.example.com."),
			},
		},
		{
			name: "tailscale only is never published",
			gs:   dnsTestServer("ClusterIP"),
			tmpl: dnsTestTemplate(nil, tcpSRV),
			svc:  &corev1.Service{Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP}},
			endpoints: []gameplanev1alpha1.GameServerEndpoint{
				{Name: "game", Host: "100.64.0.1", Port: 25565, TunnelProvider: "tailscale", Private: true},
			},
			hostname:   dnsTestHost,
			wantReason: "Not published: not reachable from outside",
		},
		{
			name:       "ClusterIP is not published",
			gs:         dnsTestServer("ClusterIP"),
			tmpl:       dnsTestTemplate(nil, tcpSRV),
			svc:        &corev1.Service{Spec: corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP}},
			hostname:   dnsTestHost,
			wantReason: "Not published: not reachable from outside",
		},
		{
			name: "publicMappings wins over the load balancer address",
			gs: func() *gameplanev1alpha1.GameServer {
				gs := dnsTestServer("LoadBalancer")
				gs.Spec.Networking.DNS = &gameplanev1alpha1.GameServerDNS{
					PublicMappings: []gameplanev1alpha1.DNSPublicMapping{
						{Port: "game", Address: "203.0.113.50", PublicPort: 30000},
					},
				}
				return gs
			}(),
			tmpl:     dnsTestTemplate(nil, tcpSRV),
			svc:      dnsTestLBService("203.0.113.5", ""),
			hostname: dnsTestHost,
			wantRec: []gameplanev1alpha1.DNSRecord{
				dnsTestARecord("203.0.113.50"),
				dnsTestSRVRecord("minecraft", "tcp", "0 0 30000 play.example.com."),
			},
		},
		{
			name:     "no hostname publishes nothing",
			gs:       dnsTestServer("LoadBalancer"),
			tmpl:     dnsTestTemplate(nil, tcpSRV),
			svc:      dnsTestLBService("203.0.113.5", ""),
			hostname: "",
		},
		{
			name:     "IPv6 address publishes AAAA",
			gs:       dnsTestServer("LoadBalancer"),
			tmpl:     dnsTestTemplate(nil, tcpSRV),
			svc:      dnsTestLBService("2001:db8::5", ""),
			hostname: dnsTestHost,
			wantRec: []gameplanev1alpha1.DNSRecord{
				{Name: dnsTestHost, Type: gameplanev1alpha1.DNSRecordTypeAAAA, TTL: 300, Values: []string{"2001:db8::5"}},
				dnsTestSRVRecord("minecraft", "tcp", "0 0 25565 play.example.com."),
			},
		},
		{
			name:     "two SRV entries with priority and weight",
			gs:       dnsTestServer("LoadBalancer"),
			tmpl:     dnsTestTemplate(nil, tcpSRV, gameplanev1alpha1.GameTemplateSRV{Service: "mc-alt", Protocol: "tcp", Port: "game", Priority: 5, Weight: 10}),
			svc:      dnsTestLBService("203.0.113.5", ""),
			hostname: dnsTestHost,
			wantRec: []gameplanev1alpha1.DNSRecord{
				dnsTestARecord("203.0.113.5"),
				srvSmp,
				dnsTestSRVRecord("mc-alt", "tcp", "5 10 25565 play.example.com."),
			},
		},
		{
			name:       "SRV protocol differs from the port protocol",
			gs:         dnsTestServer("LoadBalancer"),
			tmpl:       dnsTestTemplate(nil, dnsTestMinecraftSRV("udp")),
			svc:        dnsTestLBService("203.0.113.5", ""),
			hostname:   dnsTestHost,
			wantRec:    []gameplanev1alpha1.DNSRecord{dnsTestARecord("203.0.113.5")},
			wantReason: "Not published: SRV minecraft is udp but port game is not",
		},
		{
			name: "SRV on a port with no protocol set is TCP",
			gs:   dnsTestServer("LoadBalancer"),
			tmpl: &gameplanev1alpha1.GameTemplate{Spec: gameplanev1alpha1.GameTemplateSpec{
				Ports: []gameplanev1alpha1.GamePort{{Name: "game", ContainerPort: 25565, Advertise: true}},
				SRV:   []gameplanev1alpha1.GameTemplateSRV{tcpSRV},
			}},
			svc:      dnsTestLBService("203.0.113.5", ""),
			hostname: dnsTestHost,
			wantRec:  []gameplanev1alpha1.DNSRecord{dnsTestARecord("203.0.113.5"), srvSmp},
		},
		{
			name: "SRV service names without a letter or with two hyphens are skipped",
			gs:   dnsTestServer("LoadBalancer"),
			tmpl: dnsTestTemplate(nil,
				gameplanev1alpha1.GameTemplateSRV{Service: "123", Protocol: "tcp", Port: "game"},
				gameplanev1alpha1.GameTemplateSRV{Service: "a--b", Protocol: "tcp", Port: "game"}),
			svc:        dnsTestLBService("203.0.113.5", ""),
			hostname:   dnsTestHost,
			wantRec:    []gameplanev1alpha1.DNSRecord{dnsTestARecord("203.0.113.5")},
			wantReason: `Not published: SRV service name "123" is not valid; Not published: SRV service name "a--b" is not valid`,
		},
		{
			name:     "SRV name longer than 253 characters is skipped",
			gs:       dnsTestServer("LoadBalancer"),
			tmpl:     dnsTestTemplate(nil, tcpSRV),
			svc:      dnsTestLBService("203.0.113.5", ""),
			hostname: dnsTestLongHost,
			wantRec: []gameplanev1alpha1.DNSRecord{
				{Name: dnsTestLongHost, Type: gameplanev1alpha1.DNSRecordTypeA, TTL: 300, Values: []string{"203.0.113.5"}},
			},
			wantReason: "Not published: SRV minecraft name is longer than 253 characters",
		},
		{
			name: "SRV port unknown is skipped",
			gs:   dnsTestServer("LoadBalancer"),
			tmpl: dnsTestTemplate([]gameplanev1alpha1.GamePort{{
				Name: "query", ContainerPort: 25566, Protocol: corev1.ProtocolUDP, Advertise: true,
			}}, gameplanev1alpha1.GameTemplateSRV{Service: "query", Protocol: "udp", Port: "query"}),
			svc:        dnsTestLBService("203.0.113.5", ""),
			hostname:   dnsTestHost,
			wantRec:    []gameplanev1alpha1.DNSRecord{dnsTestARecord("203.0.113.5")},
			wantReason: "Not published: public port unknown",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotRec, gotReason := desiredDNSRecords(tc.gs, tc.tmpl, tc.endpoints, tc.svc, tc.nodeIPs, tc.hostname, defaultDNSRecordTTL)
			if !reflect.DeepEqual(gotRec, tc.wantRec) {
				t.Errorf("records = %+v, want %+v", gotRec, tc.wantRec)
			}
			if gotReason != tc.wantReason {
				t.Errorf("reason = %q, want %q", gotReason, tc.wantReason)
			}
		})
	}
}

func TestObservedDNSRecords(t *testing.T) {
	desired := []gameplanev1alpha1.DNSRecord{
		dnsTestARecord("203.0.113.5"),
		dnsTestSRVRecord("minecraft", "tcp", "0 0 25565 play.example.com."),
	}
	srvName := "_minecraft._tcp." + dnsTestHost
	status := func(name string, typ gameplanev1alpha1.DNSRecordType, state gameplanev1alpha1.DNSRecordState, values ...string) gameplanev1alpha1.DNSRecordStatus {
		return gameplanev1alpha1.DNSRecordStatus{Name: name, Type: typ, State: state, AppliedValues: values}
	}
	a, srv := gameplanev1alpha1.DNSRecordTypeA, gameplanev1alpha1.DNSRecordTypeSRV
	published, present := gameplanev1alpha1.DNSRecordStatePublished, gameplanev1alpha1.DNSRecordStatePresent
	pending, refused := gameplanev1alpha1.DNSRecordStatePending, gameplanev1alpha1.DNSRecordStateNotPublished

	tests := []struct {
		name       string
		generation int64
		observed   int64
		records    []gameplanev1alpha1.DNSRecordStatus
		wantStates []gameplanev1alpha1.DNSRecordState
		wantReason string
	}{
		{
			name: "current status with the desired values is published", generation: 2, observed: 2,
			records: []gameplanev1alpha1.DNSRecordStatus{
				status(dnsTestHost, a, published, "203.0.113.5"),
				status(srvName, srv, present, "0 0 25565 play.example.com."),
			},
			wantStates: []gameplanev1alpha1.DNSRecordState{published, present},
			wantReason: "Published",
		},
		{
			name: "status for an older spec is pending", generation: 3, observed: 2,
			records: []gameplanev1alpha1.DNSRecordStatus{
				status(dnsTestHost, a, published, "203.0.113.5"),
				status(srvName, srv, published, "0 0 25565 play.example.com."),
			},
			wantStates: []gameplanev1alpha1.DNSRecordState{pending, pending},
			wantReason: "Pending",
		},
		{
			name: "published with other values is pending", generation: 2, observed: 2,
			records: []gameplanev1alpha1.DNSRecordStatus{
				status(dnsTestHost, a, published, "203.0.113.5"),
				status(srvName, srv, published, "0 0 31000 play.example.com."),
			},
			wantStates: []gameplanev1alpha1.DNSRecordState{published, pending},
			wantReason: "Pending",
		},
		{
			name: "a record that is no longer desired is dropped", generation: 2, observed: 2,
			records: []gameplanev1alpha1.DNSRecordStatus{
				status(dnsTestHost, a, published, "203.0.113.5"),
				status("_old._tcp."+dnsTestHost, srv, published, "0 0 1 play.example.com."),
			},
			wantStates: []gameplanev1alpha1.DNSRecordState{published},
			wantReason: "Pending",
		},
		{
			name: "a current refusal is not published", generation: 2, observed: 2,
			records: []gameplanev1alpha1.DNSRecordStatus{
				status(dnsTestHost, a, refused),
				status(srvName, srv, published, "0 0 25565 play.example.com."),
			},
			wantStates: []gameplanev1alpha1.DNSRecordState{refused, published},
			wantReason: "NotPublished",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rs := &gameplanev1alpha1.DNSRecordSet{
				ObjectMeta: metav1.ObjectMeta{Generation: tc.generation},
				Status:     gameplanev1alpha1.DNSRecordSetStatus{ObservedGeneration: tc.observed, Records: tc.records},
			}
			got := observedDNSRecords(desired, rs)
			var states []gameplanev1alpha1.DNSRecordState
			for _, r := range got {
				states = append(states, r.State)
			}
			if !reflect.DeepEqual(states, tc.wantStates) {
				t.Errorf("states = %v, want %v", states, tc.wantStates)
			}
			if cond := dnsPublishedCondition(dnsTestServer("LoadBalancer"), desired, got); cond.Reason != tc.wantReason {
				t.Errorf("condition reason = %q, want %q", cond.Reason, tc.wantReason)
			}
		})
	}
}

func TestNodeExternalIPs(t *testing.T) {
	node := &corev1.Node{Status: corev1.NodeStatus{Addresses: []corev1.NodeAddress{
		{Type: corev1.NodeInternalIP, Address: "10.0.0.8"},
		{Type: corev1.NodeExternalIP, Address: "fe80::1"},
		{Type: corev1.NodeExternalIP, Address: "2001:db8::7"},
		{Type: corev1.NodeExternalIP, Address: "198.51.100.7"},
		{Type: corev1.NodeExternalIP, Address: "198.51.100.9"},
		{Type: corev1.NodeHostName, Address: "node-a"},
	}}}
	tests := []struct {
		name     string
		families []corev1.IPFamily
		want     []string
	}{
		{name: "every family", want: []string{"2001:db8::7", "198.51.100.7"}},
		{name: "IPv4 only", families: []corev1.IPFamily{corev1.IPv4Protocol}, want: []string{"198.51.100.7"}},
		{name: "IPv6 only", families: []corev1.IPFamily{corev1.IPv6Protocol}, want: []string{"2001:db8::7"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := nodeExternalIPs(node, tc.families); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("nodeExternalIPs = %v, want %v", got, tc.want)
			}
		})
	}
}
