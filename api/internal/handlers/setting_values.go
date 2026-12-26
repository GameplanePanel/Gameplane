package handlers

import (
	"crypto/x509"
	"encoding/pem"
	"net/netip"
	"regexp"
	"strings"
	"unicode/utf8"

	"k8s.io/apimachinery/pkg/api/validate/content"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"
)

// Static controls must be checked before forwarding their values to the
// unstructured client. A nil value removes the override instead.
func settingInteger(value any, low, high int64) bool {
	switch n := value.(type) {
	case int64:
		return low <= n && n <= high
	case float64:
		return float64(low) <= n && n <= float64(high) && float64(int64(n)) == n
	}
	return false
}

func settingStrings(value any, limit int, valid func(string) bool) bool {
	items, ok := value.([]any)
	if !ok || len(items) > limit {
		return false
	}
	for _, item := range items {
		s, ok := item.(string)
		if !ok || valid != nil && !valid(s) {
			return false
		}
	}
	return true
}

func validLifecycleSetting(field string, value any) bool {
	switch field {
	case "suspend", "idle.enabled", "idle.wakeOnConnect":
		_, ok := value.(bool)
		return value == nil || ok
	case "stopGracePeriodSeconds":
		return value == nil || settingInteger(value, 0, 600)
	case "terminationGracePeriodSeconds":
		return value == nil || settingInteger(value, 1, 600)
	case "idle.afterMinutes":
		return value == nil || settingInteger(value, 5, 1440)
	case "idle.wakeWindows":
		return value == nil || settingStrings(value, 8, func(expr string) bool { return len(expr) <= 64 && validBackupSchedule(expr) })
	}
	return false
}

var templateRevisionDigest = regexp.MustCompile("^[a-f0-9]{64}$")

func validTemplateRollout(value any) bool {
	if value == nil {
		return true
	}
	fields, ok := value.(map[string]any)
	if !ok {
		return false
	}
	for name, raw := range fields {
		text, ok := raw.(string)
		if !ok {
			return false
		}
		switch name {
		case "policy":
			if text != "Automatic" && text != "OnRequest" {
				return false
			}
		case "requestedRevision":
			if !templateRevisionDigest.MatchString(text) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// A new panel request authorizes only the installed revision just reviewed.
// Unrelated saves may retain a previously requested (now older) revision.
func validRolloutChange(gs *unstructured.Unstructured, value any) bool {
	if !validTemplateRollout(value) {
		return false
	}
	fields, _ := value.(map[string]any)
	requested, ok := fields["requestedRevision"].(string)
	return !ok || fields["policy"] == "OnRequest" && requested == strAt(gs, "status", "templateRevision", "desired")
}

func tunnelRecipientField(field string) bool {
	switch field {
	case "tunnel.provider", "tunnel.frp.serverAddr", "tunnel.frp.serverPort", "tunnel.frp.caCertificate":
		return true
	}
	return false
}

func validSavedRelayTrust(gs *unstructured.Unstructured) bool {
	value, _, err := unstructured.NestedFieldNoCopy(gs.Object, fieldPath("networking", "tunnel.frp.caCertificate")...)
	return err == nil && validNetworkingSetting(nil, "tunnel.frp.caCertificate", value)
}

// Creations, clones and new CSI targets do not pass through a settings
// diff. Reject malformed overrides there as well as in the field editors.
func validInitialOverrides(gs *unstructured.Unstructured) bool {
	seconds, _, err := unstructured.NestedFieldNoCopy(gs.Object, "spec", "terminationGracePeriodSeconds")
	if err != nil || !validLifecycleSetting("terminationGracePeriodSeconds", seconds) {
		return false
	}
	rollout, _, err := unstructured.NestedFieldNoCopy(gs.Object, "spec", "templateRollout")
	if err != nil || !validTemplateRollout(rollout) {
		return false
	}
	class, _, err := unstructured.NestedFieldNoCopy(gs.Object, "spec", "networking", "loadBalancerClass")
	return err == nil && validNetworkingSetting(nil, "loadBalancerClass", class) && validSavedRelayTrust(gs)
}

func tunnelRecipientEditable(gs *unstructured.Unstructured) bool {
	_, bound, err := unstructured.NestedFieldNoCopy(gs.Object, "spec", "networking", "tunnel", "credentialsSecretRef")
	enabled, _, switchErr := unstructured.NestedBool(gs.Object, "spec", "networking", "tunnel", "enabled")
	return err == nil && !bound && switchErr == nil && !enabled
}

// Only public certificate blocks may cross the settings boundary. pem.Decode
// skips leading garbage, so check each block and all trailing data explicitly.
func validRelayCertificates(value string) bool {
	if len(value) > 16384 || strings.Contains(value, "PRIVATE KEY") {
		return false
	}
	const begin = "-----BEGIN CERTIFICATE-----"
	const end = "-----END CERTIFICATE-----"
	text := strings.TrimSpace(value)
	for {
		chunk, tail, found := strings.Cut(text, end)
		if !found || !strings.HasPrefix(chunk, begin) || strings.Count(chunk, "-----BEGIN ") != 1 {
			return false
		}
		block, rest := pem.Decode([]byte(chunk + end))
		if block == nil || block.Type != "CERTIFICATE" || len(block.Headers) > 0 || len(rest) != 0 {
			return false
		}
		if _, err := x509.ParseCertificate(block.Bytes); err != nil {
			return false
		}
		text = strings.TrimSpace(tail)
		if text == "" {
			return true
		}
	}
}

func placementMatchesTemplate(tmpl *unstructured.Unstructured, field string, value any) bool {
	if !validPlacementSetting(field, value) {
		return false
	}
	if tmpl == nil || field != "nodeSelector" || value == nil {
		return true
	}
	required, _, err := unstructured.NestedString(tmpl.Object, "spec", "requiredNodeArchitecture")
	if err != nil {
		return false
	}
	labels, ok := value.(map[string]any)
	architecture, selected := labels["kubernetes.io/arch"]
	return ok && (!selected || required == "" || architecture == required)
}

func dnsName(value string) bool {
	if len(validation.IsDNS1123Subdomain(value)) != 0 {
		return false
	}
	for _, part := range strings.Split(value, ".") {
		if len(part) > 63 {
			return false
		}
	}
	return true
}

// The tunnel agent splits a comma-delimited environment variable. Accept
// exactly one tag per API entry so a row cannot inject additional tags.
var tailnetTag = regexp.MustCompile(`^(tag:)?[A-Za-z][A-Za-z0-9-]*$`)

func networkDestination(s string, frp bool) bool {
	if len(s) > 253 || len(s) != utf8.RuneCountInString(s) {
		return false
	}
	if addr, err := netip.ParseAddr(s); err == nil {
		if addr.Zone() != "" {
			return false
		}
		// Mirror frpLiteralServerCIDR, including IPv4-mapped IPv6. A
		// private relay on the LAN is a supported target.
		ip := addr.Unmap()
		return !frp || !ip.IsLoopback() && !ip.IsLinkLocalUnicast() && !ip.IsUnspecified() && !ip.IsMulticast()
	}
	return dnsName(strings.ToLower(strings.TrimSuffix(s, ".")))
}

func validNetworkingSetting(tmpl *unstructured.Unstructured, field string, value any) bool {
	s, text := value.(string)
	switch field {
	case "hostname":
		return value == nil || text && dnsName(s)
	case "expose":
		return value == nil || s == "ClusterIP" || s == "NodePort" || s == "LoadBalancer" || s == "Hostport"
	case "sourceRanges":
		return value == nil || settingStrings(value, 20, func(cidr string) bool { _, err := netip.ParsePrefix(cidr); return err == nil })
	case "addressPool":
		return value == nil || text && len(s) <= 63 && dnsName(s)
	case "loadBalancerClass":
		return value == nil || text && len(s) <= 317 && len(content.IsLabelKey(s)) == 0
	case "address":
		_, err := netip.ParseAddr(s)
		return value == nil || text && (s == "" || err == nil && utf8.RuneCountInString(s) <= 45)
	case "dns.publish", "tunnel.enabled":
		_, ok := value.(bool)
		return value == nil || ok
	case "dns.publicMappings", "portOverrides":
		return value == nil || validPublishedPorts(tmpl, field, value)
	case "tunnel.provider":
		return value == nil || s == "frp" || s == "tailscale" || s == "playit"
	case "tunnel.frp.serverAddr":
		return value == nil || text && networkDestination(s, true)
	case "tunnel.frp.caCertificate":
		return value == nil || text && validRelayCertificates(s)
	case "tunnel.frp.serverPort":
		return value == nil || settingInteger(value, 1, 65535)
	case "tunnel.tailscale.hostname":
		return value == nil || text && (s == "" || len(validation.IsDNS1123Label(s)) == 0)
	case "tunnel.tailscale.tags":
		return value == nil || settingStrings(value, 8, func(tag string) bool {
			return tailnetTag.MatchString(strings.TrimSpace(tag))
		})
	case "tunnel.playit.tunnelName":
		return value == nil || text && utf8.RuneCountInString(s) <= 63
	}
	return false
}

func validPublishedPorts(tmpl *unstructured.Unstructured, field string, value any) bool {
	rows, ok := value.([]any)
	dns := field == "dns.publicMappings"
	if !ok || dns && len(rows) > 16 {
		return false
	}
	names := map[string]bool{}
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		key := "name"
		if dns {
			key = "port"
		}
		name, _ := row[key].(string)
		if len(validation.IsDNS1123Label(name)) != 0 || names[name] {
			return false
		}
		names[name] = true
		if dns {
			address, _ := row["address"].(string)
			if len(row) != 3 || !networkDestination(address, false) || !settingInteger(row["publicPort"], 1, 65535) {
				return false
			}
			continue
		}
		for id, v := range row {
			switch id {
			case "name":
			case "servicePort":
				if !settingInteger(v, 1, 65535) {
					return false
				}
			case "nodePort":
				if !settingInteger(v, 30000, 32767) {
					return false
				}
			default:
				return false
			}
		}
	}
	return len(names) == 0 || advertisedPorts(tmpl, names)
}
