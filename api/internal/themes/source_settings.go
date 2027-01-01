package themes

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"strings"

	"github.com/GameplanePanel/gameplane/bundlefetch/source"
)

// SourceSettings is the admin-editable part of a theme source as the API
// receives it (contracts/themes-api.md, theme sources).
type SourceSettings struct {
	// Type is "oci", "git", "http" or "local".
	Type string
	// CredentialSecret is the optional name of an admin-made Secret in the
	// credentials namespace that holds the source's credential, as raw JSON (a
	// string or null). Absent (nil) means none on create and keep on update; a
	// JSON null or "" clears it on update. The panel only reads the Secret.
	CredentialSecret json.RawMessage
	// Spec is the type-specific JSON in the shape the indexer reads: one of
	// {"oci": {...}}, {"git": {...}}, {"http": {...}} or {"local": {...}}, plus an
	// optional "allow" list of glob patterns.
	Spec json.RawMessage
	// Verify is the signature policy JSON, or nil or null for none. Only oci
	// sources may carry one.
	Verify json.RawMessage
	// RefreshIntervalS is the seconds between automatic refreshes. Nil uses
	// DefaultSourceRefreshS.
	RefreshIntervalS *int
	// Enabled is the enabled flag. Nil means true on create and unchanged on update.
	Enabled *bool
}

// checkedSettings is a validated SourceSettings, ready to store.
type checkedSettings struct {
	typ      string
	spec     string  // canonical JSON of the spec
	verify   *string // canonical JSON of the policy, nil for none
	refreshS int
}

// decodeSpec parses the spec JSON strictly: unknown keys are an error, so a
// misspelled setting never silently has no effect.
func decodeSpec(raw json.RawMessage) (sourceSpec, error) {
	var sp sourceSpec
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return sp, sourceErrf("spec is required")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&sp); err != nil {
		return sp, sourceErrf("spec: %v", err)
	}
	return sp, nil
}

// decodeVerify parses the verify JSON strictly.
func decodeVerify(raw json.RawMessage) (verifySpec, error) {
	var vs verifySpec
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&vs); err != nil {
		return vs, sourceErrf("verify: %v", err)
	}
	return vs, nil
}

// rejectUserinfo refuses a URL that carries a user name or password. Credentials
// are stored as a reference, never in the URL, so an admin cannot leak one into
// the spec, the list response or the audit target. Scp-like git addresses
// (git@host:path) do not parse as URLs and pass.
func rejectUserinfo(raw string) error {
	if u, err := url.Parse(raw); err == nil && u.User != nil {
		return sourceErrf("url must not contain credentials")
	}
	return nil
}

// checkSettings validates settings for the source name and returns them in
// canonical form. It mirrors the ModuleSource rules (type-specific settings
// required, others refused, verify only for oci, exactly one of key or keyless,
// refresh interval floor) and the fetch rules of bundlefetch (URL schemes, no
// plain HTTP, no metadata hosts). localRoot is the configured local root;
// empty disables local sources.
func checkSettings(name string, in SourceSettings, localRoot string) (checkedSettings, error) {
	var c checkedSettings
	switch in.Type {
	case "oci", "git", "http", "local":
		c.typ = in.Type
	default:
		return c, sourceErrf("unknown source type %q", in.Type)
	}
	sp, err := decodeSpec(in.Spec)
	if err != nil {
		return c, err
	}
	configs := []struct {
		typ string
		set bool
	}{{"oci", sp.OCI != nil}, {"git", sp.Git != nil}, {"http", sp.HTTP != nil}, {"local", sp.Local != nil}}
	for _, cfg := range configs {
		if cfg.set && cfg.typ != in.Type {
			return c, sourceErrf("%s settings are only valid for type %s", cfg.typ, cfg.typ)
		}
	}
	for _, a := range sp.Allow {
		if _, err := path.Match(a, ""); err != nil {
			return c, sourceErrf("allow pattern %q is not a valid glob", a)
		}
	}
	isBuiltin := name == OfficialSourceName
	if isBuiltin && in.Type != "oci" {
		return c, sourceErrf("the built-in source must stay type oci")
	}
	switch in.Type {
	case "oci":
		if err := checkOCI(sp.OCI, isBuiltin); err != nil {
			return c, err
		}
	case "git":
		if sp.Git == nil || sp.Git.URL == "" {
			return c, sourceErrf("git.url is required")
		}
		if err := rejectUserinfo(sp.Git.URL); err != nil {
			return c, err
		}
		if err := source.CheckGitURL(sp.Git.URL); err != nil {
			return c, &SourceError{Msg: err.Error()}
		}
	case "http":
		if sp.HTTP == nil || sp.HTTP.URL == "" {
			return c, sourceErrf("http.url is required")
		}
		if err := rejectUserinfo(sp.HTTP.URL); err != nil {
			return c, err
		}
		if err := source.CheckHTTPURL(sp.HTTP.URL, false); err != nil {
			return c, &SourceError{Msg: err.Error()}
		}
	case "local":
		if localRoot == "" {
			return c, sourceErrf("local theme sources are disabled on this panel")
		}
		if sp.Local == nil || sp.Local.Path == "" {
			return c, sourceErrf("local.path is required")
		}
		// The same confinement check the indexer runs, so a path that would
		// fail at index time is refused here with a 422.
		if _, _, err := source.LocalLoader(localRoot, sp.Local.Path); err != nil {
			return c, &SourceError{Msg: err.Error()}
		}
	}
	canonical, err := json.Marshal(sp)
	if err != nil {
		return c, fmt.Errorf("encode source spec: %w", err)
	}
	c.spec = string(canonical)

	if c.verify, err = checkVerify(in.Verify, in.Type); err != nil {
		return c, err
	}

	c.refreshS = DefaultSourceRefreshS
	if in.RefreshIntervalS != nil {
		if *in.RefreshIntervalS < MinSourceRefreshS {
			return c, sourceErrf("refreshInterval must be at least %d seconds", MinSourceRefreshS)
		}
		c.refreshS = *in.RefreshIntervalS
	}
	return c, nil
}

// checkOCI validates the oci settings. The official source is seeded with an
// empty theme list until its index is published (OD-6), so it may keep that
// list; every other oci source must name at least one theme, since registries
// cannot be enumerated.
func checkOCI(o *ociSpec, isBuiltin bool) error {
	if o == nil || o.URL == "" {
		return sourceErrf("oci.url is required")
	}
	if strings.Contains(o.URL, "://") || strings.Contains(o.URL, "@") {
		return sourceErrf("oci.url must be a registry and repository, without a scheme or credentials")
	}
	if len(o.Themes) == 0 && !isBuiltin {
		return sourceErrf("oci.themes must list at least one theme")
	}
	for _, t := range o.Themes {
		if !themeNameRE.MatchString(t) {
			return sourceErrf("oci.themes entry %q is not a valid theme name", t)
		}
	}
	return nil
}

// checkVerify validates the signature policy. A nil or null policy means none.
// Only oci sources may carry one. The built-in source's policy is chart-owned
// (UpdateSource keeps the stored one), so no rule applies to it here.
func checkVerify(raw json.RawMessage, typ string) (*string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, nil
	}
	if typ != "oci" {
		return nil, sourceErrf("verify is only valid for type oci, not %q", typ)
	}
	vs, err := decodeVerify(trimmed)
	if err != nil {
		return nil, err
	}
	if (vs.Key != nil) == (vs.Keyless != nil) {
		return nil, sourceErrf("verify needs exactly one of key or keyless")
	}
	if vs.Key != nil && strings.TrimSpace(*vs.Key) == "" {
		return nil, sourceErrf("verify.key is empty")
	}
	if vs.Keyless != nil && (vs.Keyless.Issuer == "" || vs.Keyless.Identity == "") {
		return nil, sourceErrf("verify.keyless needs issuer and identity")
	}
	canonical, err := json.Marshal(vs)
	if err != nil {
		return nil, fmt.Errorf("encode verify policy: %w", err)
	}
	s := string(canonical)
	return &s, nil
}
