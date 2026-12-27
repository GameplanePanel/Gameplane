// Package gameaction holds the console-injection guard and command-template
// renderer shared by every transport that runs a module-declared action
// against a game: the agent (RCON) and the API (stdin pod-attach). Both
// importers call Resolve before rendering — each is its own trust boundary,
// so validation is never skipped because "the other side already checked."
package gameaction

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"text/template"
	"unicode/utf8"
)

// Param is a declared action input. Mirrors the CRD's ActionParamSpec and
// the agent's caps.ActionParam — one canonical shape both importers share.
type Param struct {
	Name        string
	DisplayName string
	Description string
	Type        string // "string" | "int" | "bool" | "enum"; "" == string
	Default     string
	Enum        []string
	Required    bool
}

// ResolveScoped checks that both sides agree on exactly which inputs the
// command accepts. A client must never think a target or option was applied
// when a different definition silently ignored it.
func ResolveScoped(decls []Param, got map[string]string) (map[string]string, error) {
	resolved, err := Resolve(decls, got)
	if err != nil {
		return nil, fmt.Errorf("resolve command parameters: %w", err)
	}
	if len(resolved) != len(decls) {
		return nil, errors.New("duplicate command parameter")
	}
	if _, empty := resolved[""]; empty {
		return nil, errors.New("unnamed command parameter")
	}
	for name := range got {
		if _, known := resolved[name]; !known {
			return nil, errors.New("undeclared command parameter")
		}
	}
	return resolved, nil
}

// Resolve validates raw user values against the declared params and returns
// the sanitized map. It rejects control characters in string params (the
// console-injection guard), enforces types, the 512-character cap, enum
// membership, and required-ness.
func Resolve(decls []Param, got map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(decls))
	for _, p := range decls {
		val, ok := got[p.Name]
		// A required param that was explicitly given an empty value is
		// rejected outright: the default only fills in a *missing* value,
		// it never overrides one the caller supplied as empty.
		if p.Required && ok && val == "" {
			return nil, fmt.Errorf("parameter %q is required", p.Name)
		}
		if !ok || val == "" {
			val = p.Default
		}
		if p.Required && strings.TrimSpace(val) == "" {
			return nil, fmt.Errorf("parameter %q is required", p.Name)
		}
		if val == "" {
			out[p.Name] = ""
			continue
		}
		clean, err := validateParam(p, val)
		if err != nil {
			return nil, err
		}
		out[p.Name] = clean
	}
	return out, nil
}

func validateParam(p Param, val string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(p.Type)) {
	case "int":
		if _, err := strconv.ParseInt(strings.TrimSpace(val), 10, 64); err != nil {
			return "", fmt.Errorf("parameter %q must be an integer", p.Name)
		}
		return strings.TrimSpace(val), nil
	case "bool":
		switch strings.ToLower(strings.TrimSpace(val)) {
		case "true", "false":
			return strings.ToLower(strings.TrimSpace(val)), nil
		}
		return "", fmt.Errorf("parameter %q must be true or false", p.Name)
	case "enum":
		for _, e := range p.Enum {
			if val == e {
				if err := CheckText(val); err != nil {
					return "", fmt.Errorf("parameter %q contains unsafe characters: %w", p.Name, err)
				}
				return val, nil
			}
		}
		return "", fmt.Errorf("parameter %q must be one of the declared options", p.Name)
	default:
		if err := CheckText(val); err != nil {
			return "", fmt.Errorf("parameter %q must not contain control characters", p.Name)
		}
		if utf8.RuneCountInString(val) > 512 {
			return "", fmt.Errorf("parameter %q is too long (max 512 characters)", p.Name)
		}
		return val, nil
	}
}

// ErrControlChar is returned by CheckText when the text contains an ASCII
// control character (0x00-0x1f or 0x7f).
var ErrControlChar = errors.New("contains a control character")

// ErrMetaChar is returned by CheckText when the text contains a shell/RCON
// metacharacter: ; & | $ ` \ " or '.
var ErrMetaChar = errors.New("contains a command metacharacter")

// CheckText is the shared input-character policy for free text that is
// folded into a console command (action string params here; the agent's
// player-moderation reason). It rejects ASCII control characters and
// shell/RCON metacharacters so a value cannot chain a second console
// command or break out of a quoted argument. Control characters take
// precedence: when both kinds are present it returns ErrControlChar.
// It does not enforce length; callers apply their own cap.
func CheckText(s string) error {
	meta := false
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return ErrControlChar
		}
		if r == ';' || r == '&' || r == '|' || r == '$' || r == '`' || r == '\\' || r == '"' || r == '\'' {
			meta = true
		}
	}
	if meta {
		return ErrMetaChar
	}
	return nil
}

// Command is a parsed action command template.
type Command struct {
	tmpl *template.Template
}

// Compile parses one command template (missingkey=error). name is only for
// error messages.
func Compile(name, command string) (*Command, error) {
	t, err := template.New(name).Option("missingkey=error").Parse(command)
	if err != nil {
		return nil, fmt.Errorf("parse action command %q: %w", name, err)
	}
	return &Command{tmpl: t}, nil
}

// Render executes the template with the resolved params, returning the
// trimmed command string. Params are exposed to the template as .Params.
func (c *Command) Render(params map[string]string) (string, error) {
	var sb strings.Builder
	if err := c.tmpl.Execute(&sb, struct{ Params map[string]string }{params}); err != nil {
		return "", fmt.Errorf("render action command: %w", err)
	}
	return strings.TrimSpace(sb.String()), nil
}
