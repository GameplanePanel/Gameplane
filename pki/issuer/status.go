package issuer

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/GameplanePanel/gameplane/pki"
)

// Phases of an install, in the status under "phase".
const (
	PhaseInstallOnly = "install-only"
	PhaseTransition  = "transition"
	// PhaseUnknown is written when the state could not be read. Nothing may
	// take it for a finished transition.
	PhaseUnknown = "unknown"
)

// maxDependents bounds the list in the status. The total counts all of them.
const maxDependents = 200

// Legacy is what an install still has from before the install CA.
type Legacy struct {
	// Authorities are the fingerprints of the old CAs.
	Authorities []string
	// Dependents are the parts that still run on a certificate of an old CA.
	Dependents []Dependent
}

// Dependent is one part of a game server that has to move to the install CA.
type Dependent struct {
	Namespace, Server string
	Role              pki.Role
}

func (d Dependent) String() string {
	return d.Namespace + "/" + d.Server + "/" + string(d.Role)
}

// legacy asks for the state of the transition. A supplied CA that signed the
// old certificates too is the install CA, not an old one.
func (i *Issuer) legacy(ctx context.Context, ca *pki.CA) (*Legacy, error) {
	if i.cfg.Legacy == nil {
		return &Legacy{}, nil
	}
	seen, err := i.cfg.Legacy(ctx)
	if err != nil {
		return nil, fmt.Errorf("read what is left of the old CA: %w", err)
	}
	seen.Authorities = slices.DeleteFunc(seen.Authorities, func(f string) bool { return f == ca.Fingerprint() })
	return seen, nil
}

// status returns the keys that say how far the transition is.
func (l *Legacy) status() map[string]string {
	if l == nil {
		return map[string]string{"phase": PhaseUnknown, "legacyAuthorities": "", "legacyDependents": "", "legacyDependentsTotal": ""}
	}
	phase := PhaseInstallOnly
	if len(l.Authorities)+len(l.Dependents) > 0 {
		phase = PhaseTransition
	}
	names := make([]string, 0, len(l.Dependents))
	for _, d := range l.Dependents {
		names = append(names, d.String())
	}
	slices.Sort(names)
	names = names[:min(len(names), maxDependents)]
	return map[string]string{
		"phase":                 phase,
		"legacyAuthorities":     strings.Join(slices.Sorted(slices.Values(l.Authorities)), "\n"),
		"legacyDependents":      strings.Join(names, "\n"),
		"legacyDependentsTotal": strconv.Itoa(len(l.Dependents)),
	}
}
