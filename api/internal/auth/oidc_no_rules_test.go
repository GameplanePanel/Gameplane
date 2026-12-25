package auth

import (
	"net/http"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

// A provider with no role rules admits a new user only when a fallback role is
// named: otherwise every account of the identity provider could sign in.
func TestSignIn_NoRulesRefusesNewUserWithoutFallbackRole(t *testing.T) {
	for name, pol := range map[string]*ProviderPolicy{
		"no policy":       nil,
		"empty policy":    {},
		"empty rule list": {Rules: []RoleRule{}},
		"deny fallback":   {Rules: []RoleRule{}, DefaultRole: "deny"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newSignInFixture(t, pol)

			f.mustRefuse("anything")

			if _, _, ok := f.stored(); ok {
				t.Fatal("a refused sign-in created a user")
			}
			f.wantLastEvent("oidc role decision: provider=corp rule=none group=- role=deny source=new result=refused_deny", http.StatusForbidden)
		})
	}
}

func TestSignIn_NoRulesNewUserGetsFallbackRole(t *testing.T) {
	f := newSignInFixture(t, &ProviderPolicy{DefaultRole: "login-only"})
	f.seedRole("login-only")

	f.mustLogin("anything")

	f.wantStored("login-only", db.RoleSourceSSO)
	f.wantLastEvent("oidc role decision: provider=corp rule=none group=- role=login-only source=new result=applied", http.StatusOK)
}

func TestSignIn_NoRulesMissingFallbackRoleRefusesNewUser(t *testing.T) {
	f := newSignInFixture(t, &ProviderPolicy{DefaultRole: "ghost"})

	f.mustRefuse("anything")

	if _, _, ok := f.stored(); ok {
		t.Fatal("a refused sign-in created a user")
	}
	f.wantLastEvent("oidc role decision: provider=corp rule=none group=- role=ghost source=new result=refused_missing_role", http.StatusForbidden)
}

// An account made before the fallback was cleared keeps signing in with the
// role it has.
func TestSignIn_NoRulesKeepsExistingUser(t *testing.T) {
	for _, fallback := range []string{"", "deny", "ghost"} {
		t.Run("fallback "+fallback, func(t *testing.T) {
			pol := &ProviderPolicy{DefaultRole: "viewer"}
			f := newSignInFixture(t, pol)
			f.mustLogin()

			pol.DefaultRole = fallback
			f.mustLogin()

			f.wantStored("viewer", db.RoleSourceSSO)
			f.wantEvents(1)
		})
	}
}
