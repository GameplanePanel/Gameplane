// Package issuer creates and renews the certificates of an install's
// control-plane parts (spec 057). It keeps no state of its own: every pass
// compares what the Store holds with what the part lists ask for.
package issuer

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/GameplanePanel/gameplane/pki"
)

const (
	// NamePrefix starts the name of every certificate Secret the issuer
	// owns in the release namespace.
	NamePrefix = "gameplane-pki-"
	// CASecret holds the generated CA.
	CASecret = "gameplane-ca"
	// CABundle is the ConfigMap with the public CA.
	CABundle = "gameplane-ca-bundle"
	// Status is the ConfigMap that says what the issuer last did.
	Status = "gameplane-pki-status"
	// LegacyStatus is the ConfigMap in which the operator says what still
	// depends on a CA from before the install CA.
	LegacyStatus = "gameplane-pki-legacy"
	// ServerStatus is the ConfigMap in which the operator says which CA the
	// certificates of all game servers follow.
	ServerStatus = "gameplane-pki-servers"
	// ServerGenerationKey is its key with the pki.CA generation, empty while
	// a game server is behind.
	ServerGenerationKey = "generation"
	// PartsKey is the data key of a part list.
	PartsKey = "parts.json"

	// CAKeyFile is the data key of the CA's private key.
	CAKeyFile = "ca.key"
)

// The marks on every object the issuer owns.
const (
	ManagedByKey   = "gameplane.local/managed-by"
	ManagedByValue = "pki"
	// FingerprintKey holds the fingerprint of the CA that signed.
	FingerprintKey = "gameplane.local/ca-fingerprint"
	// ReplaceKey on the generated CA starts its replacement and holds the
	// step it is at.
	ReplaceKey = "gameplane.local/replace-ca"
)

// instances lists the parts that exist more than once in an install and what
// tells them apart. Every other role has one certificate.
var instances = map[pki.Role][]string{
	pki.RoleDNSManager: {"cloudflare", "hetzner", "ovh", "rfc2136", "zone"},
}

// Part is one entry of a part list, which a chart writes for the parts it
// installs.
type Part struct {
	Role pki.Role `json:"role"`
	// Instance is the provider of a DNS manager, and empty otherwise.
	Instance string   `json:"instance,omitempty"`
	DNSNames []string `json:"dnsNames,omitempty"`
	Serves   bool     `json:"serves,omitempty"`
	Calls    bool     `json:"calls,omitempty"`
}

// SecretName is where the part finds its certificate. It follows from the
// role, so a part list can never point the issuer at another Secret.
func (p Part) SecretName() string {
	name := NamePrefix + string(p.Role)
	if p.Instance != "" {
		name += "-" + p.Instance
	}
	return name
}

func (p Part) validate() error {
	if !p.Role.Known() || p.Role.PerServer() {
		return fmt.Errorf("role %q is not a control-plane part", p.Role)
	}
	known := instances[p.Role]
	if len(known) == 0 && p.Instance != "" || len(known) > 0 && !slices.Contains(known, p.Instance) {
		return fmt.Errorf("role %s: unknown instance %q", p.Role, p.Instance)
	}
	if !p.Serves && !p.Calls {
		return fmt.Errorf("role %s neither serves nor calls", p.Role)
	}
	if p.Serves && len(p.DNSNames) == 0 {
		return fmt.Errorf("role %s serves without a DNS name", p.Role)
	}
	return nil
}

// AllSecretNames lists every Secret the issuer may own. The chart grants the
// issuer rights on exactly these names.
func AllSecretNames() []string {
	var names []string
	for _, role := range []pki.Role{
		pki.RoleOperator, pki.RoleAPI, pki.RoleWeb, pki.RoleSFTP, pki.RoleAuditBridge, pki.RoleTelemetryReceiver,
		pki.RoleDNSHub, pki.RoleDNSManager, pki.RoleGateway, pki.RoleMonitoring,
	} {
		list := instances[role]
		if len(list) == 0 {
			list = []string{""}
		}
		for _, instance := range list {
			names = append(names, Part{Role: role, Instance: instance}.SecretName())
		}
	}
	return names
}

// errNoParts reports that no part list exists. The issuer then changes
// nothing: a list that is briefly missing must not take certificates away.
var errNoParts = errors.New("no part list found")

// parseParts merges the lists of all charts. A list that cannot be used is
// reported and the others still count.
func parseParts(lists map[string][]byte) ([]Part, error) {
	if len(lists) == 0 {
		return nil, errNoParts
	}
	byName, listedBy := map[string]Part{}, map[string]string{}
	var problems []error
	for _, source := range slices.Sorted(maps.Keys(lists)) {
		decoder := json.NewDecoder(bytes.NewReader(lists[source]))
		decoder.DisallowUnknownFields()
		var parts []Part
		if err := decoder.Decode(&parts); err != nil {
			problems = append(problems, fmt.Errorf("part list %s: %w", source, err))
			continue
		}
		for _, part := range parts {
			if err := part.validate(); err != nil {
				problems = append(problems, fmt.Errorf("part list %s: %w", source, err))
				continue
			}
			// Every add-on with metrics of its own lists the monitoring
			// certificate, so the same entry may come from several lists.
			name := part.SecretName()
			if other, twice := byName[name]; twice && (listedBy[name] == source || !reflect.DeepEqual(other, part)) {
				problems = append(problems, fmt.Errorf("part list %s: %s is listed twice", source, name))
				continue
			}
			byName[name], listedBy[name] = part, source
		}
	}
	merged := make([]Part, 0, len(byName))
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		merged = append(merged, byName[name])
	}
	return merged, errors.Join(problems...)
}
