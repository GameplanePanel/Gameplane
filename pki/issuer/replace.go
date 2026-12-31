package issuer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"strconv"

	"github.com/GameplanePanel/gameplane/pki"
)

// Values of ReplaceKey. An admin sets the first one; the issuer sets the
// others and removes the annotation at the end.
const (
	// ReplaceStart asks for a new CA, or resumes a replacement.
	ReplaceStart = "start"
	// replaceTrustBoth: every part gets to trust the new CA too, while the
	// old one still signs.
	replaceTrustBoth = "trust-both"
	// replaceReissue: the new CA signs, the old one is still trusted.
	replaceReissue = "reissue"
	// replaceFinish: every part gets to trust the new CA alone.
	replaceFinish = "finish"
)

// The CA that will sign next, in the CA Secret during replaceTrustBoth.
const (
	nextCertFile = "next.crt"
	nextKeyFile  = "next.key"
)

// Phases of the status.
const (
	PhaseCurrent  = "current"
	PhaseRotating = "rotating"
	// PhaseUnknown: the CA could not be read since the issuer started.
	PhaseUnknown = "unknown"
)

// replacement is how far a change of the CA has come.
type replacement struct {
	// step is the value of ReplaceKey, empty when no replacement runs.
	step string
	// settled is true once every part has used the present CA long enough.
	settled bool
	// unknown is true while nobody could tell whether one runs.
	unknown bool
	// changed is the CA that this step wrote, nil when it wrote none.
	changed *pki.CA
}

func (r replacement) status() map[string]string {
	phase := PhaseCurrent
	switch {
	case r.unknown:
		phase = PhaseUnknown
	case r.step != "":
		phase = PhaseRotating
	}
	return map[string]string{"phase": phase, "replacementStep": r.step, "settled": strconv.FormatBool(r.settled)}
}

// replace takes a replacement of the generated CA one step further when every
// part has followed the last one. All its state is in the CA Secret, and each
// step is one write, so a restart in between continues where it stopped and
// any step can last as long as it needs. A supplied CA is never written: its
// owner takes the same steps and reads settled between them. servers says
// whether the install has an operator, which must confirm for game servers.
func (i *Issuer) replace(ctx context.Context, ca *pki.CA, healthy, servers bool) (replacement, error) {
	step := ""
	if i.cfg.SuppliedCA == "" {
		step = i.lastCA.Annotations[ReplaceKey]
	}
	followed, settled, err := i.settled(ctx, ca, healthy, servers)
	if err != nil || i.cfg.SuppliedCA != "" {
		return replacement{step: step, settled: settled}, err
	}
	// A CA that has ended signs nothing, so waiting for its certificates would
	// never end. No part accepts another by now: the new CA signs at once.
	expired := !i.cfg.Now().Before(ca.NotAfter())
	var next string
	data := maps.Clone(i.lastCA.Data)
	switch {
	case step == ReplaceStart:
		next = replaceTrustBoth
		if len(data[nextKeyFile]) == 0 {
			_, certPEM, keyPEM, err := pki.NewCA(CASecret, i.cfg.Now())
			if err != nil {
				return replacement{step: step}, err
			}
			data[nextCertFile], data[nextKeyFile] = certPEM, keyPEM
			// What is trusted already stays: a part may still use it.
			data[pki.CAFile] = bytes.Join([][]byte{data[pki.CAFile], certPEM}, nil)
		}
	case step == replaceTrustBoth && (settled || expired):
		if len(data[nextKeyFile]) == 0 {
			return replacement{step: step}, fmt.Errorf("%s holds no %s, set its annotation %s to %q again", CASecret, nextKeyFile, ReplaceKey, ReplaceStart)
		}
		next = replaceReissue
		data[CAKeyFile] = data[nextKeyFile]
		delete(data, nextCertFile)
		delete(data, nextKeyFile)
	case step == replaceReissue && settled:
		next = replaceFinish
		data[pki.CAFile] = ca.CertPEM()
	case step == replaceFinish && followed:
		next = ""
	case step == "" && expired:
		return replacement{}, fmt.Errorf("%s has ended, set its annotation %s to %q to get a new CA", CASecret, ReplaceKey, ReplaceStart)
	case step == "" || step == replaceTrustBoth || step == replaceReissue || step == replaceFinish:
		return replacement{step: step, settled: settled}, nil
	default:
		return replacement{step: step}, fmt.Errorf("%s has the annotation %s=%q, want %q", CASecret, ReplaceKey, step, ReplaceStart)
	}

	written, err := pki.ParseCA(data[pki.CAFile], data[CAKeyFile])
	if err != nil {
		return replacement{step: step}, fmt.Errorf("replace the CA: %w", err)
	}
	changed := *i.lastCA
	changed.Data = data
	changed.Annotations = maps.Clone(i.lastCA.Annotations)
	changed.Annotations[ReplaceKey] = next
	if next == "" {
		delete(changed.Annotations, ReplaceKey)
	}
	if err := i.cfg.Store.UpdateSecret(ctx, &changed); err != nil {
		return replacement{step: step}, fmt.Errorf("replace the CA: %w", err)
	}
	i.lastCA = &changed // Restored from here when somebody deletes it now.
	i.cfg.Log.Info("replacing the CA", "from", step, "to", next)
	// The certificates follow with the next pass.
	return replacement{step: next, changed: written}, nil
}

// settled reports whether every certificate follows ca, and whether it has for
// SettleTime. The time is kept in memory only: after a restart it is waited for
// again.
func (i *Issuer) settled(ctx context.Context, ca *pki.CA, healthy, operator bool) (followed, settled bool, err error) {
	generation := ca.Generation()
	if healthy {
		servers, err := i.cfg.Store.Published(ctx, ServerStatus)
		switch {
		case errors.Is(err, ErrNotFound):
			// Without an operator the install has no game servers. With one,
			// nobody has said yet what they follow.
			healthy = !operator
		case err != nil:
			return false, false, fmt.Errorf("read %s: %w", ServerStatus, err)
		default:
			healthy = servers[ServerGenerationKey] == generation
		}
	}
	now := i.cfg.Now()
	if !healthy {
		i.followed = ""
		return false, false, nil
	}
	if i.followed != generation {
		i.followed, i.followedSince = generation, now
	}
	return true, now.Sub(i.followedSince) >= i.cfg.SettleTime, nil
}
