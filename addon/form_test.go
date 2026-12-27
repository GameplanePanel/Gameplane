package addon

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestSettingValues(t *testing.T) {
	tests := []struct {
		name     string
		addon    Name
		settings Settings
		want     map[string]any
	}{
		{"dns", DNS, Settings{SettingProviders: "cloudflare,zone", SettingZoneServiceType: "NodePort"}, map[string]any{
			"managers": map[string]any{
				"cloudflare": map[string]any{"enabled": true},
				"zone":       map[string]any{"enabled": true, "serviceType": "NodePort"},
			},
		}},
		{"sftp without answers", SFTP, nil, map[string]any{}},
		{"sftp", SFTP, Settings{SettingServiceType: "LoadBalancer", SettingPublicAddress: "sftp.example.org:2222"}, map[string]any{
			"serviceType": "LoadBalancer", "publicAddress": "sftp.example.org:2222",
		}},
		{"bare IPv6 gets its brackets", SFTP, Settings{SettingPublicAddress: "2001:db8::1"}, map[string]any{"publicAddress": "[2001:db8::1]"}},
		{"bracketed IPv6", SFTP, Settings{SettingPublicAddress: "[2001:db8::1]"}, map[string]any{"publicAddress": "[2001:db8::1]"}},
		{"an empty answer is not given", SFTP, Settings{SettingPublicAddress: ""}, map[string]any{}},
		{"mcp server", MCPServer, Settings{}, map[string]any{}},
		{"bridge over tls", AuditSyslogBridge, Settings{SettingCollectorAddress: "syslog.example.org:6514", SettingProtocol: "tls"}, map[string]any{
			"syslog": map[string]any{"addr": "syslog.example.org:6514", "network": "tcp", "tls": true},
		}},
		{"bridge over udp to an IPv6 address", AuditSyslogBridge, Settings{SettingCollectorAddress: "[2001:db8::1]:514", SettingProtocol: "udp"}, map[string]any{
			"syslog": map[string]any{"addr": "[2001:db8::1]:514", "network": "udp", "tls": false},
		}},
		{"telemetry receiver", TelemetryReceiver, Settings{SettingStorageSize: "5Gi"}, map[string]any{
			"persistence": map[string]any{"size": "5Gi"},
		}},
		{"monitoring", Monitoring, Settings{SettingPrometheusNamespace: "monitoring", SettingReleaseLabel: "kube-prometheus-stack"}, map[string]any{
			"serviceMonitors": map[string]any{
				"scrapeNamespaceSelector": map[string]any{"matchLabels": map[string]any{"kubernetes.io/metadata.name": "monitoring"}},
				"labels":                  map[string]any{"release": "kube-prometheus-stack"},
			},
			"rules": map[string]any{"labels": map[string]any{"release": "kube-prometheus-stack"}},
		}},
		{"node diagnostics", NodeDiagnostics, Settings{SettingStorageClass: "local-path"}, map[string]any{"storageClass": "local-path"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := SettingValues(tt.addon, tt.settings)
			if err != nil {
				t.Fatalf("SettingValues: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("values = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestSettingValuesRefuses(t *testing.T) {
	tests := []struct {
		name     string
		addon    Name
		settings Settings
		setting  string
	}{
		{"missing providers", DNS, nil, SettingProviders},
		{"unknown provider", DNS, Settings{SettingProviders: "cloudflare,route53"}, SettingProviders},
		{"provider twice", DNS, Settings{SettingProviders: "zone,zone"}, SettingProviders},
		{"a Helm value", SFTP, Settings{"imageRef": "example.org/other:1"}, "imageRef"},
		{"setting of another add-on", SFTP, Settings{SettingProviders: "zone"}, SettingProviders},
		{"any setting without a form", MCPServer, Settings{"image.registry": "example.org"}, "image.registry"},
		{"service type", SFTP, Settings{SettingServiceType: "ExternalName"}, SettingServiceType},
		{"public address out of range", SFTP, Settings{SettingPublicAddress: "999.1.1.1"}, SettingPublicAddress},
		{"public address with an empty label", SFTP, Settings{SettingPublicAddress: "a..b"}, SettingPublicAddress},
		{"public address with IPv4 in brackets", SFTP, Settings{SettingPublicAddress: "[192.0.2.1]"}, SettingPublicAddress},
		{"public address with a path", SFTP, Settings{SettingPublicAddress: "example.org/files"}, SettingPublicAddress},
		{"missing collector", AuditSyslogBridge, nil, SettingCollectorAddress},
		{"collector without a port", AuditSyslogBridge, Settings{SettingCollectorAddress: "syslog.example.org"}, SettingCollectorAddress},
		{"collector port out of range", AuditSyslogBridge, Settings{SettingCollectorAddress: "syslog.example.org:70000"}, SettingCollectorAddress},
		{"collector port zero", AuditSyslogBridge, Settings{SettingCollectorAddress: "syslog.example.org:0"}, SettingCollectorAddress},
		{"storage size", TelemetryReceiver, Settings{SettingStorageSize: "0Gi"}, SettingStorageSize},
		{"missing Prometheus namespace", Monitoring, nil, SettingPrometheusNamespace},
		{"namespace with a template", Monitoring, Settings{SettingPrometheusNamespace: "{{ .Values }}"}, SettingPrometheusNamespace},
		{"release label", Monitoring, Settings{SettingPrometheusNamespace: "monitoring", SettingReleaseLabel: "a b"}, SettingReleaseLabel},
		{"storage class", NodeDiagnostics, Settings{SettingStorageClass: "Local Path"}, SettingStorageClass},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := SettingValues(tt.addon, tt.settings)
			var refused *SettingError
			if !errors.As(err, &refused) {
				t.Fatalf("error = %v, want a SettingError", err)
			}
			if refused.Setting != tt.setting || !strings.Contains(err.Error(), tt.setting) {
				t.Fatalf("refused setting = %q (%v), want %q", refused.Setting, err, tt.setting)
			}
		})
	}
	if _, err := SettingValues("grafana", nil); !errors.Is(err, ErrUnknownName) {
		t.Fatalf("unknown add-on: error = %v, want ErrUnknownName", err)
	}
}

func TestEveryAddonHasAForm(t *testing.T) {
	for _, n := range Names() {
		if _, ok := forms[n]; !ok {
			t.Errorf("%s has no form", n)
		}
	}
	if len(forms) != len(Names()) {
		t.Errorf("%d forms for %d add-ons", len(forms), len(Names()))
	}
}
