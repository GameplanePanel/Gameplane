package addoninstall

import (
	"encoding/json"
	"fmt"
	"maps"

	"github.com/GameplanePanel/gameplane/addon"
)

// OldValues is what the main chart passes on of the settings an optional
// feature had before the split (spec 058, contracts/migration.md). The paths
// are the old ones. A block the user never set is empty, and the add-on's own
// default then applies.
type OldValues struct {
	Image struct {
		PullPolicy string            `json:"pullPolicy"`
		Digests    map[string]string `json:"digests"`
	} `json:"image"`
	DNS       map[string]any `json:"dns"`
	SFTP      map[string]any `json:"sftp"`
	MCPServer map[string]any `json:"mcpServer"`
	Webhook   struct {
		AuthSecretRef map[string]any `json:"authSecretRef"`
		SyslogBridge  map[string]any `json:"syslogBridge"`
	} `json:"webhook"`
	Telemetry struct {
		AuthSecretRef map[string]any `json:"authSecretRef"`
		Receiver      map[string]any `json:"receiver"`
	} `json:"telemetry"`
	ServiceMonitors   map[string]any `json:"serviceMonitors"`
	PrometheusRules   map[string]any `json:"prometheusRules"`
	GrafanaDashboards map[string]any `json:"grafanaDashboards"`
	NodeDiagnostics   map[string]any `json:"nodeDiagnostics"`
}

// ParseOldValues reads the JSON the main chart wrote.
func ParseOldValues(data []byte) (OldValues, error) {
	var old OldValues
	if err := json.Unmarshal(data, &old); err != nil {
		return OldValues{}, fmt.Errorf("decode the old settings: %w", err)
	}
	return old, nil
}

// images names the images whose pinned digest goes along with an add-on.
func images(n addon.Name) []string {
	switch n {
	case addon.DNS:
		return []string{"dns-hub", "dns-manager"}
	case addon.SFTP, addon.MCPServer, addon.AuditSyslogBridge, addon.TelemetryReceiver:
		return []string{string(n)}
	case addon.Monitoring, addon.NodeDiagnostics:
	}
	return nil
}

// For returns the values of the add-on chart that keep the feature as it was.
// The registry, tag and pull secrets are not among them: an add-on takes those
// from the main install.
func (o OldValues) For(n addon.Name) (map[string]any, error) {
	var values map[string]any
	switch n {
	case addon.DNS:
		values = feature(o.DNS)
		rename(values, "image", "managerImage")
		o.addMonitors(values)
	case addon.SFTP:
		values = feature(o.SFTP)
		rename(values, "image", "imageRef")
		o.addMonitors(values)
	case addon.MCPServer:
		values = feature(o.MCPServer)
	case addon.AuditSyslogBridge:
		values = feature(o.Webhook.SyslogBridge)
		addSecretRef(values, o.Webhook.AuthSecretRef)
	case addon.TelemetryReceiver:
		values = feature(o.Telemetry.Receiver)
		addSecretRef(values, o.Telemetry.AuthSecretRef)
		if named(o.receiverToken()) {
			// The old chart opened the dashboard port to Prometheus.
			o.addMonitors(values)
		}
	case addon.Monitoring:
		values = map[string]any{
			"serviceMonitors": switched(o.ServiceMonitors),
			"rules":           switched(o.PrometheusRules),
			"dashboards":      switched(o.GrafanaDashboards),
		}
	case addon.NodeDiagnostics:
		values = feature(o.NodeDiagnostics)
	default:
		return nil, fmt.Errorf("%w: %q", addon.ErrUnknownName, n)
	}
	if names := images(n); names != nil {
		image := map[string]any{}
		if o.Image.PullPolicy != "" {
			image["pullPolicy"] = o.Image.PullPolicy
		}
		digests := map[string]any{}
		for _, name := range names {
			if digest := o.Image.Digests[name]; digest != "" {
				digests[name] = digest
			}
		}
		if len(digests) > 0 {
			image["digests"] = digests
		}
		if len(image) > 0 {
			values["image"] = image
		}
	}
	return values, nil
}

// feature is an old block without its switch: a feature is on by being
// installed.
func feature(block map[string]any) map[string]any {
	values := map[string]any{}
	maps.Copy(values, block)
	delete(values, "enabled")
	return values
}

// switched is an old block of the monitoring add-on with its switch written
// out: the three were off by default, and the add-on has them on.
func switched(block map[string]any) map[string]any {
	values := feature(block)
	values["enabled"] = isOn(block)
	return values
}

// isOn also takes the string that --set-string stores, as the chart does.
func isOn(block map[string]any) bool {
	return fmt.Sprint(block["enabled"]) == "true"
}

func rename(values map[string]any, from, to string) {
	if value, ok := values[from]; ok {
		values[to] = value
		delete(values, from)
	}
}

func named(ref map[string]any) bool {
	name, ok := ref["name"].(string)
	return ok && name != ""
}

func addSecretRef(values, ref map[string]any) {
	if named(ref) {
		values["authSecretRef"] = ref
	}
}

func (o OldValues) receiverToken() map[string]any {
	dashboard, _ := o.Telemetry.Receiver["dashboard"].(map[string]any)
	ref, _ := dashboard["tokenSecretRef"].(map[string]any)
	return ref
}

// addMonitors keeps the scraping and the alert of a feature that has its own
// metrics. They followed the settings of the main chart's monitoring.
func (o OldValues) addMonitors(values map[string]any) {
	if !isOn(o.ServiceMonitors) {
		return
	}
	monitor := map[string]any{"enabled": true}
	for _, key := range []string{"labels", "scrapeNamespaceSelector"} {
		if value, ok := o.ServiceMonitors[key]; ok {
			monitor[key] = value
		}
	}
	values["serviceMonitor"] = monitor
	if isOn(o.PrometheusRules) {
		rule := map[string]any{"enabled": true}
		if labels, ok := o.PrometheusRules["labels"]; ok {
			rule["labels"] = labels
		}
		values["prometheusRule"] = rule
	}
}
