package validator

import (
	"fmt"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/GameplanePanel/gameplane/gp-module/internal/common"
)

// maxSRVEntries mirrors the GameTemplate CRD MaxItems on spec.srv (spec 046).
const maxSRVEntries = 8

// maxSRVValue is the largest SRV priority or weight the CRD accepts.
const maxSRVValue = 65535

// srvPort is one spec.ports entry as spec.srv sees it.
type srvPort struct {
	// protocol is the lower-case transport, TCP when the entry declares none.
	protocol   string
	advertised bool
}

// srvPorts maps every named spec.ports entry to its protocol and advertise
// state. It follows the operator's notion of an advertised port: advertise
// defaults to true, and only an explicit false takes a port out of the set.
func srvPorts(node *yaml.Node) map[string]srvPort {
	ports := make(map[string]srvPort)
	portsNode := common.FindNode(node, "spec.ports")
	if portsNode == nil || portsNode.Kind != yaml.SequenceNode {
		return ports
	}
	for _, pNode := range portsNode.Content {
		if pNode.Kind != yaml.MappingNode {
			continue
		}
		nameNode := common.FindNode(pNode, "name")
		if nameNode == nil || nameNode.Value == "" {
			continue
		}
		proto := "tcp"
		if protoNode := common.FindNode(pNode, "protocol"); protoNode != nil && protoNode.Value != "" {
			proto = strings.ToLower(protoNode.Value)
		}
		ports[nameNode.Value] = srvPort{protocol: proto, advertised: portAdvertised(pNode)}
	}
	return ports
}

// portAdvertised reports whether a spec.ports entry is advertised. The field
// defaults to true (GamePort.Advertise), so only an explicit false opts out.
func portAdvertised(pNode *yaml.Node) bool {
	adv := common.FindNode(pNode, "advertise")
	if !hasYAMLValue(adv) {
		return true
	}
	var on bool
	if err := adv.Decode(&on); err != nil {
		return false
	}
	return on
}

// isRFC6335ServiceName reports whether name is an RFC 6335 service name: 1 to
// 15 lower-case letters, digits and hyphens, at least one letter, no hyphen at
// either end and no two hyphens in a row.
func isRFC6335ServiceName(name string) bool {
	if len(name) < 1 || len(name) > 15 || strings.Contains(name, "--") ||
		strings.HasPrefix(name, "-") || strings.HasSuffix(name, "-") {
		return false
	}
	letter := false
	for _, c := range name {
		switch {
		case c >= 'a' && c <= 'z':
			letter = true
		case c >= '0' && c <= '9', c == '-':
		default:
			return false
		}
	}
	return letter
}

// srvFinding builds a template.yaml error for a spec.srv entry.
func srvFinding(n *yaml.Node, field, message, remediation string) Finding {
	return Finding{
		Level:       SeverityError,
		RuleID:      RuleTemplateSchemaViolation,
		File:        "template.yaml",
		Line:        n.Line,
		Column:      n.Column,
		Field:       field,
		Message:     message,
		Remediation: remediation,
	}
}

// validateSRV checks spec.srv (spec 046). Each entry needs an RFC 6335 service
// name, a tcp or udp protocol, a port name that is advertised in spec.ports
// with the same protocol, and priority and weight within 0-65535. A
// service and protocol pair may appear once, and the list holds at most eight
// entries. The operator repeats the port checks at publish time, so a
// template that passes here still reports a missing port in status.dns.
func validateSRV(node *yaml.Node) []Finding {
	srvNode := common.FindNode(node, "spec.srv")
	if srvNode == nil || srvNode.Kind != yaml.SequenceNode {
		return nil
	}

	var findings []Finding
	if len(srvNode.Content) > maxSRVEntries {
		findings = append(findings, srvFinding(srvNode, "spec.srv",
			fmt.Sprintf("spec.srv has %d entries; the limit is %d", len(srvNode.Content), maxSRVEntries),
			fmt.Sprintf("Remove entries until spec.srv has at most %d.", maxSRVEntries)))
	}

	ports := srvPorts(node)
	type srvKey struct {
		service  string
		protocol string
	}
	seen := make(map[srvKey]int)

	for i, item := range srvNode.Content {
		if item.Kind != yaml.MappingNode {
			findings = append(findings, srvFinding(item, fmt.Sprintf("spec.srv[%d]", i),
				fmt.Sprintf("srv entry %d must be a mapping with service, protocol and port", i),
				"Declare the entry with service, protocol and port keys."))
			continue
		}

		// at returns the node of one key for a line and column, or the entry itself.
		at := func(key string) *yaml.Node {
			if n := common.FindNode(item, key); n != nil {
				return n
			}
			return item
		}
		value := func(key string) string {
			if n := common.FindNode(item, key); n != nil {
				return n.Value
			}
			return ""
		}
		service := value("service")
		protocol := value("protocol")
		port := value("port")

		if !isRFC6335ServiceName(service) {
			findings = append(findings, srvFinding(at("service"), fmt.Sprintf("spec.srv[%d].service", i),
				fmt.Sprintf("srv entry %d: service %q is not a valid RFC 6335 service name", i, service),
				"Use 1 to 15 lowercase letters, digits and hyphens, with at least one letter and no leading, trailing or doubled hyphen (for example \"minecraft\")."))
		}

		if protocol != "tcp" && protocol != "udp" {
			findings = append(findings, srvFinding(at("protocol"), fmt.Sprintf("spec.srv[%d].protocol", i),
				fmt.Sprintf("srv entry %d: protocol %q is invalid (must be tcp or udp)", i, protocol),
				"Change protocol to tcp or udp."))
		}

		if p, ok := ports[port]; !ok {
			findings = append(findings, srvFinding(at("port"), fmt.Sprintf("spec.srv[%d].port", i),
				fmt.Sprintf("srv entry %d: port %q is not a named spec.ports entry", i, port),
				"Set port to the name of an entry in spec.ports that the SRV record should point at."))
		} else if !p.advertised {
			findings = append(findings, srvFinding(at("port"), fmt.Sprintf("spec.srv[%d].port", i),
				fmt.Sprintf("srv entry %d: port %q is not advertised (advertise is false)", i, port),
				"Point port at an advertised spec.ports entry, or remove advertise: false from that port."))
		} else if (protocol == "tcp" || protocol == "udp") && protocol != p.protocol {
			findings = append(findings, srvFinding(at("protocol"), fmt.Sprintf("spec.srv[%d].protocol", i),
				fmt.Sprintf("srv entry %d: protocol %q does not match port %q, which is %s", i, protocol, port, strings.ToUpper(p.protocol)),
				"Set protocol to the protocol of the port it names, or point port at a port of that protocol."))
		}

		key := srvKey{service: service, protocol: protocol}
		if prev, ok := seen[key]; ok {
			findings = append(findings, srvFinding(item, fmt.Sprintf("spec.srv[%d]", i),
				fmt.Sprintf("srv entry %d repeats service %q with protocol %q (already declared on entry %d)", i, service, protocol, prev),
				"Give each service and protocol pair one entry, or change the service name."))
		} else {
			seen[key] = i
		}

		for _, field := range []string{"priority", "weight"} {
			n := common.FindNode(item, field)
			if !hasYAMLValue(n) {
				continue
			}
			v, err := strconv.Atoi(n.Value)
			if err != nil || v < 0 || v > maxSRVValue {
				findings = append(findings, srvFinding(n, fmt.Sprintf("spec.srv[%d].%s", i, field),
					fmt.Sprintf("srv entry %d: %s %q must be an integer between 0 and %d", i, field, n.Value, maxSRVValue),
					fmt.Sprintf("Set %s to an integer between 0 and %d.", field, maxSRVValue)))
			}
		}
	}

	return findings
}
