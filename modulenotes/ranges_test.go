package modulenotes

import (
	"fmt"
	"slices"
	"testing"
)

func testChangelog() *Changelog {
	return &Changelog{Releases: []Release{
		{Version: "3.0.0", Notes: "c"},
		{Version: "2.0.0", Important: true, Notes: "b"},
		{Version: "2.0.0-rc.1", Notes: "rc"},
		{Version: "1.0.0", Important: true, Notes: "a"},
	}}
}

func versions(rs []Release) []string {
	var out []string
	for _, r := range rs {
		out = append(out, r.Version)
	}
	return out
}

func TestBetween(t *testing.T) {
	c := testChangelog()
	cases := []struct {
		installed, target string
		want              []string
	}{
		{"1.0.0", "3.0.0", []string{"3.0.0", "2.0.0", "2.0.0-rc.1"}},
		{"1.0.0", "2.0.0", []string{"2.0.0", "2.0.0-rc.1"}},
		{"2.0.0-rc.1", "2.0.0", []string{"2.0.0"}},
		{"3.0.0", "3.0.0", nil},
		{"3.0.0", "1.0.0", nil},
		{"not-a-version", "1.0.0", []string{"1.0.0"}},
	}
	for _, tc := range cases {
		if got := versions(c.Between(tc.installed, tc.target)); !slices.Equal(got, tc.want) {
			t.Errorf("Between(%s, %s) = %v, want %v", tc.installed, tc.target, got, tc.want)
		}
	}
}

func TestMissing(t *testing.T) {
	c := testChangelog()
	offered := []string{"3.1.0", "3.0.0", "2.5.0", "2.0.0", "1.0.0", "0.9.0"}
	if got := c.Missing("1.0.0", "3.1.0", offered); !slices.Equal(got, []string{"3.1.0", "2.5.0"}) {
		t.Errorf("Missing = %v", got)
	}
	// Build metadata does not make another version.
	if got := c.Missing("1.0.0", "3.0.0+build.2", nil); got != nil {
		t.Errorf("Missing with build metadata = %v", got)
	}
	if got := c.Missing("1.0.0", "3.1.0+b", []string{"3.1.0", "2.5.0+a", "2.5.0"}); !slices.Equal(got, []string{"3.1.0+b", "2.5.0+a"}) {
		t.Errorf("Missing with the same version twice = %v", got)
	}
	if got := c.Missing("3.1.0", "3.1.0", offered); got != nil {
		t.Errorf("Missing for the installed version = %v", got)
	}
}

func TestImportantVersions_IsCapped(t *testing.T) {
	if got := testChangelog().ImportantVersions(); !slices.Equal(got, []string{"2.0.0", "1.0.0"}) {
		t.Errorf("ImportantVersions = %v", got)
	}
	c := &Changelog{}
	for i := MaxImportantListed + 5; i > 0; i-- {
		c.Releases = append(c.Releases, Release{Version: fmt.Sprintf("1.%d.0", i), Important: true, Notes: "x"})
	}
	got := c.ImportantVersions()
	if len(got) != MaxImportantListed || got[0] != "1.55.0" || got[len(got)-1] != "1.6.0" {
		t.Errorf("capped list: %d entries, %s to %s", len(got), got[0], got[len(got)-1])
	}
}

func TestNeedsConfirmation(t *testing.T) {
	important := []string{"2.0.0", "1.0.0"}
	full := make([]string, 0, MaxImportantListed)
	for i := MaxImportantListed; i > 0; i-- {
		full = append(full, fmt.Sprintf("5.%d.0", i))
	}
	cases := []struct {
		name              string
		state             State
		important         []string
		installed, target string
		want              bool
	}{
		{"important in the range", StateAvailable, important, "1.0.0", "3.0.0", true},
		{"important is the target", StateAvailable, important, "1.5.0", "2.0.0", true},
		{"important already installed", StateAvailable, important, "2.0.0", "3.0.0", false},
		{"important above the target", StateAvailable, important, "1.0.0", "1.9.0", false},
		{"nothing important", StateAvailable, nil, "1.0.0", "3.0.0", false},
		{"below a full list", StateAvailable, full, "4.0.0", "4.5.0", true},
		{"inside a full list, nothing passed", StateAvailable, full, "5.50.0", "5.51.0", false},
		{"no file", StateNone, nil, "1.0.0", "2.0.0", false},
		{"unknown", StateUnknown, nil, "1.0.0", "2.0.0", false},
		{"damaged", StateInvalid, nil, "1.0.0", "2.0.0", true},
		{"unverified", StateUnverified, nil, "1.0.0", "2.0.0", true},
		{"damaged, same version", StateInvalid, nil, "1.0.0", "1.0.0", false},
		{"important, going back", StateAvailable, important, "3.0.0", "1.0.0", false},
	}
	for _, tc := range cases {
		if got := NeedsConfirmation(tc.state, tc.important, tc.installed, tc.target); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestFingerprint_ChangesWithWhatIsShown(t *testing.T) {
	base := []Release{{Version: "2.0.0", Notes: "a"}, {Version: "1.0.0", Notes: "b"}}
	same := Fingerprint(slices.Clone(base))
	if Fingerprint(base) != same {
		t.Fatal("the same notes give two fingerprints")
	}
	for name, change := range map[string]func([]Release){
		"text":      func(r []Release) { r[0].Notes = "c" },
		"version":   func(r []Release) { r[0].Version = "2.0.1" },
		"important": func(r []Release) { r[1].Important = true },
		"date":      func(r []Release) { r[1].Date = "2026-01-01" },
	} {
		changed := slices.Clone(base)
		change(changed)
		if Fingerprint(changed) == same {
			t.Errorf("a changed %s keeps the fingerprint", name)
		}
	}
	if Fingerprint(base[:1]) == same || Fingerprint(nil) == same {
		t.Error("fewer notes keep the fingerprint")
	}
}

func TestValidVersion(t *testing.T) {
	for v, want := range map[string]bool{
		"1.2.3": true, "1.2.3-rc.1": true, "1.2.3+b": true, "1.2.3-rc.1+b": true,
		"1.2": false, "v1.2.3": false, "": false, "01.2.3": false, "1.2.3 ": false,
	} {
		if got := ValidVersion(v); got != want {
			t.Errorf("ValidVersion(%q) = %v", v, got)
		}
	}
}
