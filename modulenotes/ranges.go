package modulenotes

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"

	"golang.org/x/mod/semver"
)

// State says what is known about the notes of one offered module version. It is
// stored in ModuleSource.status.modules[].changelogState and returned by the API.
type State string

const (
	// StateUnknown means no operator that knows this feature indexed the module.
	StateUnknown State = ""
	// StateNone means the module ships no changelog.yaml.
	StateNone State = "None"
	// StateAvailable means the notes were read.
	StateAvailable State = "Available"
	// StateInvalid means the file is damaged or too large.
	StateInvalid State = "Invalid"
	// StateUnverified means the bundle failed its source's signature check, so
	// its text is not shown as the author's words.
	StateUnverified State = "Unverified"
)

// MaxImportantListed bounds ImportantVersions, whose result goes into a
// Kubernetes status shared by every module of a source.
const MaxImportantListed = 50

// ValidVersion reports whether v is a full semantic version without a leading
// "v", the form module.yaml uses.
func ValidVersion(v string) bool {
	core, _, _ := strings.Cut(v, "+")
	return semver.IsValid("v"+v) && semver.Canonical("v"+v) == "v"+core
}

// Compare orders two versions by semantic version precedence. Build metadata is
// ignored, and an invalid version sorts before every valid one.
func Compare(a, b string) int { return semver.Compare("v"+a, "v"+b) }

// inRange reports whether an update from installed to target passes v.
func inRange(v, installed, target string) bool {
	return Compare(v, installed) > 0 && Compare(v, target) <= 0
}

// Between returns the notes an update from installed to target passes, newest
// first: those above installed, up to and including target.
func (c *Changelog) Between(installed, target string) []Release {
	var out []Release
	for _, r := range c.Releases {
		if inRange(r.Version, installed, target) {
			out = append(out, r)
		}
	}
	return out
}

// Has reports whether version has a note.
func (c *Changelog) Has(version string) bool {
	for _, r := range c.Releases {
		if Compare(r.Version, version) == 0 {
			return true
		}
	}
	return false
}

// Missing returns the versions an update from installed to target passes that
// have no note: target itself, and every version in offered. The order of
// offered is kept, and versions that differ only in build metadata count once.
func (c *Changelog) Missing(installed, target string, offered []string) []string {
	var out []string
	for _, v := range append([]string{target}, offered...) {
		same := func(o string) bool { return Compare(o, v) == 0 }
		if inRange(v, installed, target) && !c.Has(v) && !slices.ContainsFunc(out, same) {
			out = append(out, v)
		}
	}
	return out
}

// ImportantVersions returns the versions with an important note, newest first,
// at most MaxImportantListed.
func (c *Changelog) ImportantVersions() []string {
	var out []string
	for _, r := range Important(c.Releases) {
		if len(out) == MaxImportantListed {
			break
		}
		out = append(out, r.Version)
	}
	return out
}

// Important returns the important releases, in the order given.
func Important(releases []Release) []Release {
	var out []Release
	for _, r := range releases {
		if r.Important {
			out = append(out, r)
		}
	}
	return out
}

// ImportantBetween returns the versions of an ImportantVersions list that an
// update from installed to target passes.
func ImportantBetween(important []string, installed, target string) []string {
	var out []string
	for _, v := range important {
		if inRange(v, installed, target) {
			out = append(out, v)
		}
	}
	return out
}

// NeedsConfirmation reports whether an update from installed to target needs the
// reader's confirmation, given the state and the ImportantVersions list of the
// target's notes. Notes that exist but cannot be read count as important. A
// full list may have been cut, so an update that starts below its oldest entry
// needs one too.
func NeedsConfirmation(state State, important []string, installed, target string) bool {
	if Compare(target, installed) <= 0 {
		return false
	}
	switch state {
	case StateInvalid, StateUnverified:
		return true
	case StateAvailable:
		if len(ImportantBetween(important, installed, target)) > 0 {
			return true
		}
		n := len(important)
		return n >= MaxImportantListed && Compare(installed, important[n-1]) < 0
	default:
		return false
	}
}

// Fingerprint identifies the notes a reader was shown, so that a confirmation
// does not cover notes that changed since.
func Fingerprint(releases []Release) string {
	h := sha256.New()
	enc := json.NewEncoder(h)
	for _, r := range releases {
		// A Release holds only strings and a bool, and a hash never fails to
		// write, so Encode cannot fail here.
		_ = enc.Encode(r)
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}
