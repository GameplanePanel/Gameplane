package rbac

import (
	"net/http/httptest"
	"testing"
)

func TestPanelSectionDecisions(t *testing.T) {
	for _, tt := range []struct {
		method, path, ns string
		keys             []string
		want             bool
	}{
		{"GET", "/admin/config", "*", []string{"config:i18n:read"}, true},
		{"PUT", "/admin/config/i18n", "*", []string{"config:i18n:manage"}, false},
		{"PUT", "/admin/config/i18n", "*", []string{"config:read", "config:i18n:manage"}, true},
		{"PUT", "/admin/config/installTimeSettings", "*", []string{"config:read", "config:manage"}, false},
		{"PUT", "/admin/config/unknown", "*", []string{"config:read", "config:manage"}, false},
		{"PUT", "/admin/config/general", "*", []string{"config:i18n:manage", "config:i18n:read"}, false},
		{"POST", "/admin/notifications/sinks/a/test", "*", []string{"config:notifications:read", "config:notifications:test"}, true},
		{"PUT", "/admin/notifications/sinks/a/secret", "*", []string{"config:notifications:read", "config:notifications:manage"}, false},
		{"DELETE", "/admin/registries/nexus/secret", "*", []string{"config:modRegistries:read", "config:modRegistries:replaceCredential"}, false},
		{"PUT", "/admin/registries/curseforge/share", "*", []string{"config:modRegistries:read", "config:modRegistries:manage"}, true},
		{"GET", "/admin/telemetry/notice", "*", []string{"config:i18n:read"}, false},
		{"PUT", "/admin/config/auth", "*", []string{"config:manage", "config:auth:read"}, false},
		{"DELETE", "/admin/auth/providers/issuer/secret", "*", []string{"config:manage", "config:auth:read"}, false},
		{"PUT", "/security-settings", "games", []string{"security:rootOverrides:read", "security:rootOverrides:disable"}, false},
		{"PUT", "/security-settings", "*", []string{"security:rootOverrides:read", "security:rootOverrides:disable"}, true},
		{"PUT", "/security-settings?cluster=remote", "*", []string{"security:rootOverrides:read", "security:rootOverrides:disable"}, false},
		{"GET", "/security-settings?cluster=remote", "*", []string{"config:read", "config:manage"}, false},
		{"PUT", "/security-settings?cluster=remote", "*", []string{"config:read", "config:manage"}, false},
		{"PUT", "/security-settings", "*", []string{"config:read", "config:manage"}, true},
	} {
		u := faUser(9, faLocal, tt.ns, tt.keys...)
		matched, got := settingsRoute(u, httptest.NewRequestWithContext(t.Context(), tt.method, tt.path, nil))
		if !matched || got != tt.want {
			t.Errorf("%s %s with %v in %s gave %t/%t, want %t", tt.method, tt.path, tt.keys, tt.ns, matched, got, tt.want)
		}
	}
	u := faUser(9, faLocal, "*", "security:rootOverrides:read", "security:rootOverrides:disable")
	if !CanChangeRootPolicy(u, faLocal, false) || CanChangeRootPolicy(u, faLocal, true) {
		t.Fatal("disable grant must authorize only the false value")
	}
	u = faUser(9, "remote", "*", "security:rootOverrides:read", "security:rootOverrides:disable")
	if !CanChangeRootPolicy(u, "remote", false) || CanChangeRootPolicy(u, "remote", true) || CanChangeRootPolicy(u, faLocal, false) {
		t.Fatal("remote disable grant must authorize only the false value on its own cluster")
	}
}
