package serveraccess

import (
	"encoding/hex"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Selector is an exact field, reviewed game action or canonical data-root path.
// Template and Definition are resolved by the panel from trusted provenance
// and the effective definition on the target, never from a client assertion.
type Selector struct {
	Field      string `json:"field,omitempty"`
	Path       string `json:"path,omitempty"`
	Mode       string `json:"mode,omitempty"`
	ActionID   string `json:"actionId,omitempty"`
	Template   string `json:"template,omitempty"`
	Definition string `json:"definition,omitempty"`
}

// Grant assigns one canonical action. An empty list on a selector-bearing
// action selects nothing; it can never expand to every field, command or path.
type Grant struct {
	Action             string               `json:"action"`
	Selectors          []Selector           `json:"selectors,omitempty"`
	TemplatePermission *PermissionReference `json:"templatePermission,omitempty"`
}

// PermissionReference pins an explicit template permission selected by a
// custom role or membership, including a selectorless canonical action.
type PermissionReference struct {
	Template   string `json:"template"`
	ID         string `json:"id"`
	Definition string `json:"definition"`
}

// Role is a version-independent, live server-role definition.
type Role struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Grants []Grant `json:"grants"`
}

var (
	encodedOctet = regexp.MustCompile(`%[[:xdigit:]]{2}`)
	actionName   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

// ValidPath checks portable paths declared by bundled modules. Actual entries
// on a Linux volume use ValidFilePath, which allows literal punctuation.
func ValidPath(p string) bool {
	return fs.ValidPath(p) && !strings.ContainsAny(p, `\:*?[]`) &&
		!encodedOctet.MatchString(p) && strings.IndexFunc(p, unicode.IsControl) == -1
}

// ValidFilePath checks an already decoded, data-root-relative POSIX path.
// Selectors compare literal bytes and component boundaries, never globs.
func ValidFilePath(p string) bool {
	if !fs.ValidPath(p) || strings.IndexFunc(p, unicode.IsControl) >= 0 {
		return false
	}
	if strings.Contains(p, "%") {
		for part := range strings.SplitSeq(p, "/") {
			if strings.Contains(part, "%") && ambiguousComponent(part) {
				return false
			}
		}
	}
	return true
}

// A nested escape can encode even the hex digits of a slash or dot, for
// example %25%32%66. Collapse escapes on a scratch stack in linear time.
// Never change the literal path used for matching or filesystem operations.
func ambiguousComponent(part string) bool {
	buf := make([]byte, 0, len(part))
	for i := 0; i < len(part); i++ {
		buf = append(buf, part[i])
		for len(buf) >= 3 && buf[len(buf)-3] == '%' {
			j := len(buf) - 3
			if _, err := hex.Decode(buf[j:j+1], buf[j+1:]); err != nil {
				break
			}
			if buf[j] == '/' {
				return true
			}
			buf = buf[:j+1]
		}
	}
	return string(buf) == "." || string(buf) == ".."
}

// ValidateGrant validates the stored action and the shape of each selector.
// Qualification, protected paths and the current module's actual backing
// fields and effects must still be verified on each use.
func ValidateGrant(g Grant) error {
	_, err := g.validatedAction()
	return err
}

// Selector checks only read the action ID and selector kind. Keep the
// registry's slices private instead of copying them on every coverage check.
func (g Grant) validatedAction() (Action, error) {
	if ref := g.TemplatePermission; ref != nil && (ref.Template == "" || ref.Definition == "" ||
		!actionName.MatchString(ref.ID) && !g.validQuickActionReference(*ref)) {
		return Action{}, fmt.Errorf("invalid template permission reference for %s", g.Action)
	}
	a, ok := registry[g.Action]
	if !ok {
		return Action{}, fmt.Errorf("unknown server action %q", g.Action)
	}
	if a.SelectorKind == NoSelector && len(g.Selectors) > 0 {
		return Action{}, fmt.Errorf("%s does not take selectors", g.Action)
	}
	var seen map[Selector]bool
	if len(g.Selectors) > 1 {
		seen = make(map[Selector]bool, len(g.Selectors))
	}
	for _, s := range g.Selectors {
		if seen[s] || !a.validSelector(s) {
			return Action{}, fmt.Errorf("invalid or duplicate selector for %s", g.Action)
		}
		if seen != nil {
			seen[s] = true
		}
	}
	return a, nil
}

// ValidateLocalSelector validates an unqualified declaration. The module
// validator additionally resolves the field/command in this template and
// checks its actual effects before the panel can qualify it on approval.
func ValidateLocalSelector(id string, s Selector) error {
	a, ok := registry[id]
	if !ok || s.Template != "" || s.Definition != "" {
		return fmt.Errorf("invalid local selector for %s", id)
	}
	if a.SelectorKind != NoSelector {
		// The enclosing manifest is the implicit scope of a local selector.
		s.Template, s.Definition = "local", "local"
	}
	if !a.validSelector(s) {
		return fmt.Errorf("invalid local selector for %s", id)
	}
	return nil
}

func (a Action) validSelector(s Selector) bool {
	if (s.Template == "") != (s.Definition == "") {
		return false
	}
	switch a.SelectorKind {
	case NoSelector:
		return s == (Selector{})
	case PathSelector:
		return s.Field == "" && s.ActionID == "" && ValidFilePath(s.Path) &&
			(s.Mode == "exact" || s.Mode == "subtree") && (s.Path != "." || s.Mode == "subtree")
	case ActionSelector:
		return s.Template != "" && s.Path == "" && s.Mode == "" && s.Field == "" && actionName.MatchString(s.ActionID)
	case FieldSelector:
		if s.ActionID != "" || s.Path != "" || s.Mode != "" || s.Field == "" ||
			strings.ContainsAny(s.Field, "*?[]/\\") || strings.IndexFunc(s.Field, unicode.IsControl) >= 0 {
			return false
		}
		switch a.ID {
		case "settings.game.view", "settings.game.edit", "settings.environment.view", "settings.environment.edit", "metrics.view":
			return s.Template != ""
		default:
			return slices.Contains(fieldsFor(a.ID), s.Field)
		}
	}
	return false
}

// Covers checks selector coverage only. Both grantor and target must be on
// the same verified server. Authorization also requires view, capability,
// credential, Block and effect checks, including at the I/O boundary.
func (g Grant) Covers(want Selector) bool {
	a, err := g.validatedAction()
	if err != nil {
		return false
	}
	if a.SelectorKind == NoSelector {
		return want == (Selector{})
	}
	// The data-root directory itself is a valid list/stat target.
	rootTarget := want.Path == "." && want.Mode == "exact" && a.SelectorKind == PathSelector
	if rootTarget {
		want.Mode = "subtree"
	}
	if !a.validSelector(want) {
		return false
	}
	for _, s := range g.Selectors {
		if s.Template != "" && (s.Template != want.Template || s.Definition != want.Definition) {
			continue
		}
		switch a.SelectorKind {
		case FieldSelector:
			if s.Field == want.Field {
				return true
			}
		case ActionSelector:
			if s.ActionID == want.ActionID {
				return true
			}
		case PathSelector:
			if s.Mode == "subtree" && (s.Path == "." || s.Path == want.Path || strings.HasPrefix(want.Path, s.Path+"/")) {
				return true
			}
			if s.Mode == "exact" && want.Mode == "exact" && s.Path == want.Path {
				return true
			}
		}
	}
	return false
}

// These are finite field IDs, not a generic Kubernetes-field editor. Dynamic
// schema entries and individual environment keys need their own reviewed
// template-qualified selectors. Credential selectors expose presence only.
var ordinaryFields = map[string][]string{
	"general":    {"description"},
	"version":    {"version", "templateRollout"},
	"resources":  {"requests.cpu", "requests.memory", "limits.cpu", "limits.memory", "storage.size", "storage.storageClassName"},
	"networking": {"hostname", "expose", "portOverrides", "sourceRanges", "addressPool", "address", "loadBalancerClass", "dns.publish", "dns.publicMappings", "tunnel.enabled", "tunnel.provider", "tunnel.credentials", "tunnel.frp.serverAddr", "tunnel.frp.caCertificate", "tunnel.frp.serverPort", "tunnel.frp.remotePorts", "tunnel.tailscale.hostname", "tunnel.tailscale.tags", "tunnel.playit.tunnelName"},
	"lifecycle":  {"suspend", "stopGracePeriodSeconds", "terminationGracePeriodSeconds", "idle.enabled", "idle.afterMinutes", "idle.wakeOnConnect", "idle.wakeWindows"},
	"placement":  {"nodeSelector", "affinity", "tolerations"},
	"security":   {"runAsUser", "runAsGroup", "fsGroup", "volumeOwnershipCheck"},
}

func fieldsFor(id string) []string {
	parts := strings.Split(id, ".")
	if len(parts) == 3 && parts[0] == "settings" {
		return ordinaryFields[parts[1]]
	}
	return nil
}

// StaticFields returns the platform-defined selectors for a section.
// Game- and environment-backed fields are qualified by the effective template.
func StaticFields(id string) []string { return slices.Clone(fieldsFor(id)) }
