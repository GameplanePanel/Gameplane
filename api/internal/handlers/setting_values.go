package handlers

import (
	"net/netip"
	"strings"
	"unicode/utf8"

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
	case "idle.afterMinutes":
		return value == nil || settingInteger(value, 5, 1440)
	case "idle.wakeWindows":
		return value == nil || settingStrings(value, 8, func(expr string) bool { return len(expr) <= 64 && validBackupSchedule(expr) })
	}
	return false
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

func validNetworkingSetting(field string, value any) bool {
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
	case "address":
		// Parsing the selected address is expressly deferred to the controller.
		return value == nil || text && utf8.RuneCountInString(s) <= 45
	case "dns.publish", "tunnel.enabled":
		_, ok := value.(bool)
		return value == nil || ok
	case "dns.publicMappings", "portOverrides":
		return value == nil || validPublishedPorts(field, value)
	case "tunnel.provider":
		return value == nil || s == "frp" || s == "tailscale" || s == "playit"
	case "tunnel.frp.serverAddr":
		if value == nil {
			return true
		}
		addr, err := netip.ParseAddr(s)
		return text && len(s) <= 253 && (err == nil && addr.Zone() == "" || dnsName(strings.ToLower(strings.TrimSuffix(s, "."))))
	case "tunnel.frp.serverPort":
		return value == nil || settingInteger(value, 1, 65535)
	case "tunnel.tailscale.hostname":
		return value == nil || text && (s == "" || len(validation.IsDNS1123Label(s)) == 0)
	case "tunnel.tailscale.tags":
		return value == nil || settingStrings(value, 8, nil)
	case "tunnel.playit.tunnelName":
		return value == nil || text && utf8.RuneCountInString(s) <= 63
	}
	return false
}

func validPublishedPorts(field string, value any) bool {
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
		if name == "" || names[name] {
			return false
		}
		names[name] = true
		if dns {
			address, _ := row["address"].(string)
			if len(row) != 3 || address == "" || utf8.RuneCountInString(address) > 253 || !settingInteger(row["publicPort"], 1, 65535) {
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
	return true
}
