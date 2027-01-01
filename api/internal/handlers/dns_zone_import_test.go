// Unit tests (no build tag) of dns_zone_import.go: the master-file parser and
// its helpers, and the import route over fake clients.

package handlers

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
)

// rejectedReasons lists the reasons of a parse result in order.
func rejectedReasons(res zoneFileParse) []string {
	out := make([]string, 0, len(res.rejected))
	for _, r := range res.rejected {
		out = append(out, r.Reason)
	}
	return out
}

func TestParseZoneFileAccepts(t *testing.T) {
	const zone = "example.com"
	tests := []struct {
		name        string
		text        string
		defaultTTL  int64
		wantRecs    []dnsRecord
		wantIgnored int
	}{
		{
			name:       "records take the default ttl, absolute and relative names",
			text:       "www IN A 192.0.2.1\nmc.example.com. IN A 192.0.2.2\n@ IN TXT \"hello\"\n",
			defaultTTL: 900,
			wantRecs: []dnsRecord{
				{Name: "www.example.com", Type: "A", TTL: 900, Values: []string{"192.0.2.1"}},
				{Name: "mc.example.com", Type: "A", TTL: 900, Values: []string{"192.0.2.2"}},
				{Name: "example.com", Type: "TXT", TTL: 900, Values: []string{"hello"}},
			},
		},
		{
			name:       "ttl directive and per-record ttl in either order with class",
			text:       "$TTL 600\na IN A 192.0.2.1\nb 120 IN A 192.0.2.2\nc IN 180 A 192.0.2.3\nd 240 A 192.0.2.4\n",
			defaultTTL: 300,
			wantRecs: []dnsRecord{
				{Name: "a.example.com", Type: "A", TTL: 600, Values: []string{"192.0.2.1"}},
				{Name: "b.example.com", Type: "A", TTL: 120, Values: []string{"192.0.2.2"}},
				{Name: "c.example.com", Type: "A", TTL: 180, Values: []string{"192.0.2.3"}},
				{Name: "d.example.com", Type: "A", TTL: 240, Values: []string{"192.0.2.4"}},
			},
		},
		{
			name:       "lower case directives, classes and types",
			text:       "$ttl 700\nwww in a 192.0.2.1\nmail in mx 10 mx.example.com.\n",
			defaultTTL: 300,
			wantRecs: []dnsRecord{
				{Name: "www.example.com", Type: "A", TTL: 700, Values: []string{"192.0.2.1"}},
				{Name: "mail.example.com", Type: "MX", TTL: 700, Values: []string{"10 mx.example.com."}},
			},
		},
		{
			name:       "leading space inherits the owner and values of one name group",
			text:       "www 120 IN A 192.0.2.1\n\t120 IN A 192.0.2.2\n  120 A 192.0.2.3\n",
			defaultTTL: 300,
			wantRecs: []dnsRecord{
				{Name: "www.example.com", Type: "A", TTL: 120, Values: []string{"192.0.2.1", "192.0.2.2", "192.0.2.3"}},
			},
		},
		{
			name:       "origin below the zone changes relative names and at sign",
			text:       "$ORIGIN sub.example.com.\nhost IN A 192.0.2.1\n@ IN A 192.0.2.2\n$ORIGIN @\nback IN A 192.0.2.3\n",
			defaultTTL: 300,
			wantRecs: []dnsRecord{
				{Name: "host.sub.example.com", Type: "A", TTL: 300, Values: []string{"192.0.2.1"}},
				{Name: "sub.example.com", Type: "A", TTL: 300, Values: []string{"192.0.2.2"}},
				{Name: "back.sub.example.com", Type: "A", TTL: 300, Values: []string{"192.0.2.3"}},
			},
		},
		{
			name:        "soa and apex ns are counted and not imported",
			text:        "@ IN SOA ns1.example.com. host.example.com. 1 3600 600 86400 300\n@ IN NS ns1.example.com.\nsub IN NS ns.other.net.\n",
			defaultTTL:  300,
			wantIgnored: 2,
			wantRecs: []dnsRecord{
				{Name: "sub.example.com", Type: "NS", TTL: 300, Values: []string{"ns.other.net."}},
			},
		},
		{
			name:        "soa across lines inside parentheses with comments",
			text:        "@ IN SOA ns1 host (\n  1 ; serial\n\n  3600 600 ; refresh retry\n  86400 300 )\nwww IN A 192.0.2.1\n",
			defaultTTL:  300,
			wantIgnored: 1,
			wantRecs: []dnsRecord{
				{Name: "www.example.com", Type: "A", TTL: 300, Values: []string{"192.0.2.1"}},
			},
		},
		{
			name:       "quoted strings keep spaces and semicolons, comments are dropped",
			text:       "; a comment line\n\ntxt IN TXT \"v=spf1 ; not a comment\" ; but this is\n",
			defaultTTL: 300,
			wantRecs: []dnsRecord{
				{Name: "txt.example.com", Type: "TXT", TTL: 300, Values: []string{"v=spf1 ; not a comment"}},
			},
		},
		{
			name:       "windows line endings",
			text:       "www IN A 192.0.2.1\r\nmc IN A 192.0.2.2\r\n",
			defaultTTL: 300,
			wantRecs: []dnsRecord{
				{Name: "www.example.com", Type: "A", TTL: 300, Values: []string{"192.0.2.1"}},
				{Name: "mc.example.com", Type: "A", TTL: 300, Values: []string{"192.0.2.2"}},
			},
		},
		{
			name:       "cname alone on its name and srv and caa",
			text:       "alias IN CNAME www.example.com.\n_minecraft._tcp IN SRV 0 5 25565 mc.example.com.\n@ IN CAA 0 issue \"letsencrypt.org\"\n",
			defaultTTL: 300,
			wantRecs: []dnsRecord{
				{Name: "alias.example.com", Type: "CNAME", TTL: 300, Values: []string{"www.example.com."}},
				{Name: "_minecraft._tcp.example.com", Type: "SRV", TTL: 300, Values: []string{"0 5 25565 mc.example.com."}},
				{Name: "example.com", Type: "CAA", TTL: 300, Values: []string{`0 issue "letsencrypt.org"`}},
			},
		},
		{name: "empty file", text: "", defaultTTL: 300},
		{name: "only comments and blanks", text: "; one\n\n   ; two\n", defaultTTL: 300},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := parseZoneFile(tc.text, zone, tc.defaultTTL)
			if len(res.rejected) != 0 {
				t.Fatalf("rejected = %+v, want none", res.rejected)
			}
			if res.rejected == nil {
				t.Fatal("rejected is nil, want an empty slice for the JSON response")
			}
			if res.ignored != tc.wantIgnored {
				t.Fatalf("ignored = %d, want %d", res.ignored, tc.wantIgnored)
			}
			if len(res.records) != len(tc.wantRecs) {
				t.Fatalf("records = %+v, want %+v", res.records, tc.wantRecs)
			}
			for i, want := range tc.wantRecs {
				got := res.records[i]
				if got.Name != want.Name || got.Type != want.Type || got.TTL != want.TTL || !slices.Equal(got.Values, want.Values) {
					t.Fatalf("record %d = %+v, want %+v", i, got, want)
				}
			}
		})
	}
}

func TestParseZoneFileRejects(t *testing.T) {
	const zone = "example.com"
	tests := []struct {
		name       string
		text       string
		wantReason string
		wantLine   int
		wantRecs   int
	}{
		{name: "unbalanced parentheses", text: "www IN TXT ( \"a\"\n", wantReason: "unbalanced parentheses", wantLine: 1},
		{name: "origin without a name", text: "$ORIGIN\n", wantReason: "$ORIGIN takes one name", wantLine: 1},
		{name: "origin with two names", text: "$ORIGIN a b\n", wantReason: "$ORIGIN takes one name", wantLine: 1},
		{name: "origin outside the zone", text: "$ORIGIN other.com.\n", wantReason: "$ORIGIN must be the zone or a name below it", wantLine: 1},
		{name: "origin that only ends like the zone", text: "$ORIGIN notexample.com.\n", wantReason: "$ORIGIN must be the zone or a name below it", wantLine: 1},
		{name: "ttl directive without a number", text: "$TTL\n", wantReason: "$TTL takes a number of seconds", wantLine: 1},
		{name: "ttl directive with a word", text: "$TTL 1h\n", wantReason: "$TTL takes a number of seconds", wantLine: 1},
		{name: "ttl directive too large for a number", text: "$TTL 99999999999999999999\n", wantReason: "$TTL takes a number of seconds", wantLine: 1},
		{name: "unsupported directive", text: "$INCLUDE other.zone\n", wantReason: "directive $INCLUDE is not supported", wantLine: 1},
		{name: "no owner to inherit", text: "  IN A 192.0.2.1\n", wantReason: "no owner name to inherit", wantLine: 1},
		{name: "no record type after class", text: "www IN\n", wantReason: "no record type", wantLine: 1},
		{name: "no record type after ttl", text: "www 300\n", wantReason: "no record type", wantLine: 1},
		{name: "type that cannot be imported", text: "www IN PTR host.example.com.\n", wantReason: "type PTR cannot be imported", wantLine: 1},
		{name: "invalid name", text: "bad!name IN A 192.0.2.1\n", wantReason: "name bad!name.example.com is not a valid DNS name", wantLine: 1},
		{name: "name outside the zone", text: "www.other.com. IN A 192.0.2.1\n", wantReason: "name is outside the zone", wantLine: 1},
		{name: "ttl below the range", text: "www 30 IN A 192.0.2.1\n", wantReason: "ttl must be between 60 and 86400 seconds", wantLine: 1},
		{name: "ttl above the range", text: "www 86401 IN A 192.0.2.1\n", wantReason: "ttl must be between 60 and 86400 seconds", wantLine: 1},
		{name: "no record data", text: "www IN A\n", wantReason: "no record data", wantLine: 1},
		{name: "value too long", text: "www IN TXT " + strings.Repeat("x", 1025) + "\n", wantReason: "value is longer than 1024 characters", wantLine: 1},
		{name: "value of the wrong syntax", text: "www IN A 2001:db8::1\n", wantReason: "must be an IPv4 address for an A record", wantLine: 1},
		{name: "cname at the apex", text: "@ IN CNAME other.example.com.\n", wantReason: "a CNAME cannot sit at the zone apex", wantLine: 1},
		{name: "cname after data", text: "www IN A 192.0.2.1\nwww IN CNAME t.example.com.\n", wantReason: "a CNAME must be the only record for its name", wantLine: 2, wantRecs: 1},
		{name: "second cname", text: "c IN CNAME a.example.com.\nc IN CNAME b.example.com.\n", wantReason: "a CNAME must be the only record for its name", wantLine: 2, wantRecs: 1},
		{name: "data after cname", text: "c IN CNAME a.example.com.\nc IN A 192.0.2.1\n", wantReason: "a name with a CNAME cannot hold other records", wantLine: 2, wantRecs: 1},
		{name: "origin that is not a DNS name", text: "$ORIGIN bad!name.example.com.\n", wantReason: "$ORIGIN must be a valid DNS name of at most 253 characters", wantLine: 1},
		{name: "origin longer than 253 characters", text: "$ORIGIN " + strings.Repeat("a.", 130) + "example.com.\n", wantReason: "$ORIGIN must be a valid DNS name of at most 253 characters", wantLine: 1},
		{name: "chaos class", text: "txt CH TXT \"hello\"\n", wantReason: "class CH cannot be imported", wantLine: 1},
		{name: "hesiod class after a ttl", text: "www 300 hs A 192.0.2.1\n", wantReason: "class HS cannot be imported", wantLine: 1},
		{name: "unterminated quoted string", text: "txt IN TXT \"hello\n", wantReason: "unterminated quoted string", wantLine: 1},
		{name: "escaped quote leaves the string open", text: "txt IN TXT \"a\\\"\n", wantReason: "unterminated quoted string", wantLine: 1},
		{name: "close parenthesis without an open one", text: "www IN A 192.0.2.1 )\n", wantReason: "unbalanced parentheses", wantLine: 1},
		{name: "close before open on one line", text: "www IN A ) ( 192.0.2.1 )\n", wantReason: "unbalanced parentheses", wantLine: 1},
		{name: "ttl differs inside a group", text: "www 120 IN A 192.0.2.1\nwww 240 IN A 192.0.2.2\n", wantReason: "ttl differs from the earlier record of the same name and type", wantLine: 2, wantRecs: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := parseZoneFile(tc.text, zone, 300)
			if len(res.rejected) != 1 {
				t.Fatalf("rejected = %+v, want exactly one", res.rejected)
			}
			got := res.rejected[0]
			if got.Reason != tc.wantReason || got.Line != tc.wantLine {
				t.Fatalf("rejected = %+v, want line %d reason %q", got, tc.wantLine, tc.wantReason)
			}
			if len(res.records) != tc.wantRecs {
				t.Fatalf("records = %+v, want %d", res.records, tc.wantRecs)
			}
		})
	}
}

func TestParseZoneFileOverflowingTTLIsRejected(t *testing.T) {
	res := parseZoneFile("www 99999999999999999999 IN A 192.0.2.1\n", "example.com", 300)
	if len(res.records) != 0 {
		t.Fatalf("records = %+v, want none", res.records)
	}
	if len(res.rejected) != 1 || res.rejected[0].Line != 1 || !strings.Contains(res.rejected[0].Reason, "cannot be imported") {
		t.Fatalf("rejected = %+v, want line 1 rejected as not importable", res.rejected)
	}
}

func TestParseZoneFileQualifiesRelativeTargets(t *testing.T) {
	text := strings.Join([]string{
		"@ IN MX 10 mail",
		"www IN CNAME mail",
		"_minecraft._tcp IN SRV 0 5 25565 mc",
		"sub IN NS ns.sub",
		"abs IN CNAME target.other.net.",
		"$ORIGIN eu.example.com.",
		"alias IN CNAME host",
		"top IN CNAME @",
		"",
	}, "\n")
	res := parseZoneFile(text, "example.com", 300)
	if len(res.rejected) != 0 {
		t.Fatalf("rejected = %+v, want none", res.rejected)
	}
	want := map[string]string{
		"example.com":                 "10 mail.example.com",
		"www.example.com":             "mail.example.com",
		"_minecraft._tcp.example.com": "0 5 25565 mc.example.com",
		"sub.example.com":             "ns.sub.example.com",
		"abs.example.com":             "target.other.net.",
		"alias.eu.example.com":        "host.eu.example.com",
		"top.eu.example.com":          "eu.example.com",
	}
	if len(res.records) != len(want) {
		t.Fatalf("records = %+v, want %d", res.records, len(want))
	}
	for _, r := range res.records {
		if len(r.Values) != 1 || r.Values[0] != want[r.Name] {
			t.Errorf("record %s %s = %v, want %q", r.Name, r.Type, r.Values, want[r.Name])
		}
	}
}

func TestQualifyZoneTarget(t *testing.T) {
	tests := []struct {
		name, typ, rdata, origin, want string
	}{
		{"cname relative", "CNAME", "mail", "example.org", "mail.example.org"},
		{"cname at sign", "CNAME", "@", "example.org", "example.org"},
		{"cname trailing dot kept", "CNAME", "mail.example.net.", "example.org", "mail.example.net."},
		{"cname upper case is lowered", "CNAME", "MAIL", "example.org", "mail.example.org"},
		{"ns relative", "NS", "ns1", "example.org", "ns1.example.org"},
		{"mx relative", "MX", "10 mail", "example.org", "10 mail.example.org"},
		{"mx at sign", "MX", "10 @", "example.org", "10 example.org"},
		{"mx trailing dot kept", "MX", "10 mail.example.net.", "example.org", "10 mail.example.net."},
		{"srv relative", "SRV", "0 5 25565 mc", "example.org", "0 5 25565 mc.example.org"},
		{"srv trailing dot kept", "SRV", "0 5 25565 mc.example.net.", "example.org", "0 5 25565 mc.example.net."},
		{"origin below the zone", "CNAME", "host", "eu.example.org", "host.eu.example.org"},
		{"cname with two fields unchanged", "CNAME", "a b", "example.org", "a b"},
		{"mx with one field unchanged", "MX", "mail", "example.org", "mail"},
		{"mx with three fields unchanged", "MX", "10 mail extra", "example.org", "10 mail extra"},
		{"srv with three fields unchanged", "SRV", "1 2 3", "example.org", "1 2 3"},
		{"empty data unchanged", "CNAME", "", "example.org", ""},
		{"A unchanged", "A", "192.0.2.1", "example.org", "192.0.2.1"},
		{"TXT unchanged", "TXT", "mail", "example.org", "mail"},
		{"CAA unchanged", "CAA", "0 issue ca", "example.org", "0 issue ca"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := qualifyZoneTarget(tc.typ, tc.rdata, tc.origin); got != tc.want {
				t.Fatalf("qualifyZoneTarget(%s, %q, %q) = %q, want %q", tc.typ, tc.rdata, tc.origin, got, tc.want)
			}
		})
	}
}

func TestParseZoneFileRejectedKeepsTheRest(t *testing.T) {
	text := "good IN A 192.0.2.1\nbad IN A nope\nalso-good IN A 192.0.2.2\nPTR-less IN PTR x.\n"
	res := parseZoneFile(text, "example.com", 300)
	if len(res.records) != 2 || res.records[0].Name != "good.example.com" || res.records[1].Name != "also-good.example.com" {
		t.Fatalf("records = %+v", res.records)
	}
	if reasons := rejectedReasons(res); len(reasons) != 2 {
		t.Fatalf("rejected = %v, want two", reasons)
	}
	if res.rejected[0].Line != 2 || res.rejected[1].Line != 4 {
		t.Fatalf("rejected lines = %d, %d, want 2 and 4", res.rejected[0].Line, res.rejected[1].Line)
	}
}

func TestParseZoneFileTooManyValues(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 33; i++ {
		fmt.Fprintf(&b, "www IN A 192.0.2.%d\n", i)
	}
	res := parseZoneFile(b.String(), "example.com", 300)
	if len(res.records) != 1 || len(res.records[0].Values) != 32 {
		t.Fatalf("records = %+v, want one set of 32 values", res.records)
	}
	if len(res.rejected) != 1 || res.rejected[0].Line != 33 || !strings.Contains(res.rejected[0].Reason, "more than 32 values") {
		t.Fatalf("rejected = %+v, want the 33rd line", res.rejected)
	}
}

func TestParseZoneFileTruncatesRejectedText(t *testing.T) {
	long := "www IN PTR " + strings.Repeat("h", 300)
	res := parseZoneFile(long+"\n", "example.com", 300)
	if len(res.rejected) != 1 {
		t.Fatalf("rejected = %+v, want one", res.rejected)
	}
	if got := len(res.rejected[0].Text); got != 200 {
		t.Fatalf("rejected text length = %d, want 200", got)
	}
}

func TestTokenizeZoneLine(t *testing.T) {
	tests := []struct {
		name      string
		line      string
		want      []string
		wantDelta int
	}{
		{name: "blank", line: "   \t ", want: nil},
		{name: "plain tokens", line: "www  IN\tA 192.0.2.1", want: []string{"www", "IN", "A", "192.0.2.1"}},
		{name: "comment only", line: "; nothing", want: nil},
		{name: "trailing comment", line: "www A 1.2.3.4 ; hi", want: []string{"www", "A", "1.2.3.4"}},
		{name: "comment glued to a token", line: "www;c", want: []string{"www"}},
		{name: "quoted string with spaces", line: `t TXT "a b"`, want: []string{"t", "TXT", `"a b"`}},
		{name: "semicolon and parentheses in quotes", line: `t TXT "a;(b)"`, want: []string{"t", "TXT", `"a;(b)"`}},
		{name: "quote glued to a token", line: `x"a b"y`, want: []string{`x"a b"y`}},
		{name: "open parenthesis", line: "a ( b", want: []string{"a", "b"}, wantDelta: 1},
		{name: "close parenthesis", line: "c )", want: []string{"c"}, wantDelta: -1},
		{name: "balanced on one line", line: "(a b)", want: []string{"a", "b"}},
		{name: "two opens", line: "((x", want: []string{"x"}, wantDelta: 2},
		{name: "carriage return", line: "a b\r", want: []string{"a", "b"}},
		{name: "paren after comment is ignored", line: "a ; (", want: []string{"a"}},
		{name: "escaped quote stays in the string", line: `t TXT "a\";b"`, want: []string{"t", "TXT", `"a\";b"`}},
		{name: "comment after an escaped quote and the closing one", line: `t TXT "a\"" ; c`, want: []string{"t", "TXT", `"a\""`}},
		{name: "escaped semicolon outside quotes", line: `t TXT a\;b`, want: []string{"t", "TXT", `a\;b`}},
		{name: "escaped parenthesis is data", line: `t TXT a\(b`, want: []string{"t", "TXT", `a\(b`}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, delta := tokenizeZoneLine(tc.line)
			if !slices.Equal(got, tc.want) || delta != tc.wantDelta {
				t.Fatalf("tokenizeZoneLine(%q) = %q, %d, want %q, %d", tc.line, got, delta, tc.want, tc.wantDelta)
			}
		})
	}
}

func TestSplitZoneEntries(t *testing.T) {
	t.Run("skips blank and comment lines and keeps line numbers", func(t *testing.T) {
		got := splitZoneEntries("; header\n\nwww IN A 1.2.3.4\n  ; indented comment\n\tIN A 1.2.3.5\n")
		if len(got) != 2 {
			t.Fatalf("entries = %+v, want two", got)
		}
		if got[0].line != 3 || got[0].leadingSpace || got[0].text != "www IN A 1.2.3.4" {
			t.Fatalf("entry 0 = %+v", got[0])
		}
		if got[1].line != 5 || !got[1].leadingSpace || len(got[1].tokens) != 3 {
			t.Fatalf("entry 1 = %+v", got[1])
		}
	})
	t.Run("a group in parentheses is one entry", func(t *testing.T) {
		got := splitZoneEntries("@ IN SOA a b (\n 1 2\n 3 )\nwww IN A 1.2.3.4\n")
		if len(got) != 2 || got[0].line != 1 || got[0].open || len(got[0].tokens) != 8 || got[1].line != 4 {
			t.Fatalf("entries = %+v", got)
		}
	})
	t.Run("a stray close parenthesis starts nothing", func(t *testing.T) {
		got := splitZoneEntries("  )\nwww IN A 1.2.3.4\n")
		if len(got) != 1 || got[0].line != 2 || got[0].open {
			t.Fatalf("entries = %+v", got)
		}
	})
	t.Run("an open group at the end of the text is flagged", func(t *testing.T) {
		got := splitZoneEntries("a ( b\n c\n")
		if len(got) != 1 || !got[0].open || got[0].line != 1 || len(got[0].tokens) != 3 {
			t.Fatalf("entries = %+v", got)
		}
	})
	t.Run("an open parenthesis alone yields no entry", func(t *testing.T) {
		if got := splitZoneEntries("(\n"); len(got) != 0 {
			t.Fatalf("entries = %+v, want none", got)
		}
	})
}

func TestQualifyZoneName(t *testing.T) {
	tests := []struct{ name, origin, want string }{
		{"@", "example.com", "example.com"},
		{"WWW", "example.com", "www.example.com"},
		{"www.Example.com.", "other.org", "www.example.com"},
		{"rel.sub", "example.com", "rel.sub.example.com"},
		{"bare", "", "bare"},
		{"@", "", ""},
	}
	for _, tc := range tests {
		if got := qualifyZoneName(tc.name, tc.origin); got != tc.want {
			t.Errorf("qualifyZoneName(%q, %q) = %q, want %q", tc.name, tc.origin, got, tc.want)
		}
	}
}

func TestZoneFileDigitsAndText(t *testing.T) {
	for in, want := range map[string]bool{"": false, "0": true, "300": true, "30a": false, "-1": false, "1.5": false} {
		if got := zoneFileDigits(in); got != want {
			t.Errorf("zoneFileDigits(%q) = %v, want %v", in, got, want)
		}
	}
	if got := zoneFileText("short", 200); got != "short" {
		t.Errorf("zoneFileText(short) = %q", got)
	}
	if got := zoneFileText(strings.Repeat("a", 10), 10); len(got) != 10 {
		t.Errorf("zoneFileText at the limit = %q", got)
	}
	if got := zoneFileText(strings.Repeat("a", 11), 10); got != strings.Repeat("a", 10) {
		t.Errorf("zoneFileText over the limit = %q", got)
	}
}

func TestParseZoneTTL(t *testing.T) {
	tests := []struct {
		toks    []string
		want    int64
		wantErr bool
	}{
		{toks: []string{"$TTL", "3600"}, want: 3600},
		{toks: []string{"$TTL"}, wantErr: true},
		{toks: []string{"$TTL", "1", "2"}, wantErr: true},
		{toks: []string{"$TTL", "1h"}, wantErr: true},
		{toks: []string{"$TTL", "99999999999999999999"}, wantErr: true},
	}
	for _, tc := range tests {
		got, err := parseZoneTTL(tc.toks)
		if (err != nil) != tc.wantErr || got != tc.want {
			t.Errorf("parseZoneTTL(%q) = %d, %v, want %d (err %v)", tc.toks, got, err, tc.want, tc.wantErr)
		}
	}
}

// errReader fails every read.
type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("connection reset") }

// importDo posts body to the import route of zone object name as the admin.
func importDo(t *testing.T, f *dnsFx, u *auth.User, name string, body io.Reader) *httptest.ResponseRecorder {
	t.Helper()
	ctx := t.Context()
	if u != nil {
		ctx = auth.WithUser(ctx, u)
	}
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/dns/zones/"+name+"/import", body)
	req.Header.Set("Accept", "application/problem+json")
	rr := httptest.NewRecorder()
	f.h.ServeHTTP(rr, req)
	return rr
}

func TestImportZoneRoute(t *testing.T) {
	const zone = "example.com"
	const name = "example-com"
	file := "www IN A 192.0.2.1\nmc IN A 192.0.2.2\n"

	t.Run("non-admin is refused", func(t *testing.T) {
		f := newDNSFx(t, dnsFxHostedZone(zone))
		dnsFxWant(t, importDo(t, f, dnsFxViewer(), name, strings.NewReader(file)), http.StatusForbidden, "")
	})

	t.Run("unknown zone", func(t *testing.T) {
		f := newDNSFx(t)
		dnsFxWant(t, importDo(t, f, dnsFxAdmin(), "absent", strings.NewReader(file)), http.StatusNotFound, "")
	})

	t.Run("provider zone", func(t *testing.T) {
		f := newDNSFx(t, dnsFxProviderZone(zone, "cloudflare"))
		dnsFxWant(t, importDo(t, f, dnsFxAdmin(), name, strings.NewReader(file)), http.StatusConflict, "server.dns.zone_not_hosted")
	})

	t.Run("body read error", func(t *testing.T) {
		f := newDNSFx(t, dnsFxHostedZone(zone))
		dnsFxWant(t, importDo(t, f, dnsFxAdmin(), name, errReader{}), http.StatusBadRequest, "server.config.read_body")
	})

	t.Run("body of exactly 1 MiB is read", func(t *testing.T) {
		f := newDNSFx(t, dnsFxHostedZone(zone))
		rr := importDo(t, f, dnsFxAdmin(), name, strings.NewReader(strings.Repeat(";", 1<<20)))
		dnsFxWant(t, rr, http.StatusOK, "")
		if got := dnsFxJSON(t, rr); got["parsed"] != float64(0) {
			t.Fatalf("result = %v, want parsed 0", got)
		}
	})

	t.Run("one byte over 1 MiB", func(t *testing.T) {
		f := newDNSFx(t, dnsFxHostedZone(zone))
		rr := importDo(t, f, dnsFxAdmin(), name, strings.NewReader(strings.Repeat(";", 1<<20+1)))
		dnsFxWant(t, rr, http.StatusRequestEntityTooLarge, "server.dns.import_too_large")
	})

	t.Run("admin set read error", func(t *testing.T) {
		f := newDNSFx(t, dnsFxHostedZone(zone))
		dnsFxFail(f.dyn, "get", "dnsrecordsets", errors.New("apiserver down"))
		dnsFxWant(t, importDo(t, f, dnsFxAdmin(), name, strings.NewReader(file)), http.StatusInternalServerError, "")
	})

	t.Run("admin set that does not decode", func(t *testing.T) {
		set := dnsFxAdminSet(zone, nil, nil)
		set.Object["spec"] = map[string]any{"records": "oops"}
		f := newDNSFx(t, dnsFxHostedZone(zone), set)
		dnsFxWant(t, importDo(t, f, dnsFxAdmin(), name, strings.NewReader(file)), http.StatusBadGateway, "")
	})

	t.Run("admin set that already has records", func(t *testing.T) {
		set := dnsFxAdminSet(zone, []any{dnsFxRec("old.example.com", "A", 300, "192.0.2.9")}, nil)
		f := newDNSFx(t, dnsFxHostedZone(zone), set)
		dnsFxWant(t, importDo(t, f, dnsFxAdmin(), name, strings.NewReader(file)), http.StatusConflict, "server.dns.import_not_empty")
		if got := f.adminRecords(t.Context(), zone); len(got) != 1 || got[0].Name != "old.example.com" {
			t.Fatalf("records changed by a refused import: %+v", got)
		}
	})

	t.Run("empty admin set takes the import", func(t *testing.T) {
		set := dnsFxAdminSet(zone, nil, nil)
		f := newDNSFx(t, dnsFxHostedZone(zone), set)
		rr := importDo(t, f, dnsFxAdmin(), name, strings.NewReader(file))
		dnsFxWant(t, rr, http.StatusOK, "")
		if got := f.adminRecords(t.Context(), zone); len(got) != 2 {
			t.Fatalf("records = %+v, want the two imported sets", got)
		}
	})

	t.Run("server list error", func(t *testing.T) {
		f := newDNSFx(t, dnsFxHostedZone(zone))
		dnsFxFail(f.dyn, "list", "dnsrecordsets", errors.New("list failed"))
		dnsFxWant(t, importDo(t, f, dnsFxAdmin(), name, strings.NewReader(file)), http.StatusInternalServerError, "")
	})

	t.Run("a record may not shadow a GameServer record", func(t *testing.T) {
		server := dnsFxServerSet("mc-a", zone,
			[]any{dnsFxRec("www.example.com", "A", 60, "192.0.2.50")},
			[]any{dnsFxStatus(zone, "www.example.com", "A", "Published")})
		f := newDNSFx(t, dnsFxHostedZone(zone), server)
		dnsFxWant(t, importDo(t, f, dnsFxAdmin(), name, strings.NewReader(file)), http.StatusConflict, "server.dns.record_exists")
		if set, err := getAdminSet(t.Context(), f.target(), name); err != nil || set != nil {
			t.Fatalf("admin set = %v, %v, want none after a refused import", set, err)
		}
	})

	t.Run("save error", func(t *testing.T) {
		f := newDNSFx(t, dnsFxHostedZone(zone))
		dnsFxFail(f.dyn, "create", "dnsrecordsets", errors.New("create failed"))
		dnsFxWant(t, importDo(t, f, dnsFxAdmin(), name, strings.NewReader(file)), http.StatusInternalServerError, "")
	})

	t.Run("imports, ignores and rejects", func(t *testing.T) {
		zoneObj := dnsFxZoneObj(name, zone, "Hosted", map[string]any{"hosted": dnsFxHostedMap(), "defaultTTL": int64(900)})
		f := newDNSFx(t, zoneObj)
		text := "@ IN SOA ns1 host 1 3600 600 86400 300\n@ IN NS ns1\nwww IN A 192.0.2.1\nbad IN A nope\n"
		rr := importDo(t, f, dnsFxAdmin(), name, strings.NewReader(text))
		dnsFxWant(t, rr, http.StatusOK, "")
		res := dnsFxJSON(t, rr)
		rejected, _ := res["rejected"].([]any)
		if res["parsed"] != float64(1) || res["ignored"] != float64(2) || len(rejected) != 1 {
			t.Fatalf("result = %v, want parsed 1, ignored 2, one rejected", res)
		}
		line, _ := rejected[0].(map[string]any)
		if line["line"] != float64(4) || line["text"] != "bad IN A nope" {
			t.Fatalf("rejected line = %v", line)
		}
		got := f.adminRecords(t.Context(), zone)
		if len(got) != 1 || got[0].Name != "www.example.com" || got[0].TTL != 900 {
			t.Fatalf("stored records = %+v, want www at the zone default ttl 900", got)
		}
	})

	t.Run("a file without records creates no set", func(t *testing.T) {
		f := newDNSFx(t, dnsFxHostedZone(zone))
		rr := importDo(t, f, dnsFxAdmin(), name, strings.NewReader("; nothing here\nbad IN A nope\n"))
		dnsFxWant(t, rr, http.StatusOK, "")
		res := dnsFxJSON(t, rr)
		if res["parsed"] != float64(0) {
			t.Fatalf("result = %v, want parsed 0", res)
		}
		if set, err := getAdminSet(t.Context(), f.target(), name); err != nil || set != nil {
			t.Fatalf("admin set = %v, %v, want none", set, err)
		}
	})

	t.Run("more than 64 record sets", func(t *testing.T) {
		f := newDNSFx(t, dnsFxHostedZone(zone))
		var b strings.Builder
		for i := range 65 {
			fmt.Fprintf(&b, "h%d IN A 192.0.2.%d\n", i, i+1)
		}
		dnsFxWant(t, importDo(t, f, dnsFxAdmin(), name, strings.NewReader(b.String())), http.StatusUnprocessableEntity, "server.dns.record_invalid")
	})
}

func TestLexZoneLineFlags(t *testing.T) {
	if lx := lexZoneLine(`t TXT "open`); !lx.unterminated || !slices.Equal(lx.tokens, []string{"t", "TXT", `"open`}) {
		t.Fatalf("unterminated line = %+v", lx)
	}
	if lx := lexZoneLine(`t TXT "a\"b"`); lx.unterminated {
		t.Fatalf("closed string with an escaped quote = %+v, want terminated", lx)
	}
	if lx := lexZoneLine("a ) ( b"); lx.delta != 0 || lx.minDelta != -1 {
		t.Fatalf("close before open = %+v, want delta 0 and minDelta -1", lx)
	}
	if lx := lexZoneLine("(a b)"); lx.minDelta != 0 {
		t.Fatalf("balanced line = %+v, want minDelta 0", lx)
	}
}

func TestParseZoneFileKeepsEscapedQuotedData(t *testing.T) {
	res := parseZoneFile("txt IN TXT \"a\\\";b\" ; comment\n", "example.com", 300)
	if len(res.rejected) != 0 || len(res.records) != 1 {
		t.Fatalf("parse = %+v, want one record", res)
	}
	if got := res.records[0].Values; !slices.Equal(got, []string{`a";b`}) {
		t.Fatalf("values = %q, want the whole text without its quotes", got)
	}
}

func TestParseZoneFileTXTValues(t *testing.T) {
	long := strings.Repeat("k", 255)
	tests := []struct {
		name, data, want, wantReason string
	}{
		{name: "quoted", data: `"v=spf1 -all"`, want: "v=spf1 -all"},
		{name: "unquoted", data: `token=abc`, want: "token=abc"},
		{name: "strings of one record are joined", data: `"v=DKIM1; k=rsa; p=` + long + `" "` + long + `"`, want: "v=DKIM1; k=rsa; p=" + long + long},
		{name: "strings across lines", data: "( \"v=DKIM1; \"\n \"p=abc\" )", want: "v=DKIM1; p=abc"},
		{name: "strings without a space between them", data: `"a""b"`, want: "ab"},
		{name: "escaped quote and backslash", data: `"a\"b\\c"`, want: `a"b\c`},
		{name: "decimal escapes", data: `"a\059b\195\169"`, want: "a;bé"},
		{name: "empty string", data: `""`, wantReason: "the text is empty"},
		{name: "escape above 255", data: `"a\256"`, wantReason: `a \DDD escape must be from 000 to 255`},
		{name: "short decimal escape", data: `"a\12"`, wantReason: "incomplete backslash escape"},
		{name: "trailing backslash", data: `a\`, wantReason: "incomplete backslash escape"},
		{name: "control character", data: `"a\010b"`, wantReason: "the text holds a control character"},
		{name: "not UTF-8", data: `"a\255"`, wantReason: "the text is not valid UTF-8"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := parseZoneFile("txt IN TXT "+tc.data+"\n", "example.com", 300)
			if tc.wantReason != "" {
				if len(res.records) != 0 || !slices.Equal(rejectedReasons(res), []string{tc.wantReason}) {
					t.Fatalf("parse = %+v, want the reason %q", res, tc.wantReason)
				}
				return
			}
			if len(res.rejected) != 0 || len(res.records) != 1 || !slices.Equal(res.records[0].Values, []string{tc.want}) {
				t.Fatalf("parse = %+v, want the value %q", res, tc.want)
			}
		})
	}
}

func TestParseZoneFileBadOriginKeepsThePreviousOne(t *testing.T) {
	text := "$ORIGIN sub.example.com.\n$ORIGIN " + strings.Repeat("a", 300) + ".example.com.\nhost IN A 192.0.2.1\n"
	res := parseZoneFile(text, "example.com", 300)
	if len(res.rejected) != 1 || res.rejected[0].Line != 2 {
		t.Fatalf("rejected = %+v, want the oversized $ORIGIN", res.rejected)
	}
	if len(res.records) != 1 || res.records[0].Name != "host.sub.example.com" {
		t.Fatalf("records = %+v, want host under the earlier origin", res.records)
	}
}

func TestParseZoneFileBoundsTheInvalidNameReason(t *testing.T) {
	res := parseZoneFile(strings.Repeat("x", 2000)+"! IN A 192.0.2.1\n", "example.com", 300)
	if len(res.rejected) != 1 {
		t.Fatalf("rejected = %+v, want one", res.rejected)
	}
	if r := res.rejected[0].Reason; len(r) > 300 || !strings.HasSuffix(r, " is not a valid DNS name") {
		t.Fatalf("reason has %d bytes, want a bounded reason", len(r))
	}
}

func TestImportZoneRouteRefusesACNAMEOnAServerName(t *testing.T) {
	const zone = "example.com"
	name := dnsFxObjName(zone)
	server := dnsFxServerSet("mc-a", zone,
		[]any{dnsFxRec("mc.example.com", "A", 60, "192.0.2.50")},
		[]any{dnsFxStatus(zone, "mc.example.com", "A", "Published")})
	f := newDNSFx(t, dnsFxHostedZone(zone), server)
	rr := importDo(t, f, dnsFxAdmin(), name, strings.NewReader("mc IN CNAME other.example.net.\n"))
	dnsFxWant(t, rr, http.StatusConflict, "server.dns.record_exists")
	if set, err := getAdminSet(t.Context(), f.target(), name); err != nil || set != nil {
		t.Fatalf("admin set = %v, %v, want none after a refused import", set, err)
	}
}

// A line the lexer rejects must not hand its indented followers to the owner before it.
func TestParseZoneFileRejectedOwnerDoesNotLendItsName(t *testing.T) {
	res := parseZoneFile("www IN A 192.0.2.1\nmail IN TXT \"unterminated\n     IN A 192.0.2.5\n", "example.com", 300)
	if len(res.records) != 1 || res.records[0].Name != "www.example.com" || !slices.Equal(res.records[0].Values, []string{"192.0.2.1"}) {
		t.Fatalf("records = %+v, want only www A 192.0.2.1", res.records)
	}
	if reasons := rejectedReasons(res); len(reasons) != 2 || reasons[1] != "no owner name to inherit" {
		t.Fatalf("rejected = %v", reasons)
	}
}
