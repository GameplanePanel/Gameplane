package rbac

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// Freeze each granular infrastructure method and view independently of the production route table.
func TestFleetInfrastructureDutyPairs(t *testing.T) {
	cases := []struct{ key, method, path, views string }{
		{"templates:create", "POST", "/templates", "templates:read"}, {"templates:edit", "PUT", "/templates/match", "templates:read"}, {"templates:delete", "DELETE", "/templates/match", "templates:read"},
		{"modules:catalog:read", "GET", "/modules/catalog", ""}, {"modules:installed:read", "GET", "/modules/match", ""},
		{"modules:installed:read", "GET", "/modules", ""}, {"modules:installed:read", "GET", "/modules/match/locales/en", ""},
		{"modules:install", "POST", "/modules", "modules:catalog:read modules:installed:read"},
		{"modules:upgrade", "PATCH", "/modules/match", "modules:catalog:read modules:installed:read"},
		{"modules:uninstall", "DELETE", "/modules/match", "modules:installed:read"},
		{"modules:author", "POST", "/modules/builder/scaffold", "modules:catalog:read"},
		{"modules:author", "GET", "/modules/builder/archetypes", "modules:catalog:read"},
		{"modules:author", "POST", "/modules/builder/validate", "modules:catalog:read"},
		{"modules:author", "POST", "/modules/builder/preview", "modules:catalog:read"},
		{"modules:author", "POST", "/modules/builder/export", "modules:catalog:read"},
		{"moduleSources:read", "GET", "/modules/sources", ""}, {"moduleSources:create", "POST", "/modules/sources", "moduleSources:read"},
		{"moduleSources:edit", "PUT", "/modules/sources/reviewed", "moduleSources:read"}, {"moduleSources:delete", "DELETE", "/modules/sources/reviewed", "moduleSources:read"},
		{"moduleSources:upload", "POST", "/modules/sources/reviewed/upload", "moduleSources:read"}, {"moduleSources:removeUpload", "DELETE", "/modules/sources/reviewed/upload/bundle", "moduleSources:read"},
	}
	for _, tc := range cases {
		t.Run(tc.key+"/"+tc.method+tc.path, func(t *testing.T) {
			views := strings.Fields(tc.views)
			keys := append([]string{tc.key}, views...)
			route := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path+"?cluster=west", nil)
			verify := func(actor *auth.User, want bool) {
				t.Helper()
				matched, allowed := InfrastructureRoute(actor, route)
				if !matched || allowed != want {
					t.Fatalf("%s %s: matched=%v allowed=%v, want %v", tc.method, tc.path, matched, allowed, want)
				}
			}
			verify(infrastructureUser("west", "*", keys...), true)
			verify(infrastructureUser("east", "*", keys...), false)
			verify(infrastructureUser("west", scope.DefaultNamespace, keys...), false)
			verify(infrastructureUser("west", "*", append([]string{"cluster:health:read"}, views...)...), false)
			if strings.HasPrefix(tc.path, "/modules") {
				verify(infrastructureUser("west", "*", tc.key, "modules:read"), true)
			}
			for i := range views {
				without := append([]string{tc.key}, views[:i]...)
				without = append(without, views[i+1:]...)
				missing := infrastructureUser("west", "*", without...)
				verify(missing, false)
				missing.Perms["east"] = infrastructureUser("east", "*", views[i]).Perms["east"]
				missing.Perms["west"][scope.DefaultNamespace] = map[string]struct{}{views[i]: {}}
				verify(missing, false)
			}
		})
	}
}

func TestFleetCaptureDutyPairs(t *testing.T) {
	for _, backend := range []string{"node", "server"} {
		for _, op := range []struct{ duty, method, path string }{
			{"read", "GET", ":captures"}, {"enable", "POST", ":capture-enable"}, {"disable", "POST", ":capture-disable"},
			{"start", "POST", ":capture-start"}, {"stop", "POST", ":capture-stop"}, {"download", "GET", ":capture-file"}, {"delete", "DELETE", ":capture"},
		} {
			key := "captures:" + backend + ":" + op.duty
			t.Run(key, func(t *testing.T) {
				targetNS := scope.DefaultNamespace
				grantNS := targetNS
				if backend == "node" {
					grantNS = "*"
				}
				req := httptest.NewRequestWithContext(t.Context(), op.method, "/servers/match"+op.path, nil)
				check := func(user *auth.User, want CaptureDuty) {
					t.Helper()
					got, ok := captureDuty(req, user, "match", "west", targetNS)
					if !ok || got != want {
						t.Fatalf("%s=%+v want %+v", req.URL.Path, got, want)
					}
				}
				view := "captures:" + backend + ":read"
				positive := CaptureDuty{Server: backend == "server", Node: backend == "node"}
				check(infrastructureUser("west", grantNS, key, view), positive)
				if backend == "node" && (op.duty == "enable" || op.duty == "disable") {
					req.URL.Path = "/servers/match:capture-node-" + op.duty
					check(infrastructureUser("west", "*", "captures:manage"), positive)
					check(infrastructureUser("west", "*", "captures:server:read", "captures:server:"+op.duty), CaptureDuty{})
				}
				check(infrastructureUser("east", grantNS, key, view), CaptureDuty{})
				wrongScope := "sibling"
				if backend == "node" {
					wrongScope = targetNS
				}
				check(infrastructureUser("west", wrongScope, key, view), CaptureDuty{})
				if op.duty != "read" {
					check(infrastructureUser("west", grantNS, view), CaptureDuty{})
					check(infrastructureUser("west", grantNS, key), CaptureDuty{})
				} else {
					check(infrastructureUser("west", grantNS, "captures:"+backend+":start"), CaptureDuty{})
				}
			})
		}
	}
}

func TestFleetSFTPDutyPairs(t *testing.T) {
	for _, tc := range []struct {
		key, view, method, path string
		panel                   bool
	}{
		{"userSftp:read", "", "GET", "/users/39/sftp", true}, {"userSftp:revokeKey", "userSftp:read", "DELETE", "/users/39/sftp/keys/4", true}, {"userSftp:revokePassword", "userSftp:read", "DELETE", "/users/39/sftp/password", true},
		{"sftp:endpoint:read", "", "GET", "/clusters/west/sftp", false}, {"sftp:endpoint:edit", "sftp:endpoint:read", "PUT", "/clusters/west/sftp", false},
		{"sftp:tokens:read", "", "GET", "/clusters/west/sftp", false}, {"sftp:tokens:issue", "sftp:tokens:read", "POST", "/clusters/west/sftp-token", false}, {"sftp:tokens:revoke", "sftp:tokens:read", "DELETE", "/clusters/west/sftp-token/4", false},
	} {
		t.Run(tc.key, func(t *testing.T) {
			cl := "west"
			if tc.panel {
				cl = "local"
			}
			keys := append([]string{tc.key}, strings.Fields(tc.view)...)
			check := func(user *auth.User, want bool) {
				t.Helper()
				if got := sftpDutyRoute(user, tc.method, tc.path); got != want {
					t.Fatalf("%s %s = %v want %v", tc.method, tc.path, got, want)
				}
			}
			check(infrastructureUser(cl, "*", keys...), true)
			check(infrastructureUser("east", "*", keys...), false)
			check(infrastructureUser(cl, scope.DefaultNamespace, keys...), false)
			check(infrastructureUser(cl, "*", append([]string{"users:list"}, strings.Fields(tc.view)...)...), false)
			if tc.view != "" {
				check(infrastructureUser(cl, "*", tc.key), false)
			}
		})
	}
}

func TestFleetSettingsDutyPairs(t *testing.T) {
	for _, action := range []string{"enable", "disable"} {
		duty := "security:rootOverrides:" + action
		t.Run(duty, func(t *testing.T) {
			const view = "security:rootOverrides:read"
			enable := action == "enable"
			actor := infrastructureUser("west", "*", view, duty)
			if !CanChangeRootPolicy(actor, "west", enable) || CanChangeRootPolicy(actor, "west", !enable) ||
				CanChangeRootPolicy(actor, "east", enable) || CanChangeRootPolicy(infrastructureUser("west", "*", duty), "west", enable) ||
				CanChangeRootPolicy(infrastructureUser("west", scope.DefaultNamespace, view, duty), "west", enable) {
				t.Fatal("root policy change did not require the view and the exact direction on the selected cluster")
			}
		})
	}
	for _, section := range []string{"general", "notifications", "telemetry", "i18n", "modRegistries", "auth"} {
		key := "config:" + section + ":read"
		t.Run(key, func(t *testing.T) {
			actor := infrastructureUser("local", "*", key)
			if !SectionAllowed(actor, section, "read") || SectionAllowed(actor, section, "manage") {
				t.Fatal("section read implied write or failed to read")
			}
			for _, other := range []string{"general", "notifications", "telemetry", "i18n", "modRegistries", "auth"} {
				if other != section && SectionAllowed(actor, other, "read") {
					t.Errorf("also read %s", other)
				}
			}
			if SectionAllowed(infrastructureUser("west", "*", key), section, "read") || SectionAllowed(infrastructureUser("local", "games", key), section, "read") {
				t.Fatal("workload grant supplied panel view")
			}
		})
		if section == "auth" {
			continue
		}
		duty := "config:" + section + ":manage"
		t.Run(duty, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), "PUT", "/admin/config/"+section, nil)
			verify := func(actor *auth.User, want bool) {
				t.Helper()
				matched, actual := settingsRoute(actor, req)
				if !matched || actual != want {
					t.Errorf("%s %v want %v", req.URL.Path, actual, want)
				}
			}
			verify(infrastructureUser("local", "*", key, duty), true)
			verify(infrastructureUser("local", "*", key), false)
			verify(infrastructureUser("local", "*", duty), false)
			verify(infrastructureUser("west", "*", key, duty), false)
		})
	}
	for _, tc := range []struct{ section, op, method, path string }{
		{"notifications", "test", "POST", "/admin/notifications/sinks/alerts/test"},
		{"notifications", "replaceCredential", "PUT", "/admin/notifications/sinks/alerts/secret"},
		{"notifications", "removeCredential", "DELETE", "/admin/notifications/sinks/alerts/secret"},
		{"modRegistries", "replaceCredential", "PUT", "/admin/registries/curseforge/secret"},
		{"modRegistries", "removeCredential", "DELETE", "/admin/registries/curseforge/secret"},
	} {
		key := "config:" + tc.section + ":" + tc.op
		view := "config:" + tc.section + ":read"
		t.Run(key, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil)
			verify := func(actor *auth.User, want bool) {
				t.Helper()
				matched, actual := settingsRoute(actor, req)
				if !matched || actual != want {
					t.Errorf("%s %v want %v", req.URL.Path, actual, want)
				}
			}
			verify(infrastructureUser("local", "*", view, key), true)
			verify(infrastructureUser("local", "*", view, "config:"+tc.section+":manage"), false)
			verify(infrastructureUser("local", "*", key), false)
			verify(infrastructureUser("west", "*", view, key), false)
		})
	}
}
