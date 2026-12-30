package rbac

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestFleetCatalogMatchesSpec039(t *testing.T) {
	// These lists are the published contract, independent of the builder.
	// themes:manage is a later spec 043 permission and remains grantable.
	lists := []struct {
		scope    FleetScope
		baseline bool
		keys     string
	}{
		{FleetPanel, true, "users:read users:manage roles:read roles:manage audit:read config:read config:manage cluster:manage"},
		{FleetCluster, true, "cluster:read templates:read templates:write modules:read modules:manage"},
		{FleetNamespace, true, "servers:read servers:write servers:console servers:security backups:read backups:write backups:restore schedules:read schedules:write destinations:read destinations:manage captures:manage"},
		{FleetPanel, false, `users:lookup users:list users:profile:read users:invite users:create users:edit users:disable users:enable users:delete users:resetPassword users:assignRole
userTokens:read userTokens:revoke userSftp:read userSftp:revokeKey userSftp:revokePassword roles:create roles:edit roles:delete
config:general:read config:general:manage config:notifications:read config:notifications:manage config:telemetry:read config:telemetry:manage
config:i18n:read config:i18n:manage config:modRegistries:read config:modRegistries:manage config:auth:read config:notifications:test
config:notifications:replaceCredential config:notifications:removeCredential config:modRegistries:replaceCredential config:modRegistries:removeCredential
cluster:registrations:read cluster:register cluster:remove cluster:configureGateway cluster:joinNode cluster:issueKubeconfig cluster:replaceKubeconfig`},
		{FleetCluster, false, `cluster:health:read cluster:nodes:read cluster:storage:read cluster:usage:read templates:create templates:edit templates:delete templates:admin
modules:catalog:read modules:installed:read modules:install modules:upgrade modules:uninstall modules:author
moduleSources:read moduleSources:create moduleSources:edit moduleSources:delete moduleSources:upload moduleSources:removeUpload
captures:node:read captures:node:enable captures:node:disable captures:node:start captures:node:stop captures:node:download captures:node:delete
sftp:endpoint:read sftp:endpoint:edit sftp:tokens:read sftp:tokens:issue sftp:tokens:revoke
security:rootOverrides:read security:rootOverrides:enable security:rootOverrides:disable`},
		{FleetNamespace, false, `servers:inventory servers:create templates:use audit:scope:read bindings:read bindings:assign bindings:revoke
scopeRoles:read scopeRoles:create scopeRoles:edit scopeRoles:delete destinations:use destinations:create destinations:edit destinations:delete
destinations:replaceCredential captures:server:read captures:server:enable captures:server:disable captures:server:start
captures:server:stop captures:server:download captures:server:delete dns:publish`},
	}
	seen := map[string]bool{}
	for _, list := range lists {
		for _, key := range strings.Fields(list.keys) {
			p, ok := LookupFleetPermission(key)
			if seen[key] || !ok || p.Key != key || p.Scope != list.scope || p.Baseline != list.baseline {
				t.Fatalf("%s in contract scope %q, baseline=%t: got %+v, found=%t", key, list.scope, list.baseline, p, ok)
			}
			seen[key] = true
			if got := p.Scope.AllowsWorkloadBinding(false); got != (list.scope != FleetPanel) {
				t.Errorf("%s: whole-cluster eligibility = %t", key, got)
			}
			if got := p.Scope.AllowsWorkloadBinding(true); got != (list.scope == FleetNamespace) || got != Namespaced(key) {
				t.Errorf("%s: exact-namespace eligibility = %t, Namespaced = %t", key, got, Namespaced(key))
			}
			if !ValidPermission(key) {
				t.Errorf("panel role save rejects contract key %s", key)
			}
		}
	}
	catalog := FleetCatalog()
	if len(seen) != 126 || len(catalog) != len(seen) {
		t.Fatalf("contract has %d keys, registry has %d", len(seen), len(catalog))
	}
	if _, ok := LookupFleetPermission("*"); ok || !ValidPermission("themes:manage") {
		t.Error("protected wildcard or existing theme-source behavior changed")
	}
	for _, groups := range [][]PermGroup{Catalog, EditorCatalog} {
		counts := map[string]int{}
		for _, group := range groups {
			for _, option := range group.Permissions {
				counts[option.Key]++
				if !seen[option.Key] && option.Key != "themes:manage" || option.Namespaced != Namespaced(option.Key) {
					t.Errorf("unexpected key or incorrect scope: %+v", option)
				}
			}
		}
		for key := range seen {
			if counts[key] != 1 {
				t.Errorf("expected one editor option for %s, got %d", key, counts[key])
			}
		}
		if counts["themes:manage"] != 1 || counts["*"] != 0 {
			t.Error("editor changed the theme duty or exposed wildcard grants")
		}
	}
	var previous string
	for _, p := range catalog {
		if !seen[p.Key] || p.Key <= previous || len(p.Operations) == 0 {
			t.Fatalf("unexpected, unordered or empty catalog entry %+v", p)
		}
		previous = p.Key
		for _, op := range p.Operations {
			if op.ID == "" || op.Target == "" || op.Effect == "" || (op.Mutation && len(op.Views) == 0) {
				t.Fatalf("%s: incomplete operation %+v", p.Key, op)
			}
			for _, v := range op.Views {
				if v.Target == "" || len(v.AnyOf) == 0 {
					t.Errorf("%s/%s: empty view %+v", p.Key, op.ID, v)
				}
				for _, projection := range v.AnyOf {
					if strings.Contains(projection, ":") {
						if _, found := LookupFleetPermission(projection); !found {
							t.Errorf("%s/%s requires unknown view %s", p.Key, op.ID, projection)
						}
					}
				}
			}
		}
	}
}

func TestFleetViewDependencies(t *testing.T) {
	for _, tc := range []struct {
		key, operation string
		want           []FleetView
	}{
		{"users:assignRole", "users:assignRole", []FleetView{view("account", "users:profile:read"), view("panelRole", "roles:read")}},
		{"users:assignRole", "assignInitialRole", []FleetView{view("exactAccountIdentifier", "users:lookup"), view("panelRole", "roles:read")}},
		{"modules:install", "modules:install", []FleetView{view("package", "modules:catalog:read"), view("installation", "modules:installed:read")}},
		{"modules:author", "importInstalledDraft", []FleetView{view("package", "modules:catalog:read"), view("installation", "modules:installed:read")}},
		{"servers:create", "servers:create", []FleetView{view("placementTemplate", "templates:use", "templates:read")}},
		{"servers:write", "baselineServerCreate", []FleetView{view("placementTemplate", "templates:use", "templates:read")}},
		{"bindings:revoke", "bindings:revoke", []FleetView{view("binding", "bindings:read"), view("scopeRole", "scopeRoles:read")}},
		{"captures:node:start", "captures:node:start", []FleetView{view("nodeCapture", "captures:node:read")}},
		{"captures:server:start", "captures:server:start", []FleetView{view("serverCapture", "captures:server:read")}},
		{"users:manage", "userSftp:revokePassword", []FleetView{view("accountCredential", "userSftp:read")}},
		{"cluster:manage", "sftp:tokens:issue", []FleetView{view("sftpServiceToken", "sftp:tokens:read")}},
		{"config:manage", "security:rootOverrides:disable", []FleetView{view("rootPolicy", "security:rootOverrides:read")}},
	} {
		p, _ := LookupFleetPermission(tc.key)
		i := slices.IndexFunc(p.Operations, func(op FleetOperation) bool { return tc.operation == op.ID })
		if i < 0 || !reflect.DeepEqual(p.Operations[i].Views, tc.want) {
			t.Errorf("%s/%s expected views %+v, got %+v", tc.key, tc.operation, tc.want, p.Operations)
		}
	}
	for _, tc := range []struct{ key, excluded string }{
		{"users:manage", "users:disable"}, {"users:manage", "users:enable"}, {"users:read", "userSftp:read"},
		{"config:manage", "config:auth:manage"}, {"sftp:endpoint:read", "sftp:tokens:read"},
		{"captures:server:read", "captures:node:read"},
	} {
		p, _ := LookupFleetPermission(tc.key)
		if slices.ContainsFunc(p.Operations, func(op FleetOperation) bool { return op.ID == tc.excluded }) {
			t.Errorf("%s expanded to %s", tc.key, tc.excluded)
		}
	}
}

func TestFleetSelectorValidation(t *testing.T) {
	for _, tc := range []struct {
		key    string
		values []string
		allow  bool
	}{
		{"templates:use", []string{"trusted-minecraft"}, true},
		{"templates:use", nil, false},
		{"destinations:use", []string{"approved-destination"}, true},
		{"destinations:use", []string{"*"}, false},
		{"cluster:registrations:read", nil, true},
		{"cluster:registrations:read", []string{"cluster-generation"}, true},
		{"cluster:registrations:read", []string{" "}, false},
		{"servers:security", nil, true},
		{"servers:security", []string{"runAsUser", "volumeOwnershipCheck"}, true},
		{"servers:security", []string{"runAsUser", "runAsUser"}, false},
		{"servers:security", []string{"image"}, false},
		{"users:list", []string{"unexpected"}, false},
	} {
		p, _ := LookupFleetPermission(tc.key)
		if err := p.Selection.Validate(tc.values); (err == nil) != tc.allow {
			t.Errorf("%s selection %v: got %v, want allowed=%t", tc.key, tc.values, err, tc.allow)
		}
	}
}

func TestFleetCatalogCopies(t *testing.T) {
	const key = "servers:security"
	p, _ := LookupFleetPermission(key)
	p.Selection.Fields[0] = "arbitrary"
	p.Operations[0].Views[0].AnyOf[0] = "arbitrary"
	p, _ = LookupFleetPermission(key)
	if p.Selection.Fields[0] != "runAsUser" || p.Operations[0].Views[0].AnyOf[0] != "server.view" {
		t.Error("lookup allowed callers to mutate the permission registry")
	}
}
