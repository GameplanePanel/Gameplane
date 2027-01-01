package pki

import (
	"crypto/x509"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
)

// TrustDomain is the host of every identity URI. It names Gameplane, not an
// install: installs are told apart by their CA.
const TrustDomain = "gameplane.internal"

// Role says which part of Gameplane a certificate belongs to.
type Role string

// The roles of specs/057-encrypt-internal-connections/contracts/identities.md.
const (
	RoleOperator          Role = "operator"
	RoleAPI               Role = "api"
	RoleWeb               Role = "web"
	RoleSFTP              Role = "sftp"
	RoleAuditBridge       Role = "audit-bridge"
	RoleTelemetryReceiver Role = "telemetry-receiver"
	RoleDNSHub            Role = "dns-hub"
	RoleDNSManager        Role = "dns-manager"
	RoleGateway           Role = "gateway"
	RoleMonitoring        Role = "monitoring"

	RoleAgent         Role = "agent"
	RoleCapture       Role = "capture"
	RoleArchiveWorker Role = "archive-worker"
	RoleTunnel        Role = "tunnel"
)

// perServer lists the roles whose certificate belongs to one game server.
var perServer = map[Role]bool{
	RoleOperator: false, RoleAPI: false, RoleWeb: false, RoleSFTP: false, RoleAuditBridge: false,
	RoleTelemetryReceiver: false, RoleDNSHub: false, RoleDNSManager: false, RoleGateway: false, RoleMonitoring: false,
	RoleAgent: true, RoleCapture: true, RoleArchiveWorker: true, RoleTunnel: true,
}

// Known reports whether r is a role of this version.
func (r Role) Known() bool {
	_, ok := perServer[r]
	return ok
}

// Roles returns every role of this version in alphabetical order.
func Roles() []Role { return slices.Sorted(maps.Keys(perServer)) }

// PerServer reports whether a certificate of this role names a game server.
func (r Role) PerServer() bool { return perServer[r] }

// Identity is what a certificate says about its holder.
type Identity struct {
	Role Role
	// Namespace is the release namespace of a control-plane part, or the
	// namespace of the game server.
	Namespace string
	// Server is the game server's name, for per-server roles only.
	Server string
}

// ErrNoIdentity reports a certificate without exactly one usable identity URI.
var ErrNoIdentity = errors.New("certificate carries no Gameplane identity")

// Validate reports whether the identity can be written in a certificate.
func (id Identity) Validate() error {
	switch {
	case !id.Role.Known():
		return fmt.Errorf("unknown role %q", id.Role)
	case !validName(id.Namespace):
		return fmt.Errorf("invalid namespace %q", id.Namespace)
	case id.Role.PerServer() && !validName(id.Server):
		return fmt.Errorf("role %s needs a server name, got %q", id.Role, id.Server)
	case !id.Role.PerServer() && id.Server != "":
		return fmt.Errorf("role %s belongs to no server, got %q", id.Role, id.Server)
	}
	return nil
}

// URI returns the identity as the URI written in the certificate.
func (id Identity) URI() *url.URL {
	path := "/ns/" + id.Namespace
	if id.Server != "" {
		path += "/server/" + id.Server
	}
	return &url.URL{Scheme: "spiffe", Host: TrustDomain, Path: path + "/part/" + string(id.Role)}
}

func (id Identity) String() string { return id.URI().String() }

// ParseIdentity reads an identity URI. It accepts exactly the text URI writes.
func ParseIdentity(u *url.URL) (Identity, error) {
	if u == nil {
		return Identity{}, ErrNoIdentity
	}
	// Comparing the rebuilt text at the end refuses user info, a port, a
	// query, a fragment and percent-encoding without naming each of them.
	parts := strings.Split(u.Path, "/")
	var id Identity
	switch {
	case len(parts) == 5 && parts[1] == "ns" && parts[3] == "part":
		id = Identity{Namespace: parts[2], Role: Role(parts[4])}
	case len(parts) == 7 && parts[1] == "ns" && parts[3] == "server" && parts[5] == "part":
		id = Identity{Namespace: parts[2], Server: parts[4], Role: Role(parts[6])}
	default:
		return Identity{}, fmt.Errorf("%w: unexpected URI shape", ErrNoIdentity)
	}
	if err := id.Validate(); err != nil {
		return Identity{}, fmt.Errorf("%w: %w", ErrNoIdentity, err)
	}
	if id.String() != u.String() {
		return Identity{}, fmt.Errorf("%w: URI is not in its canonical form", ErrNoIdentity)
	}
	return id, nil
}

// IdentityOf returns the identity of a certificate that was already verified.
func IdentityOf(cert *x509.Certificate) (Identity, error) {
	if cert == nil || len(cert.URIs) != 1 {
		return Identity{}, ErrNoIdentity
	}
	return ParseIdentity(cert.URIs[0])
}

// validName accepts what Kubernetes accepts as a name: lower-case letters,
// digits, "-" and ".", up to 253 characters.
func validName(name string) bool {
	if name == "" || len(name) > 253 {
		return false
	}
	for i := range len(name) {
		c := name[i]
		alnum := c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
		if !alnum && (c != '-' && c != '.' || i == 0 || i == len(name)-1) {
			return false
		}
	}
	return true
}
