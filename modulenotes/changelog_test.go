package modulenotes

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func file(releases string) []byte {
	return []byte("apiVersion: " + APIVersion + "\nreleases:\n" + releases)
}

func TestParse_ReadsReleasesNewestFirst(t *testing.T) {
	c, err := Parse(file(`  - version: 2.0.0
    date: 2026-12-25
    important: true
    notes: |
      Copy the world **before** you update.

      1. Save.
  - version: 1.0.6
    notes: Refreshed the image.
`), "2.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if c.OutOfOrder != 0 || len(c.Releases) != 2 {
		t.Fatalf("changelog = %+v", c)
	}
	want := Release{Version: "2.0.0", Date: "2026-12-25", Important: true, Notes: "Copy the world **before** you update.\n\n1. Save."}
	if c.Releases[0] != want {
		t.Errorf("first release = %+v, want %+v", c.Releases[0], want)
	}
	if got := c.Releases[1]; got.Important || got.Date != "" || got.Notes != "Refreshed the image." {
		t.Errorf("second release = %+v", got)
	}
}

func TestParse_SortsAndReportsOrder(t *testing.T) {
	c, err := Parse(file("  - {version: 1.0.0, notes: a}\n  - {version: 1.10.0, notes: b}\n  - {version: 1.9.0, notes: c}\n"), "")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range c.Releases {
		got = append(got, r.Version)
	}
	if strings.Join(got, " ") != "1.10.0 1.9.0 1.0.0" {
		t.Errorf("order = %v", got)
	}
	if c.OutOfOrder != 4 {
		t.Errorf("OutOfOrder = %d, want 4", c.OutOfOrder)
	}
}

func TestParse_Refuses(t *testing.T) {
	many := strings.Builder{}
	for i := 0; i <= MaxReleases; i++ {
		fmt.Fprintf(&many, "  - {version: 1.0.%d, notes: a}\n", i)
	}
	cases := map[string]struct {
		data []byte
		line int
		want string
	}{
		"empty file":          {[]byte(""), 0, "empty"},
		"only a comment":      {[]byte("# nothing\n"), 0, "empty"},
		"not YAML":            {[]byte("releases: [\n"), 1, "did not find"},
		"unknown anchor":      {file("  - {version: 1.0.0, notes: *x}\n"), 0, "unknown anchor"},
		"not a mapping":       {[]byte("- a\n"), 1, "must be a mapping"},
		"two documents":       {append(file("  - {version: 1.0.0, notes: a}\n"), []byte("---\na: b\n")...), 0, "one YAML document"},
		"no apiVersion":       {[]byte("releases: []\n"), 1, "apiVersion is missing"},
		"other apiVersion":    {[]byte("apiVersion: v2\nreleases: []\n"), 1, "apiVersion must be"},
		"no releases":         {[]byte("apiVersion: " + APIVersion + "\n"), 1, "releases is missing"},
		"releases not a list": {[]byte("apiVersion: " + APIVersion + "\nreleases: a\n"), 2, "must be a list"},
		"unknown key":         {[]byte("apiVersion: " + APIVersion + "\nreleases: []\nfoo: 1\n"), 3, `unknown key "foo"`},
		"repeated key":        {file("  - {version: 1.0.0, version: 1.0.1, notes: a}\n"), 3, "appears twice"},
		"release not mapping": {file("  - 1.0.0\n"), 3, "must be a mapping"},
		"unknown release key": {file("  - {version: 1.0.0, note: a}\n"), 3, `unknown key "note"`},
		"no version":          {file("  - {notes: a}\n"), 3, "version is missing"},
		"null version":        {file("  - {version: , notes: a}\n"), 3, "version must be text"},
		"short version":       {file("  - {version: \"1.2\", notes: a}\n"), 3, "not a semantic version"},
		"v prefix":            {file("  - {version: v1.2.0, notes: a}\n"), 3, "not a semantic version"},
		"repeated version":    {file("  - {version: 1.0.0, notes: a}\n  - {version: 1.0.0+b, notes: a}\n"), 4, "already described on line 3"},
		"above the module":    {file("  - {version: 3.0.0, notes: a}\n"), 3, "newer than the module"},
		"bad date":            {file("  - {version: 1.0.0, date: 25/12/2026, notes: a}\n"), 3, "not a date"},
		"date not text":       {file("  - {version: 1.0.0, date: [1], notes: a}\n"), 3, "date must be text"},
		"bad important":       {file("  - {version: 1.0.0, important: maybe, notes: a}\n"), 3, "true or false"},
		"no notes":            {file("  - {version: 1.0.0}\n"), 3, "notes is missing"},
		"blank notes":         {file("  - {version: 1.0.0, notes: \"  \"}\n"), 3, "are empty"},
		"notes not text":      {file("  - {version: 1.0.0, notes: [a]}\n"), 3, "notes must be text"},
		"note too long":       {file("  - {version: 1.0.0, notes: " + strings.Repeat("a", MaxNoteSize+1) + "}\n"), 3, "over the limit"},
		"too many releases":   {file(many.String()), 3, "over the limit"},
		"file too large":      {[]byte("# " + strings.Repeat("a", MaxFileSize)), 0, "over the limit"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Parse(tc.data, "2.0.0")
			var e *Error
			if !errors.As(err, &e) {
				t.Fatalf("error = %v, want *Error", err)
			}
			if e.Line != tc.line || !strings.Contains(e.Msg, tc.want) {
				t.Errorf("error = line %d %q, want line %d with %q", e.Line, e.Msg, tc.line, tc.want)
			}
		})
	}
}

func TestParse_AcceptsTheLimits(t *testing.T) {
	many := strings.Builder{}
	for i := MaxReleases; i > 0; i-- {
		fmt.Fprintf(&many, "  - {version: 1.0.%d, notes: a}\n", i)
	}
	if _, err := Parse(file(many.String()), ""); err != nil {
		t.Errorf("%d releases: %v", MaxReleases, err)
	}
	if _, err := Parse(file("  - {version: 1.0.0-rc.1, notes: "+strings.Repeat("a", MaxNoteSize)+"}\n"), ""); err != nil {
		t.Errorf("note at the limit: %v", err)
	}
	data := file("  - {version: 1.0.0, notes: a}\n")
	data = append(data, []byte("#"+strings.Repeat("a", MaxFileSize-len(data)-1))...)
	if _, err := Parse(data, ""); err != nil {
		t.Errorf("file at the limit: %v", err)
	}
}

func TestError_NamesTheLine(t *testing.T) {
	if got := (&Error{Line: 3, Msg: "bad"}).Error(); got != "changelog.yaml line 3: bad" {
		t.Errorf("with a line: %q", got)
	}
	if got := (&Error{Msg: "bad"}).Error(); got != "changelog.yaml: bad" {
		t.Errorf("without a line: %q", got)
	}
}

func TestRender_RoundTrips(t *testing.T) {
	in := []Release{
		{Version: "2.0.0", Date: "2026-12-25", Important: true, Notes: "Do this:\n\n```sh\ncp -a /a/. /b/ # copy\n```\n\n- \"quoted\": yes"},
		{Version: "1.0.0", Notes: "First version."},
	}
	data, err := Render(in)
	if err != nil {
		t.Fatal(err)
	}
	c, err := Parse(data, "2.0.0")
	if err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	if len(c.Releases) != 2 || c.Releases[0] != in[0] || c.Releases[1] != in[1] {
		t.Errorf("read back %+v\n%s", c.Releases, data)
	}
}

func TestRender_DropsTrailingBlanks(t *testing.T) {
	data, err := Render([]Release{{Version: "1.0.0", Notes: "one  \ntwo\t\n"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "notes: |\n      one\n      two\n") {
		t.Errorf("rendered:\n%s", data)
	}
}

func TestRender_NoteAtTheLimitReadsBack(t *testing.T) {
	note := strings.Repeat("a", MaxNoteSize)
	data, err := Render([]Release{{Version: "1.0.0", Notes: note}})
	if err != nil {
		t.Fatal(err)
	}
	c, err := Parse(data, "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if c.Releases[0].Notes != note {
		t.Errorf("the note reads back as %d bytes, want %d", len(c.Releases[0].Notes), len(note))
	}
}

func TestParse_KeepsTheYAMLError(t *testing.T) {
	_, err := Parse([]byte("a: [\n"), "")
	var e *Error
	if !errors.As(err, &e) || errors.Unwrap(e) == nil {
		t.Errorf("error %v does not wrap the YAML library's error", err)
	}
}
