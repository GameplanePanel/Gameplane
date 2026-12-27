package serveraccess

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"path"
	"strings"
)

// FilePolicy travels only over the panel's mutually authenticated agent connection.
// Each operation receives effective selectors for a single authenticated UID.
type FilePolicy struct {
	UID   string                `json:"uid"`
	Allow map[string][]Selector `json:"allow"`
	Block map[string][]Selector `json:"block,omitempty"`
	// EditOwner binds a multi-request edit to its originating credential.
	EditOwner string `json:"editOwner,omitempty"`
}

// FilePolicyHeader carries the panel's UID-bound selector projection over mTLS.
const FilePolicyHeader = "X-Gameplane-File-Policy"

// CanonicalFilePath converts an API path to a canonical relative path.
func CanonicalFilePath(raw string) (string, bool) {
	if raw == "" || raw == "/" || raw == "." {
		return ".", true
	}
	p := strings.TrimPrefix(raw, "/")
	return p, p != "." && ValidFilePath(p)
}

// Encode bounds the policy before placing it in an agent request header.
func (p FilePolicy) Encode() (string, error) {
	if !p.validProjection() {
		return "", errors.New("invalid file policy")
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	if len(raw) > 96<<10 {
		return "", errors.New("file policy exceeds transport limit")
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// The panel resolves template qualifications and expands a blanket Block
// to an explicit root subtree before transport. An empty or malformed Block
// on the wire cannot safely be interpreted as an empty list of denials.
func (p FilePolicy) validProjection() bool {
	if p.Allow == nil || !ValidFilePath(p.UID) || p.UID == "." || strings.Contains(p.UID, "/") ||
		strings.TrimSpace(p.UID) != p.UID || p.EditOwner != "" && !isHexKey(p.EditOwner, 32) {
		return false
	}
	for _, group := range []map[string][]Selector{p.Allow, p.Block} {
		for id, selectors := range group {
			action, ok := registry[id]
			if !ok || action.SelectorKind != PathSelector || len(selectors) == 0 {
				return false
			}
			seen := make(map[Selector]bool, len(selectors))
			for _, sel := range selectors {
				if sel.Template != "" || !action.validSelector(sel) || seen[sel] {
					return false
				}
				seen[sel] = true
			}
		}
	}
	return true
}

// DecodeFilePolicy reads a policy received on the authenticated agent route.
func DecodeFilePolicy(header string) (FilePolicy, error) {
	var p FilePolicy
	if header == "" || len(header) > 128<<10 {
		return p, errors.New("missing or oversized file policy")
	}
	raw, err := base64.RawURLEncoding.DecodeString(header)
	if err != nil {
		return p, err
	}
	if json.Unmarshal(raw, &p) != nil {
		return FilePolicy{}, errors.New("invalid file policy")
	}
	// Only Encode emits this private header. Comparing its canonical bytes
	// catches duplicate keys, unknown fields and lossy UTF-8 replacement.
	encoded, err := p.Encode()
	if err != nil || encoded != header {
		return FilePolicy{}, errors.New("invalid file policy")
	}
	return p, nil
}

func matchesPath(s Selector, p string) bool {
	return (s.Mode == "exact" || s.Mode == "subtree") && (s.Path == p || s.Mode == "subtree" && (s.Path == "." || strings.HasPrefix(p, s.Path+"/")))
}

// Allows checks one canonical entry, giving matching Blocks precedence.
func (p FilePolicy) Allows(action, target string) bool {
	if !ValidFilePath(target) {
		return false
	}
	for _, s := range p.Block[action] {
		if matchesPath(s, target) {
			return false
		}
	}
	for _, s := range p.Allow[action] {
		if matchesPath(s, target) {
			return true
		}
	}
	return false
}

// Reachable reports whether any permitted target lies at or below the directory.
// An exact Block can hide a directory's own metadata while permitting a child.
func (p FilePolicy) Reachable(action, dir string) bool {
	if !ValidFilePath(dir) {
		return false
	}
	if p.Allows(action, dir) {
		return true
	}
	for _, s := range p.Allow[action] {
		loc := s.Path
		if dir != "." && loc != dir && !strings.HasPrefix(loc, dir+"/") {
			if s.Mode != "subtree" || !matchesPath(s, dir) {
				continue
			}
			loc = dir
		}
		if p.Allows(action, loc) {
			return true
		}
		if s.Mode != "subtree" {
			continue
		}
		// A finite set of exact/descendant Blocks cannot cover every immediate child.
		covered := false
		for _, b := range p.Block[action] {
			if b.Mode == "subtree" && matchesPath(b, loc) {
				covered = true
				break
			}
		}
		if !covered {
			return true
		}
	}
	return false
}

// AllowsChild reports whether all actions cover at least one immediate child.
// A finite set of child Blocks cannot exhaust a directory-wide subtree.
func (p FilePolicy) AllowsChild(dir string, actions ...string) bool {
	if len(actions) == 0 || !ValidFilePath(dir) {
		return false
	}
	candidates := map[string]bool{}
	openForAll := true
	for _, action := range actions {
		open := false
		for _, s := range p.Allow[action] {
			if s.Mode == "subtree" && matchesPath(s, dir) {
				open = true
			}
			if s.Path != dir && path.Dir(s.Path) == dir {
				candidates[s.Path] = true
			}
		}
		for _, block := range p.Block[action] {
			if block.Mode == "subtree" && matchesPath(block, dir) {
				return false
			}
		}
		openForAll = openForAll && open
	}
	if openForAll {
		return true
	}
	for target := range candidates {
		common := true
		for _, action := range actions {
			if !p.Allows(action, target) {
				common = false
				break
			}
		}
		if common {
			return true
		}
	}
	return false
}

// AllowsTree proves coverage for all possible descendants. This is required for
// atomic directory renames: another writer may add a child immediately before renameat.
func (p FilePolicy) AllowsTree(action, dir string) bool {
	if !ValidFilePath(dir) {
		return false
	}
	for _, b := range p.Block[action] {
		if matchesPath(b, dir) || dir == "." || strings.HasPrefix(b.Path, dir+"/") {
			return false
		}
	}
	for _, s := range p.Allow[action] {
		if s.Mode == "subtree" && matchesPath(s, dir) {
			return true
		}
	}
	return false
}

// FileChild joins a canonical parent and a validated directory entry name.
func FileChild(parent, name string) string { return path.Join(parent, name) }

// CanProbe checks the SFTP open operation before resolving an entry at the agent.
// Plain metadata requests use files.stat independently.
func (p FilePolicy) CanProbe(intent, name string) bool {
	switch intent {
	case "read":
		return p.Allows("files.read", name) && p.Allows("files.download", name)
	case "write":
		return p.Allows("files.upload", name) && p.canWrite(name)
	case "mkdir":
		return p.Allows("files.mkdir", name) && p.Allows("files.list", name)
	case "delete":
		return p.Allows("files.delete", name) && (p.Allows("files.read", name) || p.Allows("files.list", name))
	default:
		return false
	}
}
