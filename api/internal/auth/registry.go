package auth

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

// ProviderSecretLabel must be set to "true" on a Secret before the
// registry will read a clientSecret from it — the same contract
// notification sinks use, under a separate label so a config:manage user
// can't point an auth provider at a sink Secret or vice versa.
const ProviderSecretLabel = "gameplane.local/auth-provider"

// ProviderRecipientKey identifies the provider a staged client secret was
// supplied for. Older Secrets can lack this key. An empty value is invalid.
const ProviderRecipientKey = "authRecipientSHA256"

// ProviderRecipientSHA256 binds a credential to its exact issuer and client.
// A fixed array of strings always has a JSON representation.
func ProviderRecipientSHA256(kind, issuer, clientID string) string {
	identity, _ := json.Marshal([3]string{kind, issuer, clientID})
	return fmt.Sprintf("%x", sha256.Sum256(identity))
}

// HelmProviderName is the reserved name of the synthetic provider built
// from the --oidc-* Helm flags at startup. It is listed and routable like
// a DB provider but owned by values.yaml: not editable, not deletable,
// and rejected as a DB provider name by validateAuth.
const HelmProviderName = "helm"

// authProviderPrefix derives the default Secret name for a provider's
// clientSecret when the config row carries no explicit configRef.
const authProviderPrefix = "gameplane-auth-"

// ErrUnknownProvider covers "no such provider", "disabled", and "not an
// OIDC kind" alike — route handlers map it to one neutral 404 so probing
// /auth/oidc/{name}/start can't distinguish the cases.
var ErrUnknownProvider = errors.New("no such enabled OIDC provider")

var errSignInPolicyChanged = errors.New("sign-in policy changed")

// Recheck under the management lock. Password verification and calls to a
// remote provider happen outside it, so policy may change during either.
type signInCheck func(context.Context, *sql.Tx) error

// A successful build is reused until the provider, Secret or redirect
// changes or the entry ages out. A failed build is remembered briefly so
// a down IdP can't be used to hammer discovery on every login click.
const (
	rebuildTTL      = 10 * time.Minute
	errorBackoffTTL = 30 * time.Second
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

// rulesFromMappings converts the old per-role keys into rules: every admin
// group, then every operator group, then every viewer group (research R-2),
// which reproduces the old admin > operator > viewer precedence. nil in,
// nil out.
func rulesFromMappings(m *RoleMappings) []RoleRule {
	if m == nil {
		return nil
	}
	rules := make([]RoleRule, 0, len(m.Admin)+len(m.Operator)+len(m.Viewer))
	for _, g := range m.Admin {
		rules = append(rules, RoleRule{Group: g, Role: "admin"})
	}
	for _, g := range m.Operator {
		rules = append(rules, RoleRule{Group: g, Role: "operator"})
	}
	for _, g := range m.Viewer {
		rules = append(rules, RoleRule{Group: g, Role: "viewer"})
	}
	return rules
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

// derefRules returns the rule list; nil or empty both mean mapping off.
func derefRules(r *[]RoleRule) []RoleRule {
	if r == nil {
		return nil
	}
	return *r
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

// Label returns the login-button text: the admin's display name, or a
// per-kind fallback that never derives from the issuer (login-privacy —
// issuer URLs leak internal hostnames).
func (p Provider) Label() string {
	if p.DisplayName != "" {
		return p.DisplayName
	}
	if p.Kind == "local" {
		return "Local account"
	}
	return p.Name
}

// SecretReader fetches a named credential Secret's data. The production
// implementation reads labelled Secrets from the credentials namespace;
// tests substitute a map.
type SecretReader func(ctx context.Context, name string) (map[string][]byte, error)

// policy returns the ProviderPolicy this provider's sign-ins decide with:
// RoleRules when set, else the old RoleMappings (see ProviderPolicy).
func (p Provider) policy() *ProviderPolicy {
	return &ProviderPolicy{
		Scopes:       p.Scopes,
		GroupsClaim:  p.GroupsClaim,
		RoleMappings: p.RoleMappings,
		Rules:        derefRules(p.RoleRules),
		DefaultRole:  p.DefaultRole,
	}
}

// NewK8sSecretReader reads Secrets from ns, refusing any not labelled
// ProviderSecretLabel=true.
func NewK8sSecretReader(k *kube.Client, ns string) SecretReader {
	return func(ctx context.Context, name string) (map[string][]byte, error) {
		sec, err := k.Secrets(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("get provider secret %s/%s: %w", ns, name, err)
		}
		if sec.Labels[ProviderSecretLabel] != "true" {
			return nil, fmt.Errorf("secret %s/%s is not labelled %s=true", ns, name, ProviderSecretLabel)
		}
		return sec.Data, nil
	}
}

type builtEntry struct {
	oidc    *OIDC
	err     error
	builtAt time.Time
	cfgHash [sha256.Size]byte
}

// Registry resolves the current identity-provider set from the admin
// auth config on demand — no restart needed after a config save. The
// config row is re-read per resolve (one indexed SELECT, only on /auth/*
// traffic — the same re-read-on-use pattern notify and telemetry use),
// which stays correct under multiple API replicas and kubectl-level DB
// edits. OIDC construction (issuer discovery — network I/O) happens
// lazily per provider and is cached against the row hash.
type Registry struct {
	store       *db.Store
	secrets     SecretReader
	legacy      *OIDC
	legacyLabel string
	helmPolicy  *ProviderPolicy

	mu    sync.Mutex
	built map[string]builtEntry

	// auditWriteSync is attached to every provider build creates, so their
	// OIDC role assignments are audited (FR-014). Guarded by mu.
	auditWriteSync     func(ctx context.Context, method, path, target, reason string, status int) error
	commitRoleDecision RoleDecisionCommitter

	now func() time.Time // test seam
}

// NewRegistry builds a Registry. legacy is the Helm-flag OIDC provider
// (nil when the flags are unset), legacyLabel its login-button text, and
// helmPolicy the Helm-seeded role mapping policy (nil when OIDC is not
// configured or role mappings are unset).
func NewRegistry(store *db.Store, secrets SecretReader, legacy *OIDC, legacyLabel string, helmPolicy *ProviderPolicy) *Registry {
	if legacyLabel == "" {
		legacyLabel = "Single sign-on"
	}
	reg := &Registry{
		store:       store,
		secrets:     secrets,
		legacy:      legacy,
		legacyLabel: legacyLabel,
		helmPolicy:  helmPolicy,
		built:       map[string]builtEntry{},
		now:         time.Now,
	}
	// The legacy provider needs the store for account linking; wiring it
	// here also fixes the Helm-flag path, whose callback previously ran
	// with no store attached and 500'd on every login. Also attach the
	// helmOverride reader so it is read on every login (SC-007).
	if legacy != nil {
		legacy.AttachStore(store)
		legacy.SetProviderName(HelmProviderName)
		legacy.attachHelmOverrideReader(reg.helmPolicyOverride)
		legacy.validatePolicy = reg.validateHelmPolicy
	}
	return reg
}

// AttachAuditWriteSyncFunc sets the audit write func attached to every
// dashboard-managed provider the registry builds, so their OIDC role
// assignments are audited like the Helm provider's (FR-014). Providers
// already built are dropped from the cache so the next resolve rebuilds
// them with the func attached. A nil func disables the audit emission.
func (r *Registry) AttachAuditWriteSyncFunc(fn func(ctx context.Context, method, path, target, reason string, status int) error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.auditWriteSync = fn
	r.built = map[string]builtEntry{}
}

// AttachRoleDecisionCommitter applies the atomic role/audit writer to every
// dashboard provider, including providers resolved before the configuration.
func (r *Registry) AttachRoleDecisionCommitter(fn RoleDecisionCommitter) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.commitRoleDecision = fn
	r.built = map[string]builtEntry{}
}

// defaultProviders is the provider set of an install whose auth config
// row was never written: local login enabled. SQLite also uses this
// default when recovering from a malformed row.
func defaultProviders() []Provider {
	return []Provider{{Name: "local", Kind: "local", Enabled: true}}
}

// snapshot returns the parsed provider list plus the hash of the raw row
// it came from. PostgreSQL callers distinguish a fresh install from an
// unavailable or corrupted policy.
func (r *Registry) snapshot(ctx context.Context) ([]Provider, [sha256.Size]byte, error) {
	return r.parseSnapshot(r.store.ConfigValue(ctx, "auth"))
}

func (r *Registry) parseSnapshot(raw string, ok bool, err error) ([]Provider, [sha256.Size]byte, error) {
	if err != nil && r.store.Driver == "postgres" {
		return nil, [sha256.Size]byte{}, err
	}
	if !ok {
		return defaultProviders(), sha256.Sum256(nil), nil
	}
	var cfg struct {
		Providers []Provider `json:"providers"`
	}
	if json.Unmarshal([]byte(raw), &cfg) != nil || len(cfg.Providers) == 0 {
		if r.store.Driver == "postgres" {
			return nil, [sha256.Size]byte{}, errors.New("invalid authentication configuration")
		}
		return defaultProviders(), sha256.Sum256(nil), nil
	}
	return cfg.Providers, sha256.Sum256([]byte(raw)), nil
}

// HelmPolicyOverride returns the helmOverride object of the "auth" config
// row, which the Helm provider's sign-ins apply on top of the Helm-seeded
// policy. Returns nil if the auth row is missing, unreadable, malformed, or
// carries no helmOverride; sign-ins use helmPolicyOverride, which fails
// closed on PostgreSQL instead.
func (r *Registry) HelmPolicyOverride(ctx context.Context) *HelmOverride {
	ov, _ := r.helmPolicyOverride(ctx)
	return ov
}

// helmPolicyOverride is HelmPolicyOverride reporting why the row could not
// be used. An unavailable or malformed PostgreSQL row is an error, so the
// sign-in callback aborts instead of dropping the dashboard's restrictions;
// SQLite keeps the fail-open nil.
func (r *Registry) helmPolicyOverride(ctx context.Context) (*HelmOverride, error) {
	return r.parseHelmOverride(r.store.ConfigValue(ctx, "auth"))
}

func (r *Registry) parseHelmOverride(raw string, ok bool, err error) (*HelmOverride, error) {
	if err != nil && r.store.Driver == "postgres" {
		return nil, fmt.Errorf("read auth config: %w", err)
	}
	if !ok {
		return nil, nil
	}
	var cfg struct {
		HelmOverride *HelmOverride `json:"helmOverride"`
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		if r.store.Driver == "postgres" {
			return nil, fmt.Errorf("parse auth config: %w", err)
		}
		return nil, nil
	}
	return cfg.HelmOverride, nil
}

func (r *Registry) validateHelmPolicy(ctx context.Context, tx *sql.Tx, policy *ProviderPolicy) error {
	override, err := r.parseHelmOverride(db.ConfigValueTx(ctx, tx, "auth"))
	if err != nil {
		return fmt.Errorf("recheck Helm sign-in policy: %w", err)
	}
	if !reflect.DeepEqual(effectiveHelmOverridePolicy(r.legacy.policy, override), policy) {
		return errSignInPolicyChanged
	}
	return nil
}

// HelmRoleOverrides returns the current helmOverride.roleMappings (the old
// per-role form) from the "auth" config row, or nil if the auth row is
// missing or carries no helmOverride.roleMappings. An unavailable or
// malformed PostgreSQL row is an error (see helmPolicyOverride).
func (r *Registry) HelmRoleOverrides(ctx context.Context) (*RoleMappings, error) {
	ov, err := r.helmPolicyOverride(ctx)
	if err != nil || ov == nil {
		return nil, err
	}
	return ov.RoleMappings, nil
}

// Enabled lists the providers the login page may offer: enabled DB
// providers plus the synthetic Helm provider when the flags are set.
// Row read only — no Secret fetch, no discovery.
func (r *Registry) Enabled(ctx context.Context) []Provider {
	providers, _, err := r.snapshot(ctx)
	if err != nil {
		return nil
	}
	out := make([]Provider, 0, len(providers)+1)
	for _, p := range providers {
		if p.Enabled {
			out = append(out, p)
		}
	}
	if r.legacy != nil {
		helmProvider := Provider{
			Name:        HelmProviderName,
			Kind:        "oidc",
			DisplayName: r.legacyLabel,
			Enabled:     true,
		}
		// Populate the synthetic provider with Helm-seeded policy fields.
		if r.helmPolicy != nil {
			helmProvider.GroupsClaim = r.helmPolicy.GroupsClaim
			helmProvider.RoleMappings = r.helmPolicy.RoleMappings
			helmProvider.DefaultRole = r.helmPolicy.DefaultRole
		}
		out = append(out, helmProvider)
	}
	return out
}

// LocalEnabled reports whether local (username/password) login is
// allowed. Fresh installs enable local login.
func (r *Registry) LocalEnabled(ctx context.Context) bool {
	enabled, _ := r.localEnabled(ctx)
	return enabled
}

func (r *Registry) localEnabled(ctx context.Context) (bool, error) {
	providers, _, err := r.snapshot(ctx)
	if err != nil {
		return false, fmt.Errorf("read local sign-in settings: %w", err)
	}
	return localProviderEnabled(providers), nil
}

func localProviderEnabled(providers []Provider) bool {
	methods := make([]db.SignInProvider, len(providers))
	for i, p := range providers {
		methods[i] = db.SignInProvider{Kind: p.Kind, Enabled: p.Enabled}
	}
	return db.LocalLoginEnabled(methods)
}

func (r *Registry) validateLocalSignIn(ctx context.Context, tx *sql.Tx) error {
	if r == nil {
		return nil
	}
	providers, _, err := r.parseSnapshot(db.ConfigValueTx(ctx, tx, "auth"))
	if err != nil {
		return fmt.Errorf("recheck local sign-in settings: %w", err)
	}
	if !localProviderEnabled(providers) {
		return errSignInPolicyChanged
	}
	return nil
}

// OIDCFor resolves the named provider to a ready OIDC client, building
// (Secret fetch + issuer discovery) lazily and caching per row-hash.
func (r *Registry) OIDCFor(ctx context.Context, name string) (*OIDC, error) {
	if name == HelmProviderName {
		if r.legacy == nil {
			// No Helm flags set: indistinguishable from any other unknown
			// provider so the legacy routes 404 neutrally.
			return nil, fmt.Errorf("%q: %w", name, ErrUnknownProvider)
		}
		return r.legacy, nil
	}
	providers, hash, err := r.snapshot(ctx)
	if err != nil {
		return nil, err
	}
	found := enabledOIDCProvider(providers, name)
	if found == nil {
		return nil, fmt.Errorf("%q: %w", name, ErrUnknownProvider)
	}
	// Secrets and redirect URLs can change independently of the provider
	// row. Verify the intended recipient even when discovery is cached.
	input, err := r.providerInputs(ctx, *found)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	_, _ = h.Write(hash[:])
	secretHash := sha256.Sum256([]byte(input.secret))
	_, _ = h.Write(secretHash[:])
	_, _ = h.Write([]byte(input.redirect))
	copy(hash[:], h.Sum(nil))

	r.mu.Lock()
	entry, cached := r.built[name]
	r.mu.Unlock()
	if cached && entry.cfgHash == hash {
		age := r.now().Sub(entry.builtAt)
		if entry.err == nil && age < rebuildTTL {
			return entry.oidc, nil
		}
		if entry.err != nil && age < errorBackoffTTL {
			return nil, entry.err
		}
	}

	o, err := r.build(ctx, *found, input)
	r.mu.Lock()
	r.built[name] = builtEntry{oidc: o, err: err, builtAt: r.now(), cfgHash: hash}
	r.mu.Unlock()
	return o, err
}

func enabledOIDCProvider(providers []Provider, name string) *Provider {
	var found *Provider
	for i := range providers {
		if providers[i].Name != name {
			continue
		}
		if found != nil {
			return nil
		}
		found = &providers[i]
	}
	if found == nil || !found.Enabled || strings.TrimSpace(name) == "" || strings.TrimSpace(found.Issuer) == "" || strings.TrimSpace(found.ClientID) == "" {
		return nil
	}
	switch found.Kind {
	case "oidc", "google", "github":
		return found
	default:
		return nil
	}
}

type providerInputs struct {
	secret   string
	redirect string
}

func (r *Registry) providerInputs(ctx context.Context, p Provider) (providerInputs, error) {
	if r.secrets == nil {
		return providerInputs{}, errors.New("no provider Secret reader configured")
	}
	secretName := p.ConfigRef
	if secretName == "" {
		secretName = authProviderPrefix + p.Name
	}
	data, err := r.secrets(ctx, secretName)
	if err != nil {
		return providerInputs{}, fmt.Errorf("provider %q: %w", p.Name, err)
	}
	if receipt, present := data[ProviderRecipientKey]; present && string(receipt) != ProviderRecipientSHA256(p.Kind, p.Issuer, p.ClientID) {
		return providerInputs{}, fmt.Errorf("provider %q: Secret recipient does not match", p.Name)
	}
	clientSecret := string(data["clientSecret"])
	if clientSecret == "" {
		return providerInputs{}, fmt.Errorf(`provider %q: secret %s has no "clientSecret" key`, p.Name, secretName)
	}
	redirect, err := r.redirectURL(ctx, p.Name)
	if err != nil {
		return providerInputs{}, fmt.Errorf("provider %q: %w", p.Name, err)
	}
	return providerInputs{secret: clientSecret, redirect: redirect}, nil
}

func (r *Registry) build(ctx context.Context, p Provider, input providerInputs) (*OIDC, error) {
	o, err := NewOIDCWithPolicy(ctx, p.Issuer, p.ClientID, input.secret, input.redirect, p.policy())
	if err != nil {
		return nil, fmt.Errorf("provider %q: discover issuer: %w", p.Name, err)
	}
	if o == nil {
		return nil, fmt.Errorf("provider %q: %w", p.Name, ErrUnknownProvider)
	}
	o.AttachStore(r.store)
	o.validatePolicy = func(ctx context.Context, tx *sql.Tx, _ *ProviderPolicy) error {
		providers, _, err := r.parseSnapshot(db.ConfigValueTx(ctx, tx, "auth"))
		if err != nil {
			return fmt.Errorf("recheck provider: %w", err)
		}
		current := enabledOIDCProvider(providers, p.Name)
		if current == nil || !reflect.DeepEqual(*current, p) {
			return errSignInPolicyChanged
		}
		return nil
	}
	r.mu.Lock()
	auditFn, commitDecision := r.auditWriteSync, r.commitRoleDecision
	r.mu.Unlock()
	o.AttachAuditWriteSyncFunc(auditFn)
	o.AttachRoleDecisionCommitter(commitDecision)
	// The provider's own name labels its audit events; validateAuth keeps
	// dashboard providers from using the reserved Helm name.
	o.SetProviderName(p.Name)
	return o, nil
}

// redirectURL derives the provider's callback URL from the general
// config's externalURL — the same canonical base the install advertises
// for OIDC callbacks everywhere else.
func (r *Registry) redirectURL(ctx context.Context, name string) (string, error) {
	raw, ok, err := r.store.ConfigValue(ctx, "general")
	if err != nil || !ok {
		return "", errors.New("set Admin Settings → General → External URL first (needed for the OIDC redirect URL)")
	}
	var g struct {
		ExternalURL string `json:"externalURL"`
	}
	if json.Unmarshal([]byte(raw), &g) != nil || g.ExternalURL == "" {
		return "", errors.New("set Admin Settings → General → External URL first (needed for the OIDC redirect URL)")
	}
	base, err := url.Parse(g.ExternalURL)
	if err != nil {
		return "", fmt.Errorf("externalURL: %w", err)
	}
	base.Path = strings.TrimSuffix(base.Path, "/") + "/auth/oidc/" + name + "/callback"
	return base.String(), nil
}
