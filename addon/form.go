package addon

import (
	"fmt"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Settings are the answers of the short form shown when an add-on is
// installed from the panel (spec 058, OD-6). A key is one of the Setting…
// constants, never a Helm value: SettingValues turns them into values.
type Settings map[string]string

// Keys of Settings. Each add-on accepts only its own.
const (
	SettingProviders           = "providers"
	SettingZoneServiceType     = "zoneServiceType"
	SettingServiceType         = "serviceType"
	SettingPublicAddress       = "publicAddress"
	SettingCollectorAddress    = "collectorAddress"
	SettingProtocol            = "protocol"
	SettingStorageSize         = "storageSize"
	SettingPrometheusNamespace = "prometheusNamespace"
	SettingReleaseLabel        = "releaseLabel"
	SettingStorageClass        = "storageClass"
)

// zoneProvider is the DNS provider that serves zones itself.
const zoneProvider = "zone"

// SettingError names the setting that was refused and why.
type SettingError struct {
	Setting string
	Reason  string
}

func (e *SettingError) Error() string {
	return fmt.Sprintf("setting %q: %s", e.Setting, e.Reason)
}

type setting struct {
	key      string
	required bool
	check    func(string) string
	// apply writes the checked answer into the Helm values.
	apply func(values map[string]any, answer string)
}

var (
	hostPattern       = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)
	sizePattern       = regexp.MustCompile(`^[1-9][0-9]{0,5}(Mi|Gi|Ti|M|G|T)$`)
	labelPattern      = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9_.-]{0,61}[A-Za-z0-9])?$`)
	namespacePattern  = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	objectNamePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$`)

	dnsProviders = []string{"cloudflare", "ovh", "hetzner", "rfc2136", zoneProvider}
)

var forms = map[Name][]setting{
	DNS: {
		{key: SettingProviders, required: true, check: checkProviders, apply: func(v map[string]any, a string) {
			for _, p := range strings.Split(a, ",") {
				setValue(v, true, "managers", p, "enabled")
			}
		}},
		{key: SettingZoneServiceType, check: oneOf("LoadBalancer", "NodePort"), apply: at("managers", zoneProvider, "serviceType")},
	},
	SFTP: {
		{key: SettingServiceType, check: oneOf("ClusterIP", "LoadBalancer", "NodePort"), apply: at("serviceType")},
		{key: SettingPublicAddress, check: checkAddress(false), apply: func(v map[string]any, a string) {
			setValue(v, BracketIPv6(a), "publicAddress")
		}},
	},
	MCPServer: {},
	AuditSyslogBridge: {
		{key: SettingCollectorAddress, required: true, check: checkAddress(true), apply: at("syslog", "addr")},
		{key: SettingProtocol, check: oneOf("tcp", "tls", "udp"), apply: func(v map[string]any, a string) {
			network := a
			if a == "tls" {
				network = "tcp"
			}
			setValue(v, network, "syslog", "network")
			setValue(v, a == "tls", "syslog", "tls")
		}},
	},
	TelemetryReceiver: {
		{key: SettingStorageSize, check: matches(sizePattern, "must be a size such as 1Gi"), apply: at("persistence", "size")},
	},
	Monitoring: {
		{key: SettingPrometheusNamespace, required: true, check: matches(namespacePattern, "must be the name of a namespace"), apply: func(v map[string]any, a string) {
			setValue(v, map[string]any{"kubernetes.io/metadata.name": a}, "serviceMonitors", "scrapeNamespaceSelector", "matchLabels")
		}},
		{key: SettingReleaseLabel, check: matches(labelPattern, "must be a Kubernetes label value"), apply: func(v map[string]any, a string) {
			setValue(v, a, "serviceMonitors", "labels", "release")
			setValue(v, a, "rules", "labels", "release")
		}},
	},
	NodeDiagnostics: {
		{key: SettingStorageClass, check: matches(objectNamePattern, "must be the name of a storage class"), apply: at("storageClass")},
	},
}

// SettingValues checks the answers of an add-on's form and returns the Helm
// values they stand for. It refuses a setting the form does not have, so no
// caller can reach another value of the chart. An empty answer counts as not
// given. The API and the installer both call it (FR-034a, FR-035).
func SettingValues(n Name, settings Settings) (map[string]any, error) {
	form, ok := forms[n]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownName, n)
	}
	for key := range settings {
		if !slices.ContainsFunc(form, func(s setting) bool { return s.key == key }) {
			return nil, &SettingError{Setting: key, Reason: "is not a setting of " + ChartName(n)}
		}
	}
	values := map[string]any{}
	for _, s := range form {
		answer := settings[s.key]
		if answer == "" {
			if s.required {
				return nil, &SettingError{Setting: s.key, Reason: "is required"}
			}
			continue
		}
		if reason := s.check(answer); reason != "" {
			return nil, &SettingError{Setting: s.key, Reason: reason}
		}
		s.apply(values, answer)
	}
	return values, nil
}

func setValue(values map[string]any, value any, path ...string) {
	for _, key := range path[:len(path)-1] {
		next, ok := values[key].(map[string]any)
		if !ok {
			next = map[string]any{}
			values[key] = next
		}
		values = next
	}
	values[path[len(path)-1]] = value
}

func at(path ...string) func(map[string]any, string) {
	return func(v map[string]any, a string) { setValue(v, a, path...) }
}

func oneOf(options ...string) func(string) string {
	return func(a string) string {
		if slices.Contains(options, a) {
			return ""
		}
		return "must be one of " + strings.Join(options, ", ")
	}
}

func matches(pattern *regexp.Regexp, reason string) func(string) string {
	return func(a string) string {
		if pattern.MatchString(a) {
			return ""
		}
		return reason
	}
}

func checkProviders(a string) string {
	seen := map[string]bool{}
	for _, p := range strings.Split(a, ",") {
		if !slices.Contains(dnsProviders, p) {
			return "must list one or more of " + strings.Join(dnsProviders, ", ")
		}
		if seen[p] {
			return "lists " + p + " twice"
		}
		seen[p] = true
	}
	return ""
}

// checkAddress accepts host:port, and a bare host unless the port is needed.
func checkAddress(needPort bool) func(string) string {
	reason := "must be a host or host:port"
	if needPort {
		reason = "must be host:port"
	}
	return func(a string) string {
		if !needPort && (validHost(a) || isBracketedIPv6(a)) {
			return ""
		}
		host, port, err := net.SplitHostPort(a)
		if err != nil || !validHost(host) {
			return reason
		}
		if number, err := strconv.ParseUint(port, 10, 16); err != nil || number == 0 {
			return "must have a port from 1 to 65535"
		}
		return ""
	}
}

func validHost(host string) bool {
	if net.ParseIP(host) != nil {
		return true
	}
	// Digits and dots that are no IPv4 address are no name either.
	return hostPattern.MatchString(host) && strings.Trim(host, "0123456789.") != "" &&
		!slices.ContainsFunc(strings.Split(host, "."), func(label string) bool {
			return label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-'
		})
}

func isIPv6(a string) bool { return strings.Contains(a, ":") && net.ParseIP(a) != nil }

func isBracketedIPv6(a string) bool {
	return strings.HasPrefix(a, "[") && strings.HasSuffix(a, "]") && isIPv6(a[1:len(a)-1])
}

// BracketIPv6 writes a bare IPv6 address in brackets, the one form in which a
// port can follow it. Everything else stays as it is.
func BracketIPv6(a string) string {
	if isIPv6(a) {
		return "[" + a + "]"
	}
	return a
}
