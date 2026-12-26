package pki

import (
	"crypto/x509"
	"errors"
	"net/url"
	"strings"
	"testing"
)

func TestIdentityRoundTrip(t *testing.T) {
	for want, id := range map[string]Identity{
		"spiffe://gameplane.internal/ns/gameplane-system/part/api":           {Role: RoleAPI, Namespace: "gameplane-system"},
		"spiffe://gameplane.internal/ns/games/server/my.server-1/part/agent": {Role: RoleAgent, Namespace: "games", Server: "my.server-1"},
	} {
		if err := id.Validate(); err != nil {
			t.Fatalf("%s: %v", want, err)
		}
		if id.String() != want {
			t.Fatalf("URI = %s, want %s", id, want)
		}
		got, err := ParseIdentity(id.URI())
		if err != nil || got != id {
			t.Fatalf("parsed %+v (%v), want %+v", got, err, id)
		}
	}
}

func TestParseIdentityRefusesEverythingElse(t *testing.T) {
	for _, text := range []string{
		"",
		"https://gameplane.internal/ns/a/part/api",
		"spiffe://other.example/ns/a/part/api",
		"spiffe://gameplane.internal:443/ns/a/part/api",
		"spiffe://user@gameplane.internal/ns/a/part/api",
		"spiffe://gameplane.internal/ns/a/part/api?x=1",
		"spiffe://gameplane.internal/ns/a/part/api#x",
		"spiffe://gameplane.internal/ns/a/part/api/",
		"spiffe://gameplane.internal/ns/%61/part/api",
		"spiffe://gameplane.internal/ns//part/api",
		"spiffe://gameplane.internal/ns/A/part/api",
		"spiffe://gameplane.internal/ns/-a/part/api",
		"spiffe://gameplane.internal/ns/a/part/unknown",
		"spiffe://gameplane.internal/ns/a/part/agent",
		"spiffe://gameplane.internal/ns/a/server/s/part/api",
		"spiffe://gameplane.internal/ns/a/server//part/agent",
		"spiffe://gameplane.internal/ns/" + strings.Repeat("a", 254) + "/part/api",
	} {
		u, err := url.Parse(text)
		if err != nil {
			t.Fatalf("%s: %v", text, err)
		}
		if id, err := ParseIdentity(u); !errors.Is(err, ErrNoIdentity) {
			t.Errorf("%q parsed as %+v (%v), want ErrNoIdentity", text, id, err)
		}
	}
	if _, err := ParseIdentity(nil); !errors.Is(err, ErrNoIdentity) {
		t.Errorf("nil URI: %v", err)
	}
}

func TestIdentityOfNeedsExactlyOneURI(t *testing.T) {
	uri := Identity{Role: RoleAPI, Namespace: "a"}.URI()
	for name, cert := range map[string]*x509.Certificate{
		"nil": nil, "none": {}, "two": {URIs: []*url.URL{uri, uri}},
	} {
		if _, err := IdentityOf(cert); !errors.Is(err, ErrNoIdentity) {
			t.Errorf("%s: %v, want ErrNoIdentity", name, err)
		}
	}
	if id, err := IdentityOf(&x509.Certificate{URIs: []*url.URL{uri}}); err != nil || id.Role != RoleAPI {
		t.Errorf("one URI: %+v, %v", id, err)
	}
}

func FuzzParseIdentity(f *testing.F) {
	f.Add("spiffe://gameplane.internal/ns/a/part/api")
	f.Add("spiffe://gameplane.internal/ns/a/server/s/part/agent")
	f.Fuzz(func(t *testing.T, text string) {
		u, err := url.Parse(text)
		if err != nil {
			return
		}
		// Whatever is accepted must be written back the same, so that two
		// texts can never mean one identity.
		if id, err := ParseIdentity(u); err == nil && id.String() != u.String() {
			t.Fatalf("%q accepted as %s", text, id)
		}
	})
}
