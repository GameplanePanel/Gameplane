package themepkg

import "testing"

// A URL parser drops control characters in front of a reference, so one of
// them before "//host" must not hide an external reference from the check.
func TestSanitizeCSSRefusesControlCharacters(t *testing.T) {
	for _, css := range []string{
		".a{background:url(\"\x01//evil.example/x\")}",
		".a{background:url('\x1f//evil.example/x')}",
		".a{background:url(\x02//evil.example/x)}",
		".a{color:red}\x00",
	} {
		p, ok := SanitizeCSS(css)
		if ok || p.Rule != RuleCSSRemote {
			t.Errorf("SanitizeCSS(%q) = %+v, %v, want rule %s", css, p, ok, RuleCSSRemote)
		}
	}
	// The url() check trims a vertical tab, so it refuses this one first.
	if p, ok := SanitizeCSS(".a{background:url(\x0b//evil.example/x)}"); ok || p.Rule != RuleCSSURL {
		t.Errorf("vertical tab: got %+v, %v, want rule %s", p, ok, RuleCSSURL)
	}
	if p, _ := SanitizeCSS(".a{}\n.b{background:url(\"\x01//evil.example/x\")}"); p.Line != 2 {
		t.Errorf("line = %d, want 2", p.Line)
	}
}

func TestSanitizeCSSAllowsCSSWhiteSpace(t *testing.T) {
	if p, ok := SanitizeCSS(".a{\r\n\tcolor: red;\f}\n"); !ok {
		t.Errorf("SanitizeCSS refused CSS white space: %+v", p)
	}
}
