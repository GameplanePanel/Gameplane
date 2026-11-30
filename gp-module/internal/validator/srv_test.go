package validator

import (
	"fmt"
	"strings"
	"testing"
)

// srvPortsAdvertised declares a TCP game port, an unadvertised UDP query port
// and a TCP port with no protocol, which defaults to TCP.
const srvPortsAdvertised = `  ports:
    - name: game
      containerPort: 25565
      protocol: TCP
    - name: query
      containerPort: 25565
      protocol: UDP
      advertise: false
    - name: bare
      containerPort: 25566
`

// srvFilesFor builds an in-memory module whose template has the given spec.ports
// and spec.srv blocks, both written as YAML fragments.
func srvFilesFor(ports, srv string) map[string][]byte {
	return map[string][]byte{
		"module.yaml": []byte(`apiVersion: gameplane.local/module/v1
name: srv-test
displayName: SRV Test
version: 1.0.0
game: minecraft-java
summary: SRV validation fixture
`),
		"template.yaml": []byte(`apiVersion: gameplane.io/v1alpha1
kind: GameTemplate
metadata:
  name: srv-test
spec:
  game: minecraft-java
  displayName: SRV Test
  version: 1.0.0
  image: "ghcr.io/example/game@sha256:ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
` + ports + srv),
		"README.md": []byte("# SRV test\n"),
	}
}

// srvFindingsFor returns the findings whose field is under spec.srv.
func srvFindingsFor(t *testing.T, ports, srv string) []Finding {
	t.Helper()
	report, err := ValidateFiles("srv-test", srvFilesFor(ports, srv), ValidateOptions{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var out []Finding
	for _, f := range report.Findings {
		if strings.HasPrefix(f.Field, "spec.srv") {
			out = append(out, f)
		}
	}
	return out
}

func TestValidate_SRV(t *testing.T) {
	// manySRV builds n valid entries with distinct service names.
	manySRV := func(n int) string {
		var b strings.Builder
		b.WriteString("  srv:\n")
		for i := range n {
			fmt.Fprintf(&b, "    - service: svc%d\n      protocol: tcp\n      port: game\n", i)
		}
		return b.String()
	}

	tests := []struct {
		name  string
		ports string
		srv   string
		field string // Field of the single expected finding; empty means no finding
		msg   string // substring the finding's message must contain
	}{
		{
			name:  "valid declaration",
			ports: srvPortsAdvertised,
			srv: `  srv:
    - service: minecraft
      protocol: tcp
      port: game
`,
		},
		{
			name:  "valid priority and weight at the bounds",
			ports: srvPortsAdvertised,
			srv: `  srv:
    - service: minecraft
      protocol: tcp
      port: game
      priority: 0
      weight: 65535
`,
		},
		{
			name:  "port without protocol defaults to tcp",
			ports: srvPortsAdvertised,
			srv: `  srv:
    - service: minecraft
      protocol: tcp
      port: bare
`,
		},
		{
			name:  "service with uppercase letters",
			ports: srvPortsAdvertised,
			srv: `  srv:
    - service: Minecraft
      protocol: tcp
      port: game
`,
			field: "spec.srv[0].service",
			msg:   "RFC 6335",
		},
		{
			name:  "service with double hyphen",
			ports: srvPortsAdvertised,
			srv: `  srv:
    - service: mc--java
      protocol: tcp
      port: game
`,
			field: "spec.srv[0].service",
			msg:   "RFC 6335",
		},
		{
			name:  "service with leading hyphen",
			ports: srvPortsAdvertised,
			srv: `  srv:
    - service: -mc
      protocol: tcp
      port: game
`,
			field: "spec.srv[0].service",
			msg:   "RFC 6335",
		},
		{
			name:  "service with no letter",
			ports: srvPortsAdvertised,
			srv: `  srv:
    - service: "1234"
      protocol: tcp
      port: game
`,
			field: "spec.srv[0].service",
			msg:   "RFC 6335",
		},
		{
			name:  "service longer than 15 characters",
			ports: srvPortsAdvertised,
			srv: `  srv:
    - service: abcdefghijklmnop
      protocol: tcp
      port: game
`,
			field: "spec.srv[0].service",
			msg:   "RFC 6335",
		},
		{
			name:  "protocol not tcp or udp",
			ports: srvPortsAdvertised,
			srv: `  srv:
    - service: minecraft
      protocol: sctp
      port: game
`,
			field: "spec.srv[0].protocol",
			msg:   "must be tcp or udp",
		},
		{
			name:  "port names no spec.ports entry",
			ports: srvPortsAdvertised,
			srv: `  srv:
    - service: minecraft
      protocol: tcp
      port: nope
`,
			field: "spec.srv[0].port",
			msg:   `"nope"`,
		},
		{
			name:  "port is not advertised",
			ports: srvPortsAdvertised,
			srv: `  srv:
    - service: minecraft
      protocol: udp
      port: query
`,
			field: "spec.srv[0].port",
			msg:   "not advertised",
		},
		{
			name:  "protocol differs from the port's protocol",
			ports: srvPortsAdvertised,
			srv: `  srv:
    - service: minecraft
      protocol: udp
      port: game
`,
			field: "spec.srv[0].protocol",
			msg:   "does not match",
		},
		{
			name:  "duplicate service and protocol pair",
			ports: srvPortsAdvertised,
			srv: `  srv:
    - service: minecraft
      protocol: tcp
      port: game
    - service: minecraft
      protocol: tcp
      port: bare
`,
			field: "spec.srv[1]",
			msg:   "srv entry 1",
		},
		{
			name:  "more than eight entries",
			ports: srvPortsAdvertised,
			srv:   manySRV(9),
			field: "spec.srv",
			msg:   "9 entries",
		},
		{
			name:  "priority above 65535",
			ports: srvPortsAdvertised,
			srv: `  srv:
    - service: minecraft
      protocol: tcp
      port: game
      priority: 65536
`,
			field: "spec.srv[0].priority",
			msg:   "between 0 and 65535",
		},
		{
			name:  "negative weight",
			ports: srvPortsAdvertised,
			srv: `  srv:
    - service: minecraft
      protocol: tcp
      port: game
      weight: -1
`,
			field: "spec.srv[0].weight",
			msg:   "between 0 and 65535",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := srvFindingsFor(t, tc.ports, tc.srv)
			if tc.field == "" {
				if len(got) != 0 {
					t.Fatalf("expected no spec.srv findings, got %+v", got)
				}
				return
			}
			if len(got) != 1 {
				t.Fatalf("expected 1 spec.srv finding, got %d: %+v", len(got), got)
			}
			f := got[0]
			if f.RuleID != RuleTemplateSchemaViolation || f.Level != SeverityError || f.File != "template.yaml" {
				t.Errorf("unexpected rule, level or file: %+v", f)
			}
			if f.Field != tc.field {
				t.Errorf("expected field %q, got %q", tc.field, f.Field)
			}
			if !strings.Contains(f.Message, tc.msg) {
				t.Errorf("expected message to contain %q, got %q", tc.msg, f.Message)
			}
		})
	}
}
