package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/GameplanePanel/gameplane/netguard"
)

const (
	oidcStateCookie = "gameplane_oidc_state"
	oidcNonceCookie = "gameplane_oidc_nonce"
)

// oidcHTTPClient carries every request to an identity provider: discovery,
// key fetches, the code exchange (which sends the client secret) and
// userinfo. Like notification sinks, it refuses cloud-metadata, link-local
// and other reserved addresses at dial time, so an issuer URL can't be aimed
// at them; LAN and in-cluster IdPs still work. Every request must be https
// (netguard.HTTPSClient), including endpoints and redirects named by the
// discovery document.
var oidcHTTPClient = netguard.HTTPSClient(30*time.Second, netguard.IsAllowed)

// errIssuerNotHTTPS refuses an issuer, or a discovered authorization or token
// endpoint, that is not https. It names no URL.
var errIssuerNotHTTPS = fmt.Errorf("oidc issuer and its endpoints must use https: %w", netguard.ErrNotHTTPS)

// Sign-in decision results, the result= values of the audit reason
// (contracts/audit-events.md).
const (
	resultApplied          = "applied"
	resultUnchanged        = "unchanged"
	resultKeptManual       = "kept_manual"
	resultAdmittedManual   = "admitted_manual"
	resultGuardLastManager = "guard_last_manager"
	resultRefusedDeny      = "refused_deny"
	resultRefusedMissing   = "refused_missing_role"
	resultSuspended        = "refused_suspended"
	resultPendingSetup     = "refused_pending"
)

// sourceNew is the audit source= value for a user this sign-in creates.
const sourceNew = "new"

// RoleDecisionOutcome describes one SSO sign-in's role decision and what was
// done with it. emitRoleDecisionAudit turns it into an audit event.
type RoleDecisionOutcome struct {
	// PreviousRole is the stored role before this sign-in; "new_user" on a
	// first sign-in.
	PreviousRole string
	// NewRole is the decided role: the matched rule's role or the fallback.
	// It is "" when the fallback is deny (Deny is then true).
	NewRole string
	// Applied is true when the user's stored role is NewRole after this
	// sign-in. It is false when the last-manager guard skipped a demotion,
	// a hand-set role was kept, or the sign-in was refused.
	Applied bool
	// MatchedGroup is the matched rule's group, or "none" for the fallback.
	MatchedGroup string
	// Result is the audit result= value; "" means nothing to explain, so no
	// audit event is written.
	Result string
	// Rule is the audit rule= value: the 1-based rule number, "default" for
	// the fallback, or "none" with mapping off.
	Rule string
	// Source is the user's role source before this sign-in (sso,
	// sso_pending, manual), or "new" for a user this sign-in creates.
	Source string
	// Deny is true when the decision was the deny fallback.
	Deny bool
}

// RoleAssignmentOutcome is the pre-spec-034 name of RoleDecisionOutcome,
// kept for resolveOrLinkUser and syncUserRole callers.
type RoleAssignmentOutcome = RoleDecisionOutcome

// Refused reports whether the sign-in must be refused with the generic 403.
func (o *RoleDecisionOutcome) Refused() bool {
	return o != nil && (o.Result == resultRefusedDeny || o.Result == resultRefusedMissing || o.Result == resultSuspended || o.Result == resultPendingSetup)
}

// ProviderPolicy carries a provider's group→role mapping configuration
// into the OIDC client: extra OAuth scopes, the groups claim name, the
// rules (Rules, or the old RoleMappings converted by rulesFromMappings when
// Rules is nil) and the fallback role. Mapping is off when the policy is nil
// or both Rules and RoleMappings are nil: a new user is refused unless
// DefaultRole names a role, and an existing user's role is never touched.
type ProviderPolicy struct {
	Scopes       []string
	GroupsClaim  string
	RoleMappings *RoleMappings
	Rules        []RoleRule
	DefaultRole  string
}

// MappingOn reports whether group mapping applies: a non-empty rule list or
// the old RoleMappings form. An empty rule list means mapping off
// (data-model.md, "Rule forms").
func (p *ProviderPolicy) MappingOn() bool {
	return p != nil && (len(p.Rules) > 0 || p.RoleMappings != nil)
}

// rules returns the ordered rule list the policy applies.
func (p *ProviderPolicy) rules() []RoleRule {
	if len(p.Rules) > 0 {
		return p.Rules
	}
	return rulesFromMappings(p.RoleMappings)
}

// EffectiveRules returns the ordered rules the policy applies: Rules, or the
// old RoleMappings converted by rulesFromMappings. nil when mapping is off.
func (p *ProviderPolicy) EffectiveRules() []RoleRule {
	if !p.MappingOn() {
		return nil
	}
	return p.rules()
}

// OIDC handles OpenID Connect authentication.
type OIDC struct {
	provider             *oidc.Provider
	verifier             *oidc.IDTokenVerifier
	oauth                *oauth2.Config
	policy               *ProviderPolicy
	db                   *db.Store
	auditWriteSync       func(ctx context.Context, method, path, target, reason string, status int) error
	commitRoleDecision   RoleDecisionCommitter
	providerName         string
	getHelmRoleOverrides func(context.Context) (*RoleMappings, error)
	getHelmOverride      func(context.Context) (*HelmOverride, error)
	validatePolicy       func(context.Context, *sql.Tx, *ProviderPolicy) error
}

// NewOIDCWithPolicy is NewOIDC carrying a group→role mapping policy. The
// requested scopes are the base openid/profile/email set plus the
// policy's extras, deduplicated and order-preserving.
func NewOIDCWithPolicy(
	ctx context.Context, issuer, clientID, clientSecret, redirectURL string, pol *ProviderPolicy,
) (*OIDC, error) {
	if issuer == "" {
		return nil, nil
	}
	if err := netguard.RequireHTTPS(issuer); err != nil {
		return nil, errIssuerNotHTTPS
	}
	provider, err := oidc.NewProvider(oidc.ClientContext(ctx, oidcHTTPClient), issuer)
	if err != nil {
		return nil, fmt.Errorf("discover OIDC provider: %w", err)
	}
	// The browser is sent to the authorization endpoint and the client secret
	// to the token endpoint: both come from the discovery document, so check
	// them too instead of waiting for the first sign-in to fail.
	if ep := provider.Endpoint(); netguard.RequireHTTPS(ep.AuthURL) != nil || netguard.RequireHTTPS(ep.TokenURL) != nil {
		return nil, errIssuerNotHTTPS
	}
	scopes := []string{oidc.ScopeOpenID, "profile", "email"}
	if pol != nil {
		seen := map[string]bool{}
		for _, s := range scopes {
			seen[s] = true
		}
		for _, s := range pol.Scopes {
			if !seen[s] {
				scopes = append(scopes, s)
				seen[s] = true
			}
		}
	}
	return &OIDC{
		provider: provider,
		verifier: provider.Verifier(&oidc.Config{ClientID: clientID}),
		oauth: &oauth2.Config{
			ClientID:     clientID,
			ClientSecret: clientSecret,
			RedirectURL:  redirectURL,
			Endpoint:     provider.Endpoint(),
			Scopes:       scopes,
		},
		policy: pol,
	}, nil
}

// NewOIDC returns (nil, nil) when no issuer is configured — the caller
// treats that as "OIDC disabled" rather than an error.
func NewOIDC(ctx context.Context, issuer, clientID, clientSecret, redirectURL string) (*OIDC, error) {
	return NewOIDCWithPolicy(ctx, issuer, clientID, clientSecret, redirectURL, nil)
}

// defaultGroupsClaim returns the default groups claim name ("groups") when the configured
// name is empty. This is the single place where the fallback default is defined.
func defaultGroupsClaim(claimName string) string {
	if claimName == "" {
		return "groups"
	}
	return claimName
}

// extractGroups pulls group memberships out of raw ID-token claims.
// claimName defaults to "groups" when empty. IdPs disagree on the claim's
// shape, so both a JSON array of strings (non-strings skipped) and a bare
// string are accepted; a missing claim yields nil.
func extractGroups(claims map[string]any, claimName string) []string {
	claimName = defaultGroupsClaim(claimName)
	switch v := claims[claimName].(type) {
	case []any:
		var groups []string
		for _, item := range v {
			if s, ok := item.(string); ok {
				groups = append(groups, s)
			}
		}
		return groups
	case string:
		return []string{v}
	default:
		return nil
	}
}

// effectiveHelmPolicy merges the DB overlay's per-role list replacements onto
// the Helm-seeded base policy, producing the *ProviderPolicy that decideRole
// is then called with, unmodified. Per-role list replacement (M3): for each
// of admin/operator/viewer, a non-nil override list replaces the Helm-seeded
// list for that role only; an empty non-nil list validly means "nobody maps
// to this role"; a nil override leaves the Helm-seeded list standing. The
// three roles resolve independently.
//
// Parameters:
//   - base: the Helm-seeded policy for the synthetic "helm" provider
//   - ov: the helmOverride.roleMappings value from the "auth" config row; nil
//     when helmOverride is absent
//
// Return: a *ProviderPolicy with RoleMappings merged per role and Scopes,
// GroupsClaim, DefaultRole carried through unchanged from base. Returns base
// unchanged when ov is nil (SC-008 — no override = byte-identical behavior).
func effectiveHelmPolicy(base *ProviderPolicy, ov *RoleMappings) *ProviderPolicy {
	if base == nil {
		return nil
	}
	if ov == nil {
		// No override — return base unchanged (SC-008)
		return base
	}

	// Start with a copy of the base policy
	effective := &ProviderPolicy{
		Scopes:       base.Scopes,
		GroupsClaim:  base.GroupsClaim,
		RoleMappings: &RoleMappings{},
		Rules:        base.Rules,
		DefaultRole:  base.DefaultRole,
	}

	// Copy base role mappings
	if base.RoleMappings != nil {
		effective.RoleMappings.Admin = base.RoleMappings.Admin
		effective.RoleMappings.Operator = base.RoleMappings.Operator
		effective.RoleMappings.Viewer = base.RoleMappings.Viewer
	}

	// Apply per-role overrides: non-nil override list replaces the base list for that role
	if ov.Admin != nil {
		effective.RoleMappings.Admin = ov.Admin
	}
	if ov.Operator != nil {
		effective.RoleMappings.Operator = ov.Operator
	}
	if ov.Viewer != nil {
		effective.RoleMappings.Viewer = ov.Viewer
	}

	return effective
}

// effectiveHelmOverridePolicy applies the dashboard's helmOverride to the
// Helm-seeded base policy (OD-3). Override roleRules replace the whole Helm
// rule list (an empty list turns mapping off). Override defaultRole replaces
// the Helm fallback. The old per-role roleMappings override is merged per role
// by effectiveHelmPolicy, exactly as before spec 034; on a base seeded with
// --oidc-role-rules it replaces that role's rules instead (see
// overrideRulesPerRole). base is returned unchanged when ov is nil or sets
// nothing, and a nil base stays nil.
func effectiveHelmOverridePolicy(base *ProviderPolicy, ov *HelmOverride) *ProviderPolicy {
	if base == nil || ov == nil || (ov.RoleMappings == nil && ov.RoleRules == nil && ov.DefaultRole == nil) {
		return base
	}
	eff := *base
	switch {
	case ov.RoleRules != nil:
		eff.Rules = *ov.RoleRules
		eff.RoleMappings = nil
	case ov.RoleMappings != nil:
		eff.RoleMappings = effectiveHelmPolicy(base, ov.RoleMappings).RoleMappings
		if len(base.Rules) > 0 {
			eff.Rules = overrideRulesPerRole(base.Rules, ov.RoleMappings)
		}
	}
	if ov.DefaultRole != nil {
		eff.DefaultRole = *ov.DefaultRole
	}
	return &eff
}

// overrideRulesPerRole applies an old per-role override to a rule list seeded
// with --oidc-role-rules: for each of admin, operator and viewer whose
// override list is set (even empty), the seeded rules granting that role are
// dropped and the override's groups take their place, ahead of the remaining
// seeded rules in admin, operator, viewer order.
func overrideRulesPerRole(base []RoleRule, ov *RoleMappings) []RoleRule {
	replaced := map[string]bool{
		"admin":    ov.Admin != nil,
		"operator": ov.Operator != nil,
		"viewer":   ov.Viewer != nil,
	}
	out := rulesFromMappings(ov)
	for _, r := range base {
		if !replaced[r.Role] {
			out = append(out, r)
		}
	}
	return out
}

// effectivePolicy returns the policy this sign-in decides with. The Helm
// provider merges the dashboard's helmOverride, read fresh on every sign-in
// (SC-007); every other provider uses its own policy.
func (o *OIDC) effectivePolicy(ctx context.Context) (*ProviderPolicy, error) {
	if o.providerName != HelmProviderName {
		return o.policy, nil
	}
	if o.getHelmOverride != nil {
		ov, err := o.getHelmOverride(ctx)
		if err != nil {
			return nil, fmt.Errorf("read helm override: %w", err)
		}
		return effectiveHelmOverridePolicy(o.policy, ov), nil
	}
	if o.getHelmRoleOverrides != nil {
		m, err := o.getHelmRoleOverrides(ctx)
		if err != nil {
			return nil, fmt.Errorf("read helm role overrides: %w", err)
		}
		if m != nil {
			return effectiveHelmPolicy(o.policy, m), nil
		}
	}
	return o.policy, nil
}

// Decision is the sign-in rule result for one user (spec 034).
type Decision struct {
	// RuleIndex is the 0-based index of the matched rule, or -1 when the
	// fallback applied (or mapping is off).
	RuleIndex int
	// Group is the matched rule's group; "" for the fallback.
	Group string
	// Role is the decided role; "" when Deny.
	Role string
	// Deny is true when the fallback is "deny".
	Deny bool
}

// MatchedGroup returns the matched group, or "none" when the fallback applied.
func (d Decision) MatchedGroup() string {
	if d.RuleIndex < 0 {
		return "none"
	}
	return d.Group
}

// decideRole applies the policy's rules to the user's groups: the first rule
// whose group the user is in decides, so order wins over privilege. With no
// match the fallback applies: DefaultRole "" means viewer and "deny" refuses.
// With mapping off (nil policy, no rules) only a named DefaultRole lets a new
// user in, "" refuses: otherwise every account of the identity provider, such
// as any Google account, could sign in. applySignIn admits existing users
// whatever this returns. It does not check that the role exists; the caller
// does.
func decideRole(groups []string, pol *ProviderPolicy) Decision {
	if !pol.MappingOn() {
		if pol == nil || pol.DefaultRole == "" || pol.DefaultRole == "deny" {
			return Decision{RuleIndex: -1, Deny: true}
		}
		return Decision{RuleIndex: -1, Role: pol.DefaultRole}
	}
	member := make(map[string]bool, len(groups))
	for _, g := range groups {
		member[g] = true
	}
	for i, r := range pol.rules() {
		if member[r.Group] {
			return Decision{RuleIndex: i, Group: r.Group, Role: r.Role}
		}
	}
	switch pol.DefaultRole {
	case "deny":
		return Decision{RuleIndex: -1, Deny: true}
	case "":
		return Decision{RuleIndex: -1, Role: "viewer"}
	default:
		return Decision{RuleIndex: -1, Role: pol.DefaultRole}
	}
}

// emitRoleDecisionAudit writes one audit event for an SSO sign-in decision
// (FR-016, contracts/audit-events.md), with the reason
//
//	oidc role decision: provider=<name> rule=<n|default|none> group=<group|-> role=<role|deny> source=<source> result=<result>
//
// Refusals are recorded with status 403, every other result with 200. An
// outcome without a Result has nothing to explain and writes nothing, and a
// nil auditWriteSync func is a safe no-op. user is nil for a refused new
// user; the event's actor is then anonymous. The configured committer persists
// the decision and the primary role in one transaction before session creation.
func (o *OIDC) emitRoleDecisionAudit(ctx context.Context, user *User, path, target string, outcome *RoleDecisionOutcome, tx *sql.Tx) error {
	if outcome == nil || outcome.Result == "" {
		return nil
	}
	providerName := o.providerName
	if providerName == "" {
		providerName = "unknown"
	}
	rule := outcome.Rule
	if rule == "" {
		rule = "none"
	}
	group := outcome.MatchedGroup
	if rule == "default" || rule == "none" || group == "" {
		group = "-"
	}
	role := outcome.NewRole
	if outcome.Deny {
		role = "deny"
	}
	source := outcome.Source
	if source == "" {
		source = "-"
	}
	reason := fmt.Sprintf("oidc role decision: provider=%s rule=%s group=%s role=%s source=%s result=%s",
		providerName, rule, group, role, source, outcome.Result)
	status := http.StatusOK
	if outcome.Refused() {
		status = http.StatusForbidden
	}
	// WriteSync reads the actor from the context.
	if user != nil {
		ctx = WithUser(ctx, user)
	}
	receipt := RoleAuditProvenance{OperationID: rand.Text(), BeforeRole: outcome.PreviousRole, AfterRole: outcome.PreviousRole}
	if user != nil {
		receipt.SubjectID = user.ID
		receipt.AfterRole = user.Role
	} else if outcome.PreviousRole == "new_user" {
		receipt.AfterRole = ""
	}
	ctx = context.WithValue(ctx, roleAuditKey{}, receipt)
	if tx != nil {
		return o.commitRoleDecision(ctx, tx, http.MethodPost, path, target, reason, status)
	}
	if o.auditWriteSync != nil {
		return o.auditWriteSync(ctx, http.MethodPost, path, target, reason, status)
	}
	return nil
}

// RoleDecisionCommitter records the provider decision and commits the supplied
// user-management transaction. Delivery to sinks follows a successful commit.
type RoleDecisionCommitter func(context.Context, *sql.Tx, string, string, string, string, int) error

// AttachRoleDecisionCommitter installs the atomic role and audit writer.
func (o *OIDC) AttachRoleDecisionCommitter(fn RoleDecisionCommitter) { o.commitRoleDecision = fn }

type roleAuditKey struct{}

// RoleAuditProvenance identifies the account and effective roles involved in
// the sign-in decision. An account refused before creation has no subject ID.
type RoleAuditProvenance struct {
	OperationID string `json:"operationId"`
	SubjectID   int64  `json:"subjectId,omitempty"`
	BeforeRole  string `json:"beforeRole"`
	AfterRole   string `json:"afterRole"`
}

// RoleAuditFromContext returns provenance only during the role audit write.
func RoleAuditFromContext(ctx context.Context) (RoleAuditProvenance, bool) {
	p, ok := ctx.Value(roleAuditKey{}).(RoleAuditProvenance)
	return p, ok
}

// AttachStore attaches a database store to the OIDC handler.
func (o *OIDC) AttachStore(s *db.Store) { o.db = s }

// AttachAuditWriteSyncFunc attaches a function that performs a synchronous audit
// write for FR-014 OIDC role-assignment audit event emission. The signature mirrors
// audit.Auditor.WriteSync (method, path, target, reason, status) without importing
// the audit package, avoiding an import cycle (audit imports auth). Pass nil to
// disable audit emission; a nil func is a safe no-op.
func (o *OIDC) AttachAuditWriteSyncFunc(fn func(ctx context.Context, method, path, target, reason string, status int) error) {
	o.auditWriteSync = fn
}

// SetProviderName sets the provider name (e.g., "helm", "okta") used in audit events.
func (o *OIDC) SetProviderName(name string) { o.providerName = name }

// AttachHelmRoleOverridesFunc attaches a function that reads the current Helm-seeded
// role-mapping overrides from the auth config row. Called on every login for the Helm
// provider to deliver SC-007 (no restart needed after admin edit).
func (o *OIDC) AttachHelmRoleOverridesFunc(fn func(context.Context) (*RoleMappings, error)) {
	o.getHelmRoleOverrides = fn
}

// AttachHelmOverrideFunc attaches a function that reads the dashboard's
// current helmOverride (rules, fallback and the old per-role lists) from the
// auth config row. The Helm provider calls it on every sign-in (SC-007). It
// takes precedence over AttachHelmRoleOverridesFunc.
func (o *OIDC) AttachHelmOverrideFunc(fn func(context.Context) *HelmOverride) {
	if fn == nil {
		o.getHelmOverride = nil
		return
	}
	o.attachHelmOverrideReader(func(ctx context.Context) (*HelmOverride, error) { return fn(ctx), nil })
}

// attachHelmOverrideReader is AttachHelmOverrideFunc for a reader that can
// fail. A read error aborts the sign-in with 503, so an unavailable or
// malformed authentication row never drops the dashboard's restrictions.
func (o *OIDC) attachHelmOverrideReader(fn func(context.Context) (*HelmOverride, error)) {
	o.getHelmOverride = fn
}

// HandleStart returns an HTTP handler for starting an OIDC authorization flow.
func (o *OIDC) HandleStart() http.HandlerFunc {
	return o.HandleStartAt("/")
}

// HandleStartAt is HandleStart with an explicit cookie path. Dynamic
// providers scope their state/nonce cookies to /auth/oidc/{name} so two
// concurrent flows against different providers can't clobber each
// other's cookies; the legacy routes keep Path=/.
func (o *OIDC) HandleStartAt(cookiePath string) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		state := randomToken()
		nonce := randomToken()
		ttl := 5 * time.Minute
		http.SetCookie(w, &http.Cookie{
			Name: oidcStateCookie, Value: state, Path: cookiePath, HttpOnly: true, Secure: true,
			SameSite: http.SameSiteLaxMode, Expires: time.Now().Add(ttl),
		})
		// Nonce is bound to the ID token via OpenID Connect spec — the
		// IdP echoes it back in the `nonce` claim. Verifying the claim
		// matches the cookie prevents ID-token replay, complementing
		// the CSRF-style state check.
		http.SetCookie(w, &http.Cookie{
			Name: oidcNonceCookie, Value: nonce, Path: cookiePath, HttpOnly: true, Secure: true,
			SameSite: http.SameSiteLaxMode, Expires: time.Now().Add(ttl),
		})
		http.Redirect(w, req, o.oauth.AuthCodeURL(state, oidc.Nonce(nonce)), http.StatusFound)
	}
}

// HandleCallback returns an HTTP handler for OIDC authorization callbacks.
func (o *OIDC) HandleCallback(sessions *SessionStore) http.HandlerFunc {
	return o.HandleCallbackAt(sessions, "/")
}

// HandleCallbackAt is HandleCallback with an explicit cookie path
// matching HandleStartAt's — clearing a cookie only works on the path it
// was set with.
func (o *OIDC) HandleCallbackAt(sessions *SessionStore, cookiePath string) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		state, err := req.Cookie(oidcStateCookie)
		if err != nil || state.Value == "" || state.Value != req.URL.Query().Get("state") {
			httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("state mismatch"))
			return
		}
		clearCookieAt(w, oidcStateCookie, cookiePath)

		tok, err := o.oauth.Exchange(context.WithValue(req.Context(), oauth2.HTTPClient, oidcHTTPClient), req.URL.Query().Get("code"))
		if err != nil {
			slog.Warn("oidc exchange", "err", err)
			httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("oauth exchange failed"))
			return
		}
		rawID, _ := tok.Extra("id_token").(string)
		if rawID == "" {
			httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("no id_token"))
			return
		}
		idt, err := o.verifier.Verify(req.Context(), rawID)
		if err != nil {
			httperr.WriteCode(w, req, http.StatusUnauthorized, errors.New("invalid id_token"))
			return
		}
		// Nonce check — the IdP is expected to echo the nonce we issued
		// at the start route into the ID token. Missing cookie or
		// mismatch means replay or a broken IdP; either way, don't
		// accept the login.
		nonceCookie, err := req.Cookie(oidcNonceCookie)
		if err != nil || nonceCookie.Value == "" || idt.Nonce != nonceCookie.Value {
			clearCookieAt(w, oidcNonceCookie, cookiePath)
			httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("nonce mismatch"))
			return
		}
		clearCookieAt(w, oidcNonceCookie, cookiePath)
		var claims oidcProfile
		if err := idt.Claims(&claims); err != nil || claims.Sub == "" || claims.Sub != idt.Subject || idt.Issuer == "" {
			slog.Warn("oidc claim parse", "err", err)
			httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("invalid id_token claims"))
			return
		}
		// Some IdPs (Authentik with "Include claims in id_token" off, or
		// providers that keep the ID token minimal) only return profile
		// and email claims from the userinfo endpoint. Fill the gaps from
		// there; a failure is logged and the login continues with what
		// the ID token carried.
		if claims.missingProfile() {
			o.fillFromUserInfo(req.Context(), tok, &claims)
		}
		// The typed struct above can't see arbitrary claim names, so the
		// groups claim (admin-configurable) is read from a raw re-parse.
		var rawClaims map[string]any
		if err := idt.Claims(&rawClaims); err != nil {
			slog.Warn("oidc raw claim parse", "err", err)
			httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("invalid id_token claims"))
			return
		}
		// Extract groups using the configured claim name, defaulting to "groups" if empty.
		claimName := ""
		if o.policy != nil {
			claimName = o.policy.GroupsClaim
		}
		groups := extractGroups(rawClaims, claimName)

		// The effective policy: for the Helm provider the dashboard's
		// helmOverride is merged in, read on every sign-in (SC-007). An
		// unreadable override aborts the sign-in rather than dropping the
		// dashboard's restrictions.
		policy, err := o.effectivePolicy(req.Context())
		if err != nil {
			httperr.WriteCode(w, req, http.StatusServiceUnavailable, err)
			return
		}
		decision := decideRole(groups, policy)

		// Look up the linked user and its role source before acting on the
		// decision (research R-7): a hand-set user is admitted even when the
		// decision is deny or names a missing role (OD-5).
		callback := oidcCallback{
			path: req.URL.Path,
			check: func(ctx context.Context, tx *sql.Tx) error {
				if o.validatePolicy == nil {
					return nil
				}
				return o.validatePolicy(ctx, tx, policy)
			},
		}
		user, outcome, err := o.applySignIn(req.Context(), idt.Issuer, claims, decision, policy.MappingOn(), callback)
		if errors.Is(err, errSignInPolicyChanged) {
			httperr.WriteCode(w, req, http.StatusForbidden, errors.New("login not permitted"))
			return
		}
		if err != nil {
			slog.Error("oidc sign-in", "err", err)
			http.Error(w, "login failed", http.StatusInternalServerError)
			return
		}

		if outcome.Refused() {
			// Log the identity and result, never the tokens. The response
			// stays the generic refusal and names no rule or role.
			slog.Warn("oidc login refused", "issuer", idt.Issuer, "subject", claims.Sub, "result", outcome.Result)
			httperr.WriteCode(w, req, http.StatusForbidden, errors.New("login not permitted"))
			return
		}

		sess, csrf, err := sessions.createAtEpoch(req.Context(), user.ID, user.sessionEpoch, callback.check)
		if errors.Is(err, errSessionInvalid) || errors.Is(err, errSignInPolicyChanged) {
			httperr.WriteCode(w, req, http.StatusForbidden, errors.New("login not permitted"))
			return
		}
		if err != nil {
			slog.Error("oidc session create", "err", err)
			http.Error(w, "login failed", http.StatusInternalServerError)
			return
		}
		setSessionCookie(w, sess, sessionTTL)
		setCSRFCookie(w, csrf, sessionTTL)

		// Redirect back to the SPA root; the SPA reads the CSRF cookie
		// and starts making authenticated requests.
		http.Redirect(w, req, "/", http.StatusFound)
	}
}

// ruleLabel is the audit rule= value of a decision: the 1-based number of the
// matched rule, "default" for the fallback, or "none" with mapping off.
func ruleLabel(d Decision, mappingOn bool) string {
	switch {
	case !mappingOn:
		return "none"
	case d.RuleIndex < 0:
		return "default"
	default:
		return strconv.Itoa(d.RuleIndex + 1)
	}
}

type oidcCallback struct {
	path  string
	check signInCheck
}

// applySignIn applies one SSO sign-in's rule decision d to the user linked to
// (issuer, p.Sub), following the data-model.md "Sign-in decision" table:
//
//   - new user: created with d's role and role source sso, or refused when d
//     is deny or names a role that does not exist (no row is written);
//   - existing sso or sso_pending user: d's role is applied (last-manager
//     guard kept) and the source becomes sso, or the sign-in is refused on
//     deny or a missing role, with role and source unchanged;
//   - existing manual user: always admitted with the stored role, and
//     nothing is written to the user's role or source (OD-5);
//   - mapping off: a new user is created with d's role or refused as above,
//     an existing user is left as it is and no event is written.
//
// Every read and write runs in one user-management transaction (shared
// with manual role changes and account deletion; a PostgreSQL advisory lock
// across API replicas), so the role, its source and the cluster-wide binding
// change together. A profile refresh failure is rolled back on its own and
// never blocks the sign-in.
//
// A missing role is never skipped in favour of a later rule (OD-2). The
// returned user is nil only for a refused new user; the caller answers the
// generic 403 when the outcome is Refused.
func (o *OIDC) applySignIn(ctx context.Context, issuer string, p oidcProfile, d Decision, mappingOn bool, callback ...oidcCallback) (*User, *RoleDecisionOutcome, error) {
	if o.db == nil {
		return nil, nil, errors.New("oidc: no store attached")
	}
	tx, err := o.db.BeginUserManagement(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("begin user management: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if len(callback) > 0 {
		if err := callback[0].check(ctx, tx); err != nil {
			return nil, nil, fmt.Errorf("verify OIDC role policy: %w", err)
		}
	}
	user, out, err := o.evaluateSignIn(ctx, tx, issuer, p, d, mappingOn)
	if err != nil {
		return nil, nil, err
	}
	needsAudit := len(callback) == 1 && out.Result != ""
	target := p.Email
	if target == "" && user != nil {
		target = user.Username
	}
	if target == "" {
		target = p.Sub
	}
	if needsAudit && o.commitRoleDecision != nil {
		err = o.emitRoleDecisionAudit(ctx, user, callback[0].path, target, out, tx)
		changesAuthority := out.Result == resultApplied || out.Result == resultUnchanged && out.Source == db.RoleSourceSSOPending
		if err != nil && !changesAuthority {
			// A failed decision-only audit can discard a profile refresh, but
			// must not prevent an existing account from signing in unchanged.
			slog.WarnContext(ctx, "could not audit unchanged OIDC authority", "err", err)
			return user, out, nil
		}
	} else {
		err = tx.Commit()
		if err == nil && needsAudit {
			err = o.emitRoleDecisionAudit(ctx, user, callback[0].path, target, out, nil)
		}
	}
	if err != nil {
		return nil, nil, fmt.Errorf("commit sign-in: %w", err)
	}
	return user, out, nil
}

func (o *OIDC) evaluateSignIn(ctx context.Context, tx *sql.Tx, issuer string, p oidcProfile, d Decision, mappingOn bool) (*User, *RoleDecisionOutcome, error) {
	out := &RoleDecisionOutcome{
		NewRole:      d.Role,
		MatchedGroup: d.MatchedGroup(),
		Rule:         ruleLabel(d, mappingOn),
		Deny:         d.Deny,
	}
	// The decision is usable only when it names an existing role.
	usable := !d.Deny
	if usable {
		ok, err := (db.Roles{Reader: tx}).PanelRoleExists(ctx, d.Role)
		if err != nil {
			return nil, nil, fmt.Errorf("check role %q: %w", d.Role, err)
		}
		usable = ok
	}
	refusal := resultRefusedMissing
	if d.Deny {
		refusal = resultRefusedDeny
	}

	u, source, err := lookupLinkedUser(ctx, tx, issuer, p.Sub)
	if errors.Is(err, sql.ErrNoRows) {
		out.PreviousRole = "new_user"
		out.Source = sourceNew
		if !usable {
			out.Result = refusal
			return nil, out, nil
		}
		nu, err := createLinkedUser(ctx, tx, issuer, p, d.Role)
		if err != nil {
			return nil, nil, err
		}
		out.Applied = true
		out.Result = resultApplied
		return nu, out, nil
	}
	if err != nil {
		return nil, nil, err
	}

	out.PreviousRole = u.Role
	out.Source = source
	switch {
	case u.suspended:
		out.Result = resultSuspended
		return u, out, nil
	case u.pendingSetup:
		out.Result = resultPendingSetup
		return u, out, nil
	case !mappingOn:
		// Mapping off: the stored role and source are never touched.
		out.NewRole = u.Role
		out.Applied = true
	case source == db.RoleSourceManual:
		// A hand-set role always signs in unchanged (OD-5).
		if !usable {
			out.Result = resultAdmittedManual
		} else if d.Role != u.Role {
			out.Result = resultKeptManual
		}
	case !usable:
		// SSO-managed user: refused, role and source unchanged.
		out.Result = refusal
		return u, out, nil
	default:
		refreshProfileOrWarn(ctx, tx, u, issuer, p)
		synced, err := o.syncSSORole(ctx, tx, u.ID, d.Role, true)
		if err != nil {
			return nil, nil, fmt.Errorf("sync role for user %d: %w", u.ID, err)
		}
		synced.MatchedGroup = out.MatchedGroup
		synced.Rule = out.Rule
		if synced.Applied {
			u.Role = synced.NewRole
		}
		return u, synced, nil
	}
	refreshProfileOrWarn(ctx, tx, u, issuer, p)
	return u, out, nil
}

// lookupLinkedUser returns the user linked to (issuer, sub) and its role
// source, read in tx. The error wraps sql.ErrNoRows when no user is linked.
func lookupLinkedUser(ctx context.Context, tx *sql.Tx, issuer, sub string) (*User, string, error) {
	var u User
	var source string
	var suspended int
	err := tx.QueryRowContext(ctx, `
		SELECT u.id, u.username, COALESCE(u.display_name, ''), COALESCE(u.email, ''), u.role,
			u.role_source, u.session_epoch, u.suspended,
			EXISTS(SELECT 1 FROM member_account_invitations i WHERE i.user_id=u.id)
		FROM users u JOIN oidc_links l ON l.user_id = u.id
		WHERE l.issuer = ? AND l.subject = ?`, issuer, sub,
	).Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.Role, &source, &u.sessionEpoch, &suspended, &u.pendingSetup)
	if err != nil {
		return nil, "", fmt.Errorf("read OIDC identity: %w", err)
	}
	u.suspended = suspended != 0
	return &u, source, nil
}

// refreshProfileOrWarn refreshes the stored profile from the IdP's claims
// inside tx. A stale profile must never lock the user out, so a failure is
// only logged; refreshProfile has already rolled its own writes back.
func refreshProfileOrWarn(ctx context.Context, tx *sql.Tx, u *User, issuer string, p oidcProfile) {
	if err := refreshProfile(ctx, tx, u, issuer, p); err != nil {
		slog.Warn("oidc profile refresh failed", "user_id", u.ID, "err", err)
	}
}

// createLinkedUser creates an SSO user with role and role source sso, its
// oidc_links row and its cluster-wide role binding, in the caller's tx.
func createLinkedUser(ctx context.Context, tx *sql.Tx, issuer string, p oidcProfile, role string) (*User, error) {
	// Find a username that doesn't collide with an existing local user.
	// Suffix with a short piece of the OIDC subject on conflict — keeps
	// the username recognizable while guaranteeing uniqueness.
	username, err := pickUniqueUsername(ctx, tx, p.baseUsername(), p.Sub, 0)
	if err != nil {
		return nil, fmt.Errorf("pick username: %w", err)
	}

	// RETURNING id instead of LastInsertId: pgx's database/sql driver has
	// no LastInsertId, and both SQLite and Postgres support RETURNING.
	var uid int64
	if err := tx.QueryRowContext(ctx,
		`INSERT INTO users(username, email, display_name, role, role_source) VALUES (?, ?, ?, ?, ?) RETURNING id`,
		username, p.Email, p.Name, role, db.RoleSourceSSO,
	).Scan(&uid); err != nil {
		return nil, fmt.Errorf("insert user: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO oidc_links(user_id, issuer, subject, email, given_name, family_name, picture_url, profile_updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		uid, issuer, p.Sub, p.Email, p.GivenName, p.FamilyName, TrustedProfilePicture(issuer, p.Picture), db.NowTimestamp(),
	); err != nil {
		return nil, fmt.Errorf("insert oidc link: %w", err)
	}
	// Mirror the role into a cluster-wide role binding so RBAC resolves
	// the new SSO user's permissions.
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO user_role_bindings(user_id, role_name, binding_kind, cluster, namespace) VALUES (?, ?, 'primary', 'local', '*')`,
		uid, role,
	); err != nil {
		return nil, fmt.Errorf("insert role binding: %w", err)
	}
	return &User{ID: uid, Username: username, DisplayName: p.Name, Email: p.Email, Role: role}, nil
}

// resolveOrLinkUser returns the user linked to (issuer, subject) and a RoleAssignmentOutcome
// describing the role assignment/re-evaluation that occurred, creating a new user with the given
// role (and role source sso) on first login. syncRole re-points an existing user whose stored
// role differs at role; without it the stored role is kept. The sign-in callback uses
// applySignIn instead, which also honours the role source; this form is kept for its callers.
//
// matchedGroup should be the specific group from the user's token that matched a role mapping,
// or "none" if no group matched and the default role was applied.
//
// preferredUsername is optional: at most one value, the IdP's
// preferred_username claim, which wins over email as a new user's username.
func (o *OIDC) resolveOrLinkUser(
	ctx context.Context, issuer, sub, email, name, role, matchedGroup string, syncRole bool,
	preferredUsername ...string,
) (*User, *RoleAssignmentOutcome, error) {
	p := oidcProfile{Sub: sub, Email: email, Name: name}
	if len(preferredUsername) > 0 {
		p.PreferredUsername = preferredUsername[0]
	}
	return o.resolveOrLinkUserProfile(ctx, issuer, p, role, matchedGroup, syncRole)
}

// resolveOrLinkUserProfile is resolveOrLinkUser taking the full set of
// profile claims. A new user's username is preferred_username, else email,
// else the subject. For an existing user the IdP's non-empty email and name
// overwrite the stored ones on every login, and a username that is still
// the raw subject (no better claim was available at first login) is
// replaced once a preferred_username or email shows up. Everything runs in
// one user-management transaction; a profile failure is rolled back on its
// own and the role sync still commits.
func (o *OIDC) resolveOrLinkUserProfile(
	ctx context.Context, issuer string, p oidcProfile, role, matchedGroup string, syncRole bool,
) (*User, *RoleAssignmentOutcome, error) {
	if o.db == nil {
		return nil, nil, errors.New("oidc: no store attached")
	}
	tx, err := o.db.BeginUserManagement(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("begin user management: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	u, _, err := lookupLinkedUser(ctx, tx, issuer, p.Sub)
	if err == nil {
		if u.suspended {
			return u, &RoleAssignmentOutcome{PreviousRole: u.Role, NewRole: role, Result: resultSuspended}, nil
		}
		if u.pendingSetup {
			return u, &RoleAssignmentOutcome{PreviousRole: u.Role, NewRole: role, Result: resultPendingSetup}, nil
		}
		refreshProfileOrWarn(ctx, tx, u, issuer, p)
		outcome := &RoleAssignmentOutcome{
			PreviousRole: u.Role, NewRole: u.Role, Applied: true, MatchedGroup: "none",
		}
		if syncRole {
			outcome, err = o.syncUserRole(ctx, tx, u.ID, role, matchedGroup)
			if err != nil {
				return nil, nil, fmt.Errorf("sync role for user %d: %w", u.ID, err)
			}
			if outcome.Applied {
				u.Role = outcome.NewRole
			}
		}
		if err := tx.Commit(); err != nil {
			return nil, nil, fmt.Errorf("commit: %w", err)
		}
		return u, outcome, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, nil, err
	}
	nu, err := createLinkedUser(ctx, tx, issuer, p, role)
	if err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, fmt.Errorf("commit: %w", err)
	}
	return nu, &RoleAssignmentOutcome{
		PreviousRole: "new_user",
		NewRole:      role,
		Applied:      true,
		MatchedGroup: matchedGroup,
	}, nil
}

// syncUserRole re-points an existing user's primary role and their cluster-wide ("*") role
// binding at newRole and marks the role source sso, whatever the stored source, in the caller's
// user-management transaction tx. It returns an outcome describing what happened (previous
// role, new role, whether applied). The sign-in callback goes through applySignIn, which keeps
// hand-set roles; see syncSSORole.
func (o *OIDC) syncUserRole(ctx context.Context, tx *sql.Tx, userID int64, newRole, matchedGroup string) (*RoleAssignmentOutcome, error) {
	out, err := o.syncSSORole(ctx, tx, userID, newRole, false)
	if out != nil {
		out.MatchedGroup = matchedGroup
	}
	return out, err
}

// syncSSORole points an SSO-managed user's primary role and cluster-wide ("*") role binding at
// newRole and stores role_source = 'sso', all in tx, which the caller opened with
// db.Store.BeginUserManagement (the guard shared with manual role changes and account deletion)
// and commits. It reports the result:
//
//   - applied: the role changed;
//   - unchanged: the role already matched and the source moved from sso_pending to sso (OD-6);
//     an sso user whose role already matches gets no Result (nothing to audit);
//   - guard_last_manager: a delegated manager keeps the role if the demotion
//     would remove the last assigned or last usable manager. A verified
//     primary admin demotion remains authoritative even for the final admin.
//   - kept_manual: with honorManual, a user an admin set by hand keeps the role.
//
// Namespace-scoped bindings are deliberately left alone — the IdP owns the primary role, not
// the per-namespace grants an admin may have added.
func (o *OIDC) syncSSORole(ctx context.Context, tx *sql.Tx, userID int64, newRole string, honorManual bool) (*RoleDecisionOutcome, error) {
	roles := db.Roles{Reader: tx}
	var currentRole, source string
	if err := tx.QueryRowContext(ctx,
		`SELECT role, role_source FROM users WHERE id = ?`, userID).Scan(&currentRole, &source); err != nil {
		return nil, fmt.Errorf("fetch current role: %w", err)
	}
	out := &RoleDecisionOutcome{PreviousRole: currentRole, NewRole: newRole, Source: source}

	if honorManual && source == db.RoleSourceManual {
		if currentRole != newRole {
			out.Result = resultKeptManual
		}
		return out, nil
	}
	if currentRole == newRole {
		out.Applied = true
		if source == db.RoleSourceSSOPending {
			if err := o.db.SetRoleSource(ctx, tx, userID, db.RoleSourceSSO); err != nil {
				return out, err
			}
			out.Result = resultUnchanged
		}
		return out, nil
	}

	// A demotion that removes user management must not remove the last user-manager.
	newGrantsManage, err := roles.RoleGrantsUserManagement(ctx, newRole)
	if err != nil {
		return out, fmt.Errorf("check target role: %w", err)
	}
	// A verified IdP decision is authoritative for an SSO-managed primary
	// admin, even when removing its wildcard leaves no administrator.
	if currentRole != "admin" && !newGrantsManage {
		managesNow, err := roles.UserManagesUsers(ctx, userID)
		if err != nil {
			return out, fmt.Errorf("check current role: %w", err)
		}
		if managesNow {
			count, err := roles.UserManagerCount(ctx)
			if err != nil {
				return out, fmt.Errorf("count user managers: %w", err)
			}
			state, err := o.db.ManagementState(ctx, tx)
			if err != nil {
				return out, fmt.Errorf("read management access before role resync: %w", err)
			}
			if count <= 1 || state.OnlyManager(userID) {
				slog.Warn("oidc role resync skipped: would remove last user-manager", "user", userID)
				out.Result = resultGuardLastManager
				return out, nil // Applied false, no error
			}
		}
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE users SET role = ? WHERE id = ?`, newRole, userID); err != nil {
		return out, fmt.Errorf("update role: %w", err)
	}
	if err := o.db.SetRoleSource(ctx, tx, userID, db.RoleSourceSSO); err != nil {
		return out, err
	}
	if err := o.db.SetClusterRoleBinding(ctx, tx, userID, scope.DefaultCluster, newRole); err != nil {
		return out, err
	}
	out.Applied = true
	out.Result = resultApplied
	return out, nil
}

// pickUniqueUsername returns the first free name of base and its suffixed forms; self (0 when creating) is not counted.
// Subjects often share a long prefix, so later suffixes come from a hash of sub; tx keeps the check and the write consistent.
func pickUniqueUsername(ctx context.Context, tx *sql.Tx, base, sub string, self int64) (string, error) {
	sum := sha256.Sum256([]byte(sub))
	digest := hex.EncodeToString(sum[:])
	candidates := []string{
		base,
		base + "+" + subPrefix(sub, 8),
		base + "+" + digest[:8],
		base + "+" + digest[:16],
		base + "+" + digest,
	}
	for _, name := range candidates {
		var taken int64
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE username = ? AND id <> ?`, name, self).Scan(&taken); err != nil {
			return "", err
		}
		if taken == 0 {
			return name, nil
		}
	}
	return "", errors.New("no free username for this subject")
}

// subPrefix returns at most n bytes of sub, shortened to a rune boundary.
func subPrefix(sub string, n int) string {
	if len(sub) <= n {
		return sub
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(sub[cut]) {
		cut--
	}
	return sub[:cut]
}

// oidcProfile holds the identity claims Gameplane reads from the ID token
// and, when the token leaves them out, from the userinfo endpoint.
type oidcProfile struct {
	Sub               string `json:"sub"`
	Email             string `json:"email"`
	Name              string `json:"name"`
	GivenName         string `json:"given_name"`
	FamilyName        string `json:"family_name"`
	Picture           string `json:"picture"`
	PreferredUsername string `json:"preferred_username"`
}

// Optional presentation claims cannot make a previously valid sign-in fail
// when a provider represents them using a non-string extension.
func (p *oidcProfile) UnmarshalJSON(data []byte) error {
	type claims oidcProfile
	var source struct {
		claims
		GivenName  any `json:"given_name"`
		FamilyName any `json:"family_name"`
		Picture    any `json:"picture"`
	}
	if err := json.Unmarshal(data, &source); err != nil {
		return err
	}
	*p = oidcProfile(source.claims)
	p.GivenName, _ = source.GivenName.(string)
	p.FamilyName, _ = source.FamilyName.(string)
	p.Picture, _ = source.Picture.(string)
	return nil
}

// missingProfile reports whether any profile claim is absent.
func (p oidcProfile) missingProfile() bool {
	return p.Email == "" || p.Name == "" || p.PreferredUsername == ""
}

// baseUsername is the username a new SSO user starts from:
// preferred_username, then email, then the opaque subject.
func (p oidcProfile) baseUsername() string {
	switch {
	case p.PreferredUsername != "":
		return p.PreferredUsername
	case p.Email != "":
		return p.Email
	default:
		return p.Sub
	}
}

// oidcUserInfoTimeout bounds the optional userinfo lookup at login, well
// under oidcHTTPClient's 30s timeout, so a slow IdP endpoint only delays
// sign-in briefly before falling back to the ID token claims.
const oidcUserInfoTimeout = 5 * time.Second

// fillFromUserInfo fills empty profile claims from the IdP's userinfo
// endpoint. Per OIDC Core 5.3.2 the response is used only when its sub
// matches the ID token's. Errors are logged, never fatal.
func (o *OIDC) fillFromUserInfo(ctx context.Context, tok *oauth2.Token, p *oidcProfile) {
	if o.provider == nil || tok == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, oidcUserInfoTimeout)
	defer cancel()
	info, err := o.provider.UserInfo(oidc.ClientContext(ctx, oidcHTTPClient), oauth2.StaticTokenSource(tok))
	if err != nil {
		slog.Debug("oidc userinfo unavailable", "err", err)
		return
	}
	if info.Subject != p.Sub {
		slog.Warn("oidc userinfo subject mismatch; ignoring userinfo")
		return
	}
	var extra oidcProfile
	if err := info.Claims(&extra); err != nil {
		slog.Warn("oidc userinfo claim parse", "err", err)
		return
	}
	if p.Email == "" {
		p.Email = extra.Email
	}
	if p.Name == "" {
		p.Name = extra.Name
	}
	if p.GivenName == "" {
		p.GivenName = extra.GivenName
	}
	if p.FamilyName == "" {
		p.FamilyName = extra.FamilyName
	}
	if p.Picture == "" {
		p.Picture = extra.Picture
	}
	if p.PreferredUsername == "" {
		p.PreferredUsername = extra.PreferredUsername
	}
}

// refreshProfile brings an existing SSO user's email, display name and
// (when it is still the raw subject) username up to date with the IdP's
// claims. Empty claims never clear stored values. u is updated in place.
func refreshProfile(ctx context.Context, tx *sql.Tx, u *User, issuer string, p oidcProfile) (err error) {
	newEmail, newName, newUsername := u.Email, u.DisplayName, u.Username
	if p.Email != "" {
		newEmail = p.Email
	}
	if p.Name != "" {
		newName = p.Name
	}
	renaming := u.Username == p.Sub && p.baseUsername() != p.Sub
	updateUser := newEmail != u.Email || newName != u.DisplayName || renaming
	updateLink := newEmail != u.Email || p.GivenName != "" || p.FamilyName != "" || p.Picture != ""
	if !updateUser && !updateLink {
		return nil
	}
	// A profile failure must not abort role synchronization on PostgreSQL or
	// leave only one of the two profile rows updated.
	if _, err := tx.ExecContext(ctx, "SAVEPOINT oidc_profile"); err != nil {
		return fmt.Errorf("begin profile savepoint: %w", err)
	}
	defer func() {
		if err != nil {
			_, rollbackErr := tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT oidc_profile")
			err = errors.Join(err, rollbackErr)
		}
	}()
	if renaming {
		newUsername, err = pickUniqueUsername(ctx, tx, p.baseUsername(), p.Sub, u.ID)
		if err != nil {
			return fmt.Errorf("pick username: %w", err)
		}
	}
	if updateUser {
		if _, err := tx.ExecContext(ctx,
			`UPDATE users SET username = ?, email = ?, display_name = ?, updated_at = ? WHERE id = ?`,
			newUsername, newEmail, newName, db.NowTimestamp(), u.ID,
		); err != nil {
			return fmt.Errorf("update user: %w", err)
		}
	}
	if updateLink {
		if _, err := tx.ExecContext(ctx,
			`UPDATE oidc_links SET email = ?, given_name = COALESCE(NULLIF(?, ''), given_name),
			 family_name = COALESCE(NULLIF(?, ''), family_name), picture_url = CASE WHEN ? = '' THEN picture_url ELSE ? END,
			 profile_updated_at = ? WHERE issuer = ? AND subject = ?`,
			newEmail, p.GivenName, p.FamilyName, p.Picture, TrustedProfilePicture(issuer, p.Picture), db.NowTimestamp(), issuer, p.Sub,
		); err != nil {
			return fmt.Errorf("update oidc link: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, "RELEASE SAVEPOINT oidc_profile"); err != nil {
		return fmt.Errorf("release profile savepoint: %w", err)
	}
	u.Username, u.Email, u.DisplayName = newUsername, newEmail, newName
	return nil
}
