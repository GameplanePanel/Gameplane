package handlers

import (
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// Inspect the same source that generates the dashboard client. Keep the
// document partial, but require every catalogued wire operation to be usable.
type contractObject = map[string]any

func contractAt(t *testing.T, node contractObject, keys ...string) contractObject {
	t.Helper()
	for _, key := range keys {
		var ok bool
		node, ok = node[key].(contractObject)
		if !ok {
			t.Fatalf("missing object %q in %v", key, keys)
		}
	}
	return node
}

func contractList(t *testing.T, node contractObject, key string) []any {
	t.Helper()
	if node[key] == nil {
		return nil
	}
	values, ok := node[key].([]any)
	if !ok {
		t.Fatalf("expected a list for %q", key)
	}
	return values
}

func contractParameters(t *testing.T, doc contractObject, parts ...contractObject) map[string]contractObject {
	t.Helper()
	out := make(map[string]contractObject)
	for _, part := range parts {
		// An operation may override a path-level parameter but neither
		// parameter list can contain the same location and name twice.
		seen := make(map[string]bool)
		for _, raw := range contractList(t, part, "parameters") {
			param, ok := raw.(contractObject)
			if !ok {
				t.Fatalf("invalid parameter %v", raw)
			}
			if ref, ok := param["$ref"].(string); ok {
				param = contractAt(t, doc, strings.Split(strings.TrimPrefix(ref, "#/"), "/")...)
			}
			location, _ := param["in"].(string)
			name, _ := param["name"].(string)
			key := location + " " + name
			if location == "" || name == "" || seen[key] {
				t.Fatalf("unnamed or repeated parameter %q", key)
			}
			seen[key], out[key] = true, param
		}
	}
	return out
}

func TestServerAccessOpenAPI(t *testing.T) {
	data, err := os.ReadFile("../../docs/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := yaml.YAMLToJSONStrict(data)
	if err != nil {
		t.Fatal(err)
	}
	var doc contractObject
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	paths := contractAt(t, doc, "paths")
	t.Run("routes", func(t *testing.T) {
		for _, action := range sa.Catalog() {
			for _, op := range action.Operations {
				method, route, _ := strings.Cut(op.Name, " ")
				switch op.Transport {
				case "HTTP", "SSE":
				case "WebSocket":
					method, route = "GET", op.Name
				case "SFTP", "MCP":
					continue
				default:
					t.Fatalf("unrecognized transport for %s: %+v", action.ID, op)
				}
				section, settings := strings.CutPrefix(route, "/servers/{name}/settings/")
				if settings {
					route = "/servers/{name}/settings/{section}"
				}
				path := contractAt(t, paths, route)
				entry := contractAt(t, path, strings.ToLower(method))
				if settings {
					p := contractParameters(t, doc, path, entry)["path section"]
					if !slices.Contains(contractList(t, contractAt(t, p, "schema"), "enum"), any(section)) {
						t.Errorf("%s lacks its settings section %q", action.ID, section)
					}
				}
				if op.Transport == "WebSocket" {
					contractAt(t, entry, "responses", "101")
				}
			}
		}
	})
	t.Run("pod replay scope", func(t *testing.T) {
		response := contractAt(t, paths, "/servers/{name}/access", "get", "responses", "200", "content", "application/json")
		field := contractAt(t, response, "schema", "properties", "canViewSetupLogs")
		if field["type"] != "boolean" {
			t.Fatal("missing setup log visibility on server access")
		}
	})
	t.Run("target parameters", func(t *testing.T) {
		parameter := regexp.MustCompile(`\{([^{}]+)\}`)
		for route := range paths {
			path := contractAt(t, paths, route)
			for _, method := range []string{"get", "post", "delete", "put", "patch"} {
				if path[method] == nil {
					continue
				}
				entry := contractAt(t, path, method)
				params := contractParameters(t, doc, path, entry)
				for _, name := range parameter.FindAllStringSubmatch(route, -1) {
					if params["path "+name[1]]["required"] != true {
						t.Errorf("%s %s must require %s", method, route, name[1])
					}
				}
				if !strings.HasPrefix(strings.TrimPrefix(route, "/ws"), "/servers/{name}") {
					continue
				}
				required := []string{"query cluster", "query namespace", "header X-Gameplane-Server-UID"}
				if strings.HasPrefix(route, "/ws/") {
					required = append(required, "query expectedUID")
				}
				for _, key := range required {
					if params[key] == nil {
						t.Errorf("%s %s omitted %s", method, route, key)
					}
				}
			}
		}
	})
	t.Run("settings revisions", func(t *testing.T) {
		const header = "X-Gameplane-Settings-Revision"
		for _, suffix := range []string{"", "/settings/{section}", ":tunnel-credentials"} {
			path := contractAt(t, paths, "/servers/{name}"+suffix)
			methods := []string{"put"}
			if suffix == ":tunnel-credentials" {
				methods = append(methods, "delete")
			} else {
				contractAt(t, path, "get", "responses", "200", "headers", header, "schema")
			}
			if suffix == "" {
				contractAt(t, path, "put", "responses", "200", "headers", header, "schema")
			}
			for _, method := range methods {
				op := contractAt(t, path, method)
				proof := contractParameters(t, doc, path, op)["header "+header]
				if proof == nil || proof["required"] == true {
					t.Errorf("%s %s lacks optional revision proof", method, suffix)
				}
				contractAt(t, op, "responses", "409")
			}
		}
	})
	t.Run("capture selection", func(t *testing.T) {
		for _, suffix := range []string{":capture", ":capture-file", ":capture-stop"} {
			path := contractAt(t, paths, "/servers/{name}"+suffix)
			params := contractParameters(t, doc, path)
			if pin := params["header X-Gameplane-Capture-UID"]; pin == nil || pin["required"] == true {
				t.Fatalf("%s must accept an optional capture UID", suffix)
			}
		}
		capture := contractAt(t, doc, "components", "schemas", "NetworkCapture")
		if !slices.Contains(contractList(t, capture, "required"), any("uid")) {
			t.Fatal("capture response omitted its UID")
		}
		list := contractAt(t, paths, "/servers/{name}:captures", "get", "responses", "200", "content", "application/json", "schema", "properties", "captures", "items")
		if list["$ref"] != "#/components/schemas/NetworkCapture" {
			t.Fatal("history rows lack the reviewed identity contract")
		}
	})
	t.Run("registration and policy versions", func(t *testing.T) {
		for _, route := range []string{"/clusters/{name}", "/clusters/{name}/gateway", "/clusters/{name}/kubeconfig", "/cluster/kubeconfig", "/cluster/nodes:join", "/security-settings"} {
			path := contractAt(t, paths, route)
			name, stale := "X-Gameplane-Registration-UID", "409"
			if route == "/security-settings" {
				name, stale = "X-Gameplane-Policy-Version", "412"
			}
			for _, method := range []string{"get", "put", "post", "delete"} {
				if path[method] == nil {
					continue
				}
				op := contractAt(t, path, method)
				header := contractParameters(t, doc, path, op)["header "+name]
				if header == nil || header["required"] == true {
					t.Errorf("%s %s missing optional %s", method, route, name)
				}
				contractAt(t, op, "responses", stale)
			}
		}
		contractAt(t, doc, "components", "schemas", "RootPolicy", "properties", "policyVersion")
		props := contractAt(t, paths, "/clusters", "get", "responses", "200", "content", "application/json", "schema", "properties")
		contractAt(t, props, "canRegister")
		for _, field := range []string{"registrationUID", "registrationActions", "clusterOps", "canViewInventory", "canViewHealth", "canReadSftp"} {
			contractAt(t, props, "items", "items", "properties", field)
		}
		contractAt(t, paths, "/servers/{name}", "put", "responses", "409")
	})
	t.Run("quick actions", func(t *testing.T) {
		checkQuickActionContract(t, doc, paths)
	})
	t.Run("invitations", func(t *testing.T) {
		checkInvitationContract(t, doc, paths)
	})
}

func checkQuickActionContract(t *testing.T, doc, paths contractObject) {
	t.Helper()
	schemas := contractAt(t, doc, "components", "schemas")
	response := func(route, method string) contractObject {
		t.Helper()
		return contractAt(t, paths, route, method, "responses", "200", "content", "application/json", "schema")
	}
	const templates = "/access/templates/{template}"
	const ref = "#/components/schemas/"
	read := response(templates, "get")
	for field, schema := range map[string]string{"candidate": "TemplateCandidate", "policy": "TemplatePublication"} {
		if !slices.Contains(contractList(t, read, "required"), any(field)) ||
			contractAt(t, read, "properties", field)["$ref"] != ref+schema {
			t.Fatalf("template response lacks %s", schema)
		}
	}
	candidate := contractAt(t, schemas, "TemplateCandidate")
	choices := contractAt(t, candidate, "properties", "quickActions")
	if choices["type"] != "array" || slices.Contains(contractList(t, candidate, "required"), any("quickActions")) {
		t.Fatal("installed suggestions must be optional and separate from declared permissions")
	}
	parts := contractList(t, contractAt(t, choices, "items"), "allOf")
	if len(parts) != 2 {
		t.Fatal("incomplete quick action definition")
	}
	meta, _ := parts[0].(contractObject)
	choice, _ := parts[1].(contractObject)
	fields := contractAt(t, choice, "properties")
	pattern, _ := contractAt(t, fields, "id")["pattern"].(string)
	valid, err := regexp.Compile(pattern)
	if err != nil || !valid.MatchString(sa.QuickActionID("save-world")) || valid.MatchString("save-world") ||
		meta["$ref"] != ref+"TemplatePermissionDefinition" || contractAt(t, fields, "action")["const"] != "actions.run" ||
		!slices.Contains(contractList(t, contractAt(t, fields, "selector"), "required"), any("actionId")) {
		t.Fatal("quick action requires a reserved permission ID and exact command selector")
	}
	if response(templates+"/preview", "post")["$ref"] != ref+"TemplatePolicyImpact" {
		t.Fatal("template preview omits the selected command and approval epochs")
	}
	for _, op := range []contractObject{contractAt(t, paths, templates, "put"), contractAt(t, paths, templates+"/preview", "post")} {
		contractAt(t, op, "responses", "400")
		contractAt(t, op, "responses", "409")
	}
	actions := contractAt(t, response("/servers/{name}/template", "get"), "properties", "spec", "properties", "capabilities", "properties", "actions", "items", "properties")
	hint := contractAt(t, actions, "consoleShortcut")
	if hint["readOnly"] != true || hint["const"] != true || contractAt(t, actions, "moderation")["readOnly"] != true {
		t.Fatal("the server supplies the console and moderation hints")
	}
	const run = "/servers/{name}/actions/run"
	op := contractAt(t, paths, run, "post")
	params := contractAt(t, op, "requestBody", "content", "application/json", "schema", "properties", "params")
	reply := response(run, "post")
	if contractAt(t, params, "additionalProperties")["type"] != "string" ||
		contractAt(t, reply, "properties", "ok")["const"] != true || !slices.Equal(contractList(t, reply, "required"), []any{"ok"}) ||
		contractAt(t, reply, "properties", "raw")["type"] != "string" {
		t.Fatal("command parameters must be strings and success must allow an empty acknowledgement or live output")
	}
	contractAt(t, op, "responses", "502")
}

func checkInvitationContract(t *testing.T, doc, paths contractObject) {
	schemas := contractAt(t, doc, "components", "schemas")
	account := contractAt(t, schemas, "MemberChange", "properties", "newAccount")
	role := contractAt(t, account, "properties", "role")
	if !slices.Contains(contractList(t, account, "required"), any("role")) || role["const"] != assignedServersOnly {
		t.Fatal("single-server account creation must require an explicit Assigned servers only role")
	}
	if !slices.Contains(contractList(t, contractAt(t, schemas, "ManualAccount"), "required"), any("role")) {
		t.Fatal("ordinary invitations must require a panel role")
	}
	targets := contractAt(t, schemas, "Invitation", "properties", "targets")
	if targets["minItems"] != float64(1) || targets["maxItems"] != float64(64) {
		t.Fatal("invalid bounds for multi-server invitations")
	}
	for _, field := range []string{"cluster", "namespace", "name", "uid"} {
		if !slices.Contains(contractList(t, contractAt(t, targets, "items"), "required"), any(field)) {
			t.Errorf("invitation target missing %s", field)
		}
	}
	const member = "/servers/{name}/access/members"
	for _, route := range []string{"/users", "/users/invitations", member, "/users/{id}/invitation", member + "/{user}/invitation"} {
		schema := contractAt(t, paths, route, "post", "responses", "200", "content", "application/json", "schema")
		if route == "/users" {
			if schema["$ref"] != "#/components/schemas/AccountResponse" {
				t.Fatalf("%s lost its account response", route)
			}
			schema = contractAt(t, schemas, "AccountResponse")
		}
		if !strings.HasSuffix(route, "/invitation") {
			schema = contractAt(t, schema, "properties", "account")
		}
		if schema["$ref"] != "#/components/schemas/MemberEnrollment" {
			t.Errorf("%s must describe the current setup result", route)
		}
	}
	enrollment := contractAt(t, schemas, "MemberEnrollment", "properties")
	if contractAt(t, enrollment, "setupUrl")["format"] != "uri" {
		t.Fatal("manual setup link missing")
	}
	states := contractList(t, contractAt(t, enrollment, "status"), "enum")
	for _, status := range []string{"pending", "manual", "emailed", "emailFailed", "sending"} {
		if !slices.Contains(states, any(status)) {
			t.Errorf("missing setup status %s", status)
		}
	}
	accept := contractAt(t, paths, "/auth/accept-invitation", "post")
	contractAt(t, accept, "responses", "204")
	fields := contractAt(t, accept, "requestBody", "content", "application/json", "schema")
	for _, name := range []string{"token", "password"} {
		if !slices.Contains(contractList(t, fields, "required"), any(name)) || contractAt(t, fields, "properties", name)["writeOnly"] != true {
			t.Errorf("setup must require a write-only %s", name)
		}
	}
}
