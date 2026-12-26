package handlers

import (
	"net/http"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

type settingControl struct {
	Kind                    string         `json:"kind"`
	Label                   string         `json:"label,omitempty"`
	Choices                 []string       `json:"choices,omitempty"`
	Editable                bool           `json:"editable"`
	ContentControl          string         `json:"contentControl,omitempty"`
	RemovalOnly             bool           `json:"removalOnly,omitempty"`
	VersionChoices          map[string]any `json:"versionChoices,omitempty"`
	DesiredTemplateRevision string         `json:"desiredTemplateRevision,omitempty"`
}

// describeSetting exposes editor metadata only after the precise field view
// passed. Actual values go through settingDecision on preview and write.
func describeSetting(r *http.Request, b access.Binding, section, field string, secret bool) settingControl {
	c := settingControl{Kind: "string"}
	switch section {
	case "game", "environment":
		kind, label, choices := b.Server.ConfigInput(section, field)
		c.Label, c.Choices = label, choices
		switch {
		case secret || kind == "password":
			c.Kind = "password"
			c.Choices = nil
		case kind == "bool":
			c.Choices = []string{"true", "false"}
		case kind == "int":
			c.Kind = "numeric-string"
		}
	case "security":
		if field == "volumeOwnershipCheck" {
			c.Choices = []string{"EveryStart", "OnlyWhenWrong"}
		} else {
			c.Kind = "security-id"
		}
	default:
		switch field {
		case "templateRollout", "portOverrides", "sourceRanges", "dns.publicMappings", "tunnel.frp.remotePorts", "tunnel.tailscale.tags", "idle.wakeWindows", "nodeSelector", "affinity", "tolerations":
			c.Kind = "json"
		case "tunnel.enabled", "dns.publish", "suspend", "idle.enabled", "idle.wakeOnConnect":
			c.Kind = "boolean"
		case "tunnel.frp.serverPort", "stopGracePeriodSeconds", "terminationGracePeriodSeconds", "idle.afterMinutes":
			c.Kind = "integer"
		case "expose":
			c.Choices = []string{"ClusterIP", "NodePort", "LoadBalancer", "Hostport"}
		}
	}
	rq := b.Server.Request("settings."+section+".edit", sa.Selector{Field: field}, sa.Operation{Transport: "HTTP", Name: "PUT /servers/{name}/settings/" + section})
	if section == "security" {
		c.Editable = settingDecision(r, b, rq, nil).Status == access.Permitted
		return c
	}
	if section == "game" || section == "environment" {
		env, valid := contentEnvironmentFor(b.Server.ContentTemplate())
		rule := env.config[field]
		c.ContentControl = rule.Control()
		if !valid || b.Snapshot.SettingBlocked(b.Server, field, true) {
			return c
		}
		if c.ContentControl != "" {
			if c.ContentControl != "appendMods" {
				prev, _, err := unstructured.NestedFieldNoCopy(b.Server.Object.Object, "spec", "config", field)
				c.RemovalOnly = err == nil && !rule.Allows(prev) && settingDecision(r, b, rq, nil).Status == access.Permitted
				c.Editable = c.RemovalOnly
				return c
			}
			if !contentSettingAllowed(r.Context(), b, field, nil) {
				return c
			}
		}
	}
	if section == "version" {
		switch field {
		case "version":
			c.VersionChoices = b.Server.VersionChoices()
			if len(c.VersionChoices) == 0 {
				return c
			}
		case "templateRollout":
			if desired := strAt(b.Server.Object, "status", "templateRevision", "desired"); templateRevisionDigest.MatchString(desired) {
				c.DesiredTemplateRevision = desired
			}
		}
		if !contentSelectionSafe(b, sa.PackAlias|sa.IDAlias) {
			return c
		}
	}
	if section == "networking" && tunnelRecipientField(field) && !tunnelRecipientEditable(b.Server.Object) {
		return c
	}
	gates := b.Server.Gates(r.Context())
	resolve := gates.Resolve
	gates.Resolve = func(check access.Request, a sa.Action) ([]access.Request, bool) {
		if check == rq {
			return nil, true
		}
		if section == "networking" && field == "tunnel.frp.remotePorts" && a.Check == "each-mapping-change" {
			return nil, true
		}
		return resolve(check, a)
	}
	if section == "networking" && field == "tunnel.frp.remotePorts" {
		if mappingFieldBlocked(b, rq, gates) {
			return c
		}
		for _, action := range []string{"network.mappings.add", "network.mappings.edit", "network.mappings.remove"} {
			d := b.Snapshot.Decide(access.Request{Action: action, Operation: rq.Operation}, gates)
			if d.Status == access.Permitted {
				c.Editable = true
				break
			}
		}
		return c
	}
	c.Editable = b.Snapshot.Decide(rq, gates).Status == access.Permitted
	return c
}
