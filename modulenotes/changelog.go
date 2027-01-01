// Package modulenotes reads a module's changelog.yaml and answers which
// release notes lie between two versions of the module (spec 059). The
// operator, the API and gp-module share it, so the version an operator holds
// back, the update the API refuses and the warning an author sees always follow
// the same rules. The file format is documented in docs/module-authoring.md.
package modulenotes

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/mod/semver"
	"gopkg.in/yaml.v3"
)

const (
	// FileName is the changelog's name in a module directory and bundle.
	FileName = "changelog.yaml"
	// APIVersion is the only format version this package reads.
	APIVersion = "gameplane.local/module-changelog/v1"

	// MaxFileSize bounds the whole file.
	MaxFileSize = 256 * 1024
	// MaxReleases bounds the number of releases in one file.
	MaxReleases = 200
	// MaxNoteSize bounds the text of one release, in bytes.
	MaxNoteSize = 8 * 1024
)

// Release is the note of one module version.
type Release struct {
	Version string `json:"version"`
	// Date is YYYY-MM-DD, or empty.
	Date string `json:"date,omitempty"`
	// Important marks a note that the reader must act on before or after the
	// update. An update across it needs an explicit confirmation.
	Important bool `json:"important"`
	// Notes is untrusted text written by the module's author.
	Notes string `json:"notes"`
}

// Changelog is a parsed changelog.yaml.
type Changelog struct {
	// Releases is always newest first, whatever the order in the file.
	Releases []Release
	// OutOfOrder is the line of the first release that was not in newest-first
	// order in the file, or 0. Readers ignore it; gp-module reports it.
	OutOfOrder int

	lines map[string]int
}

// Error is a problem in a changelog.yaml, with the line it was found on (0 when
// it concerns the whole file).
type Error struct {
	Line int
	Msg  string
	// Cause is the YAML library's error, or nil.
	Cause error
}

func (e *Error) Error() string {
	if e.Line > 0 {
		return fmt.Sprintf("%s line %d: %s", FileName, e.Line, e.Msg)
	}
	return FileName + ": " + e.Msg
}

// Unwrap returns the YAML library's error, if there is one.
func (e *Error) Unwrap() error { return e.Cause }

func errAt(line int, format string, args ...any) error {
	return &Error{Line: line, Msg: fmt.Sprintf(format, args...)}
}

// Parse reads and checks a changelog.yaml. Every problem is an *Error.
// moduleVersion is the version of the module that ships the file: a note for a
// later version is refused. An empty moduleVersion skips that check.
func Parse(data []byte, moduleVersion string) (*Changelog, error) {
	if len(data) > MaxFileSize {
		return nil, errAt(0, "the file is %d bytes, over the limit of %d", len(data), MaxFileSize)
	}
	root, err := document(data)
	if err != nil {
		return nil, err
	}
	fields, err := mapping(root, "the file", "apiVersion", "releases")
	if err != nil {
		return nil, err
	}
	version, err := text(fields["apiVersion"], root.Line, "apiVersion")
	if err != nil {
		return nil, err
	}
	if version != APIVersion {
		return nil, errAt(fields["apiVersion"].Line, "apiVersion must be %q, not %q", APIVersion, version)
	}
	list := fields["releases"]
	if list == nil {
		return nil, errAt(root.Line, "releases is missing")
	}
	if list.Kind != yaml.SequenceNode {
		return nil, errAt(list.Line, "releases must be a list")
	}
	if len(list.Content) > MaxReleases {
		return nil, errAt(list.Line, "%d releases, over the limit of %d", len(list.Content), MaxReleases)
	}

	c := &Changelog{Releases: make([]Release, 0, len(list.Content)), lines: map[string]int{}}
	for _, item := range list.Content {
		rel, err := release(item)
		if err != nil {
			return nil, err
		}
		if moduleVersion != "" && Compare(rel.Version, moduleVersion) > 0 {
			return nil, errAt(item.Line, "version %s is newer than the module, which is at %s", rel.Version, moduleVersion)
		}
		key := semver.Canonical("v" + rel.Version)
		if first, dup := c.lines[key]; dup {
			return nil, errAt(item.Line, "version %s is already described on line %d", rel.Version, first)
		}
		if n := len(c.Releases); n > 0 && c.OutOfOrder == 0 && Compare(rel.Version, c.Releases[n-1].Version) > 0 {
			c.OutOfOrder = item.Line
		}
		c.lines[key] = item.Line
		c.Releases = append(c.Releases, rel)
	}
	sort.SliceStable(c.Releases, func(i, j int) bool {
		return Compare(c.Releases[i].Version, c.Releases[j].Version) > 0
	})
	return c, nil
}

// document returns the root node of the single YAML document in data.
func document(data []byte) (*yaml.Node, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errAt(0, "the file is empty")
		}
		return nil, syntaxError(err)
	}
	if err := dec.Decode(&yaml.Node{}); !errors.Is(err, io.EOF) {
		return nil, errAt(0, "the file must hold one YAML document")
	}
	return doc.Content[0], nil
}

// syntaxLine matches the position the YAML library puts in front of a message.
var syntaxLine = regexp.MustCompile(`^line (\d+): `)

// syntaxError turns an error of the YAML library into an *Error.
func syntaxError(err error) error {
	msg := strings.TrimPrefix(err.Error(), "yaml: ")
	line := 0
	if m := syntaxLine.FindStringSubmatch(msg); m != nil {
		line, _ = strconv.Atoi(m[1])
		msg = msg[len(m[0]):]
	}
	return &Error{Line: line, Msg: msg, Cause: err}
}

// mapping returns the values of a mapping node by key. Keys outside allowed and
// repeated keys are errors.
func mapping(n *yaml.Node, what string, allowed ...string) (map[string]*yaml.Node, error) {
	if n.Kind != yaml.MappingNode {
		return nil, errAt(n.Line, "%s must be a mapping with the keys %s", what, strings.Join(allowed, ", "))
	}
	out := make(map[string]*yaml.Node, len(allowed))
	for i := 0; i+1 < len(n.Content); i += 2 {
		key := n.Content[i]
		known := false
		for _, a := range allowed {
			known = known || key.Value == a
		}
		if !known {
			return nil, errAt(key.Line, "unknown key %q", key.Value)
		}
		if out[key.Value] != nil {
			return nil, errAt(key.Line, "key %q appears twice", key.Value)
		}
		out[key.Value] = n.Content[i+1]
	}
	return out, nil
}

// text returns the value of a required scalar.
func text(n *yaml.Node, parentLine int, key string) (string, error) {
	if n == nil {
		return "", errAt(parentLine, "%s is missing", key)
	}
	if n.Kind != yaml.ScalarNode || n.Tag == "!!null" {
		return "", errAt(n.Line, "%s must be text", key)
	}
	return n.Value, nil
}

func release(n *yaml.Node) (Release, error) {
	var rel Release
	fields, err := mapping(n, "a release", "version", "date", "important", "notes")
	if err != nil {
		return rel, err
	}
	if rel.Version, err = text(fields["version"], n.Line, "version"); err != nil {
		return rel, err
	}
	if !ValidVersion(rel.Version) {
		return rel, errAt(fields["version"].Line, "version %q is not a semantic version such as 1.2.0", rel.Version)
	}
	if d := fields["date"]; d != nil {
		if rel.Date, err = text(d, n.Line, "date"); err != nil {
			return rel, err
		}
		if _, err := time.Parse(time.DateOnly, rel.Date); err != nil {
			return rel, errAt(d.Line, "date %q is not a date such as 2026-12-31", rel.Date)
		}
	}
	if i := fields["important"]; i != nil {
		if i.Kind != yaml.ScalarNode || i.Tag != "!!bool" || i.Decode(&rel.Important) != nil {
			return rel, errAt(i.Line, "important must be true or false")
		}
	}
	notes, err := text(fields["notes"], n.Line, "notes")
	if err != nil {
		return rel, err
	}
	// The limit counts the text alone: a YAML block adds a line break at its end.
	if rel.Notes = strings.TrimSpace(notes); rel.Notes == "" {
		return rel, errAt(fields["notes"].Line, "the notes of %s are empty", rel.Version)
	}
	if len(rel.Notes) > MaxNoteSize {
		return rel, errAt(fields["notes"].Line, "the notes of %s are %d bytes, over the limit of %d", rel.Version, len(rel.Notes), MaxNoteSize)
	}
	return rel, nil
}

// trailingSpace matches blanks at the end of a line. They mean nothing in a note,
// and YAML cannot write text that has them in the readable block form.
var trailingSpace = regexp.MustCompile(`(?m)[ \t]+$`)

// Render writes releases as a changelog.yaml, in the order given.
func Render(releases []Release) ([]byte, error) {
	type entry struct {
		Version   string    `yaml:"version"`
		Date      string    `yaml:"date,omitempty"`
		Important bool      `yaml:"important,omitempty"`
		Notes     yaml.Node `yaml:"notes"`
	}
	doc := struct {
		APIVersion string  `yaml:"apiVersion"`
		Releases   []entry `yaml:"releases"`
	}{APIVersion: APIVersion, Releases: make([]entry, 0, len(releases))}
	for _, r := range releases {
		doc.Releases = append(doc.Releases, entry{
			Version: r.Version, Date: r.Date, Important: r.Important,
			Notes: yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Style: yaml.LiteralStyle, Value: trailingSpace.ReplaceAllString(strings.TrimSpace(r.Notes), "") + "\n"},
		})
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, fmt.Errorf("render %s: %w", FileName, err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("render %s: %w", FileName, err)
	}
	return buf.Bytes(), nil
}
