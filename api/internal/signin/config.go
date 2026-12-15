// Package signin decodes the stored sign-in policy for the login routes,
// management guards, access cutover and offline recovery.
package signin

import (
	"encoding/json"
	"errors"
	"strings"
)

// RoleMappings lists, per dashboard role, the IdP group values that grant
// it. A user matching several gets the most privileged (admin > operator >
// viewer).
type RoleMappings struct {
	Admin    []string `json:"admin,omitempty"`
	Operator []string `json:"operator,omitempty"`
	Viewer   []string `json:"viewer,omitempty"`
}

// RoleRule maps one IdP group to one role (spec 034). Rules form an
// ordered list: the first rule whose group the user is in decides.
type RoleRule struct {
	Group string `json:"group"`
	Role  string `json:"role"`
}

// HelmOverride is the dashboard's override of the Helm provider's role
// policy: the "helmOverride" object of the auth config row. RoleRules, when
// set (even empty), replaces the whole Helm rule list and DefaultRole, when
// set, replaces the Helm fallback (OD-3). RoleMappings is the old per-role
// form, merged per role as before spec 034. effectiveHelmOverridePolicy
// applies it.
type HelmOverride struct {
	RoleMappings *RoleMappings `json:"roleMappings,omitempty"`
	RoleRules    *[]RoleRule   `json:"roleRules,omitempty"`
	DefaultRole  *string       `json:"defaultRole,omitempty"`
}

// Provider is one entry of the admin-managed auth config, as consumers
// (login page, routes) see it.
type Provider struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"` // local|oidc|google|github
	DisplayName string `json:"displayName,omitempty"`
	Enabled     bool   `json:"enabled"`
	Issuer      string `json:"issuer,omitempty"`
	ClientID    string `json:"clientID,omitempty"`
	ConfigRef   string `json:"configRef,omitempty"`
	// Scopes are extra OAuth scopes requested beyond the base
	// openid/profile/email (e.g. "groups").
	Scopes []string `json:"scopes,omitempty"`
	// GroupsClaim names the ID-token claim holding group memberships;
	// empty means "groups".
	GroupsClaim string `json:"groupsClaim,omitempty"`
	// RoleMappings maps IdP groups to dashboard roles. nil disables
	// mapping entirely: new users get viewer and roles are never touched
	// again.
	RoleMappings *RoleMappings `json:"roleMappings,omitempty"`
	// RoleRules is the ordered group→role list (spec 034). It replaces
	// RoleMappings; a provider may not set both. nil = not set.
	RoleRules *[]RoleRule `json:"roleRules,omitempty"`
	// DefaultRole applies when mapping is on but no rule matches: any role name, "" = viewer, deny refuses the login.
	DefaultRole string `json:"defaultRole,omitempty"`
}

// Config is the persisted authentication section. The installation can
// additionally supply one Helm provider outside the database.
type Config struct {
	Providers    []Provider    `json:"providers"`
	HelmOverride *HelmOverride `json:"helmOverride"`
}

var errInvalid = errors.New("invalid authentication configuration")

// Parse handles an existing row only. A missing row has a separate fresh
// installation default. Invalid values never grant implicit local access.
// The error contains no provider settings or raw configuration.
func Parse(raw string, helmPresent bool) (Config, error) {
	var cfg Config
	if json.Unmarshal([]byte(raw), &cfg) != nil ||
		(len(cfg.Providers) == 0 && (!helmPresent || cfg.HelmOverride == nil && cfg.Providers == nil)) ||
		!uniqueFields(json.NewDecoder(strings.NewReader(raw))) {
		return Config{}, errInvalid
	}
	local := false
	names := make(map[string]bool, len(cfg.Providers))
	for _, p := range cfg.Providers {
		switch p.Kind {
		case "local":
			if local {
				return Config{}, errInvalid
			}
			local = true
		case "oidc", "google", "github":
			if strings.TrimSpace(p.Name) == "" || p.Name == "helm" || strings.TrimSpace(p.Issuer) == "" || strings.TrimSpace(p.ClientID) == "" {
				return Config{}, errInvalid
			}
		default:
			return Config{}, errInvalid
		}
		if names[p.Name] || p.RoleRules != nil && p.RoleMappings != nil {
			return Config{}, errInvalid
		}
		names[p.Name] = true
	}
	if h := cfg.HelmOverride; h != nil && h.RoleRules != nil && h.RoleMappings != nil {
		return Config{}, errInvalid
	}
	return cfg, nil
}

// encoding/json treats object field names case-insensitively and accepts
// repeated names. Do not let a second spelling override a sign-in decision.
// Parse has already verified JSON syntax, including array and object ends.
func uniqueFields(d *json.Decoder) bool {
	tok, err := d.Token()
	if err != nil {
		return false
	}
	switch tok {
	case json.Delim('{'):
		seen := map[string]bool{}
		for d.More() {
			key, err := d.Token()
			name, ok := key.(string)
			name = strings.ToUpper(name)
			if err != nil || !ok || seen[name] || !uniqueFields(d) {
				return false
			}
			seen[name] = true
		}
	case json.Delim('['):
		for d.More() {
			if !uniqueFields(d) {
				return false
			}
		}
	default:
		return true
	}
	_, err = d.Token()
	return err == nil
}
