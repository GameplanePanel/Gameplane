// Package gameversion resolves a typed game version (spec 050) against a
// template's custom version rule: it checks the version against the rule's
// pattern and loaders, picks the image range that covers it, and names the
// mod volume key of the selection. It is shared by the operator (which runs
// the server), the API (which validates writes) and gp-module (which
// validates module templates), so the three can never disagree.
//
// The package is stdlib-only and knows nothing about Kubernetes: callers
// convert their own types to Rule and Selection.
package gameversion

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Errors returned by Resolve and CheckRule. Callers match them with
// errors.Is; the wrapped message names the offending value.
var (
	// ErrNotSupported means the template has no custom version rule.
	ErrNotSupported = errors.New("template has no customVersion rule")
	// ErrInvalidRule means the template's rule itself is broken.
	ErrInvalidRule = errors.New("template customVersion rule is invalid")
	// ErrPattern means the typed version does not match the rule's pattern.
	ErrPattern = errors.New("version does not match the template's version pattern")
	// ErrLoader means the loader is not offered for custom versions.
	ErrLoader = errors.New("loader is not offered for custom versions")
	// ErrNoImage means no image range of the rule covers the version.
	ErrNoImage = errors.New("no image covers the version")
)

// Rule is a template's custom version rule (GameTemplate.spec.customVersion).
type Rule struct {
	// Pattern is the anchored regular expression a version must match.
	Pattern string
	// VersionEnv is the env var that receives the typed version.
	VersionEnv string
	// Loaders are the loaders offered for custom versions, in order.
	Loaders []Loader
	// Images maps releases to images; SnapshotImages maps weekly snapshots.
	Images         []ImageRange
	SnapshotImages []ImageRange
}

// Loader is one loader offered by a Rule.
type Loader struct {
	Name        string
	DisplayName string
}

// ImageRange is one range of a Rule: versions below Below use Image. The
// last range of a list has an empty Below and covers everything above.
type ImageRange struct {
	Below string
	Image string
}

// Selection is the version and loader a server asks for
// (GameServer.spec.customVersion).
type Selection struct {
	Version string
	Loader  string
}

// Entry is the resolved selection.
type Entry struct {
	// ID is "<version>+<loader>": '+' is in neither charset, so the ID
	// splits one way only.
	ID string
	// Version and Loader echo the selection.
	Version string
	Loader  string
	// LoaderIndex is the index of the loader in Rule.Loaders, so callers
	// can apply that loader's env (before VersionEnv=<version>).
	LoaderIndex int
	// LoaderDisplayName is the loader's label (its name when unset).
	LoaderDisplayName string
	// Image is the image of the covering range.
	Image string
	// VersionEnv is the env var that receives Version.
	VersionEnv string
	// Snapshot reports a weekly snapshot (resolved through SnapshotImages).
	Snapshot bool
}

// ID returns the entry ID of a selection: "<version>+<loader>".
func ID(sel Selection) string {
	return sel.Version + "+" + sel.Loader
}

// VolumeKey returns the DNS-safe key that names a selection's mod volume:
// the version and loader folded to a DNS label, plus the first 8 hex digits
// of the SHA-256 of the ID, so two different selections never share a key
// even when their folded forms are equal.
func VolumeKey(sel Selection) string {
	sum := sha256.Sum256([]byte(ID(sel)))
	base := dnsFold(sel.Version + "-" + sel.Loader)
	suffix := hex.EncodeToString(sum[:4])
	if base == "" {
		return suffix
	}
	return base + "-" + suffix
}

func dnsFold(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := b.String()
	for strings.Contains(out, "--") {
		out = strings.ReplaceAll(out, "--", "-")
	}
	return strings.Trim(out, "-")
}

// Resolve checks sel against rule and returns the resolved entry. A nil
// rule returns ErrNotSupported; a broken rule returns ErrInvalidRule.
func Resolve(rule *Rule, sel Selection) (Entry, error) {
	if rule == nil {
		return Entry{}, ErrNotSupported
	}
	if err := CheckRule(*rule); err != nil {
		return Entry{}, err
	}
	re := regexp.MustCompile(rule.Pattern) // CheckRule compiled it
	if len(sel.Version) > 32 || !re.MatchString(sel.Version) {
		return Entry{}, fmt.Errorf("custom version %q: %w", sel.Version, ErrPattern)
	}
	idx := -1
	for i, l := range rule.Loaders {
		if l.Name == sel.Loader {
			idx = i
			break
		}
	}
	if idx < 0 {
		return Entry{}, fmt.Errorf("loader %q: %w", sel.Loader, ErrLoader)
	}
	v, ok := Parse(sel.Version)
	if !ok {
		return Entry{}, fmt.Errorf("version %q: %w", sel.Version, ErrNoImage)
	}
	ranges := rule.Images
	if v.Weekly {
		ranges = rule.SnapshotImages
	}
	image := ""
	for _, r := range ranges {
		if r.Below == "" {
			image = r.Image
			break
		}
		bound, _ := parseBound(r.Below, v.Weekly) // CheckRule parsed it
		if Compare(v, bound) < 0 {
			image = r.Image
			break
		}
	}
	if image == "" {
		return Entry{}, fmt.Errorf("version %q: %w", sel.Version, ErrNoImage)
	}
	display := rule.Loaders[idx].DisplayName
	if display == "" {
		display = rule.Loaders[idx].Name
	}
	return Entry{
		ID:                ID(sel),
		Version:           sel.Version,
		Loader:            sel.Loader,
		LoaderIndex:       idx,
		LoaderDisplayName: display,
		Image:             image,
		VersionEnv:        rule.VersionEnv,
		Snapshot:          v.Weekly,
	}, nil
}

// Version is a parsed game version: a release (dotted numbers, compared on
// the numbers only, so 1.21-pre1 sorts as 1.21) or a weekly snapshot
// (YYwNN plus an optional letter).
type Version struct {
	Weekly bool
	// Numbers holds the release numbers, or (YY, NN, letter) for a weekly
	// snapshot (letter 0 when absent, 'a' = 1).
	Numbers []int
}

var (
	loaderName     = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
	versionEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	weeklyRe       = regexp.MustCompile(`^([0-9]{2})w([0-9]{2})([a-z])?$`)
	releaseRe      = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)*)(?:-[0-9a-z.-]*[0-9a-z])?$`)
)

// Parse reads a version. It reports false when s is neither a release nor
// a weekly snapshot.
func Parse(s string) (Version, bool) {
	if m := weeklyRe.FindStringSubmatch(s); m != nil {
		yy, _ := strconv.Atoi(m[1])
		nn, _ := strconv.Atoi(m[2])
		letter := 0
		if m[3] != "" {
			letter = int(m[3][0]-'a') + 1
		}
		return Version{Weekly: true, Numbers: []int{yy, nn, letter}}, true
	}
	m := releaseRe.FindStringSubmatch(s)
	if m == nil {
		return Version{}, false
	}
	parts := strings.Split(m[1], ".")
	nums := make([]int, len(parts))
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return Version{}, false
		}
		nums[i] = n
	}
	return Version{Numbers: nums}, true
}

// parseBound reads a range bound: a weekly id (YYwNN, no letter) when
// weekly is true, else a plain dotted release.
func parseBound(s string, weekly bool) (Version, bool) {
	v, ok := Parse(s)
	if !ok || v.Weekly != weekly {
		return Version{}, false
	}
	if weekly && v.Numbers[2] != 0 {
		return Version{}, false
	}
	if !weekly && strings.Contains(s, "-") {
		return Version{}, false
	}
	return v, true
}

// Compare orders two versions of the same kind: -1, 0 or 1. Missing
// release numbers count as 0 (1.17 == 1.17.0). A release and a weekly
// snapshot are not comparable; Compare orders releases first.
func Compare(a, b Version) int {
	if a.Weekly != b.Weekly {
		if b.Weekly {
			return -1
		}
		return 1
	}
	n := max(len(a.Numbers), len(b.Numbers))
	for i := range n {
		x, y := at(a.Numbers, i), at(b.Numbers, i)
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

func at(nums []int, i int) int {
	if i < len(nums) {
		return nums[i]
	}
	return 0
}

// CheckRule reports the first problem of a rule: a pattern that does not
// compile, is not anchored or uses syntax JavaScript reads differently; an
// empty or repeated loader; a missing version env; image ranges whose
// bounds do not parse, do not increase or leave the last range bounded.
func CheckRule(rule Rule) error {
	if err := checkPattern(rule.Pattern); err != nil {
		return fmt.Errorf("%w: pattern: %w", ErrInvalidRule, err)
	}
	if len(rule.VersionEnv) > 128 || !versionEnvName.MatchString(rule.VersionEnv) {
		return fmt.Errorf("%w: invalid versionEnv", ErrInvalidRule)
	}
	if len(rule.Loaders) == 0 {
		return fmt.Errorf("%w: no loaders", ErrInvalidRule)
	}
	seen := map[string]bool{}
	for _, l := range rule.Loaders {
		if len(l.Name) > 40 || !loaderName.MatchString(l.Name) {
			return fmt.Errorf("%w: invalid loader name", ErrInvalidRule)
		}
		if seen[l.Name] {
			return fmt.Errorf("%w: loader %q is listed twice", ErrInvalidRule, l.Name)
		}
		seen[l.Name] = true
	}
	if len(rule.Images) == 0 {
		return fmt.Errorf("%w: images is empty", ErrInvalidRule)
	}
	if err := checkRanges(rule.Images, false); err != nil {
		return fmt.Errorf("%w: images: %w", ErrInvalidRule, err)
	}
	if err := checkRanges(rule.SnapshotImages, true); err != nil {
		return fmt.Errorf("%w: snapshotImages: %w", ErrInvalidRule, err)
	}
	return nil
}

func checkRanges(ranges []ImageRange, weekly bool) error {
	var prev *Version
	for i, r := range ranges {
		if r.Image == "" {
			return fmt.Errorf("entry %d has no image", i)
		}
		last := i == len(ranges)-1
		if r.Below == "" {
			if !last {
				return fmt.Errorf("entry %d has no bound but is not the last entry", i)
			}
			continue
		}
		if last {
			return fmt.Errorf("last entry has bound %q; the last entry must be open", r.Below)
		}
		v, ok := parseBound(r.Below, weekly)
		if !ok {
			return fmt.Errorf("bound %q does not parse", r.Below)
		}
		if prev != nil && Compare(*prev, v) >= 0 {
			return fmt.Errorf("bound %q does not increase", r.Below)
		}
		prev = &v
	}
	return nil
}

// checkPattern compiles the pattern and refuses syntax that Go RE2 and
// JavaScript RegExp read differently, so the dashboard never blocks a
// version the API accepts.
func checkPattern(p string) error {
	if p == "" {
		return errors.New("empty")
	}
	if _, err := regexp.Compile(p); err != nil {
		return fmt.Errorf("does not compile: %w", err)
	}
	if !strings.HasPrefix(p, "^") || !strings.HasSuffix(p, "$") || strings.HasSuffix(p, `\$`) {
		return errors.New("must start with ^ and end with $")
	}
	for i := 0; i < len(p); i++ {
		switch p[i] {
		case '\\':
			if i+1 >= len(p) {
				return errors.New("ends with a backslash")
			}
			c := p[i+1]
			if !portableEscape(c) {
				return fmt.Errorf(`escape \%c is not portable`, c)
			}
			i++
		case '(':
			if i+1 < len(p) && p[i+1] == '?' && (i+2 >= len(p) || p[i+2] != ':') {
				return errors.New("only (?:...) groups are portable (no flags or named groups)")
			}
		case '[':
			if strings.HasPrefix(p[i:], "[[:") {
				return errors.New("POSIX classes [[:x:]] are not portable")
			}
		}
	}
	return nil
}

func portableEscape(c byte) bool {
	switch c {
	case 'd', 'D', 'w', 'W', 's', 'S', 'b', 'B':
		return true
	}
	return strings.IndexByte(`.\/-[](){}^$*+?|`, c) >= 0
}
