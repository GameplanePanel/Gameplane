package icu

import (
	"errors"
	"strings"
	"testing"
)

// A message may nest tags and options up to MaxNestingDepth; one level more
// is a syntax error, so a hostile locale file cannot drive the recursive
// parser arbitrarily deep.
func TestParseNestingDepthLimit(t *testing.T) {
	nestTags := func(n int) string {
		return strings.Repeat("<b>", n) + "x" + strings.Repeat("</b>", n)
	}
	nestSelects := func(n int) string {
		return strings.Repeat("{a, select, other {", n) + "x" + strings.Repeat("}}", n)
	}
	for _, build := range []struct {
		name string
		fn   func(int) string
	}{{"tags", nestTags}, {"select options", nestSelects}} {
		t.Run(build.name, func(t *testing.T) {
			if _, err := Parse(build.fn(MaxNestingDepth)); err != nil {
				t.Fatalf("%d levels must parse: %v", MaxNestingDepth, err)
			}
			_, err := Parse(build.fn(MaxNestingDepth + 1))
			var syntax *SyntaxError
			if !errors.As(err, &syntax) || !strings.Contains(syntax.Msg, "nested more than") {
				t.Fatalf("%d levels: err = %v, want a nesting SyntaxError", MaxNestingDepth+1, err)
			}
		})
	}
}

// The size of a module locale file (900 KiB) allows about 300,000 unclosed
// tags; the parser must stop at the limit instead of recursing through them.
func TestParseDeepUnclosedTagsStopAtLimit(t *testing.T) {
	_, err := Parse(strings.Repeat("<b>", 300_000))
	var syntax *SyntaxError
	if !errors.As(err, &syntax) || !strings.Contains(syntax.Msg, "nested more than") {
		t.Fatalf("err = %v, want a nesting SyntaxError", err)
	}
	if want := 3 * MaxNestingDepth; syntax.Offset != want {
		t.Fatalf("stopped at offset %d, want %d (the first tag past the limit)", syntax.Offset, want)
	}
}
