// DNS zone import (spec 046, T051). POST /dns/zones/{name}/import reads an RFC
// 1035 master-format zone file (plain text body, at most 1 MiB) into the zone's
// Admin record set. It runs once: the import is refused while the Admin set
// still holds records. Lines that cannot be imported are listed in "rejected"
// and the rest is still imported. SOA records and apex NS records are counted as
// "ignored", because the hub publishes them from spec.hosted.

package handlers

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
)

// dnsImportMaxBytes caps the zone file body.
const dnsImportMaxBytes = 1 << 20

// dnsImportRejected is one line the import did not take.
type dnsImportRejected struct {
	Line   int    `json:"line"`
	Text   string `json:"text"`
	Reason string `json:"reason"`
}

// dnsImportResult is the POST /import response.
type dnsImportResult struct {
	Parsed   int                 `json:"parsed"`
	Ignored  int                 `json:"ignored"`
	Rejected []dnsImportRejected `json:"rejected"`
}

// zoneEntry is one logical master-file entry: a line, or lines joined across parentheses.
type zoneEntry struct {
	line         int
	text         string
	leadingSpace bool
	open         bool
	// bad is the rejection reason of an entry the lexer could not read
	// (an unterminated quoted string, or a ')' without its '(').
	bad    string
	tokens []string
}

// zoneFileParse is the outcome of parsing a zone file for one hosted zone.
type zoneFileParse struct {
	records  []dnsRecord
	ignored  int
	rejected []dnsImportRejected
}

// importZone answers POST /dns/zones/{name}/import.
func (h dnsZonesHandler) importZone(w http.ResponseWriter, req *http.Request) {
	ctx := req.Context()
	t, obj, ok := h.zoneRequest(w, req)
	if !ok {
		return
	}
	zone, kind := zoneKind(obj)
	if kind != dnsKindHosted {
		httperr.WriteMessage(w, req, messages.New("server.dns.zone_not_hosted", nil))
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, dnsImportMaxBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			httperr.WriteMessage(w, req, messages.New("server.dns.import_too_large", nil))
			return
		}
		httperr.WriteMessage(w, req, messages.New("server.config.read_body", nil))
		return
	}
	set, err := getAdminSet(ctx, t, obj.GetName())
	if err != nil {
		writeDNSErr(w, req, err)
		return
	}
	if set != nil {
		existing, err := specRecords(set)
		if err != nil {
			httperr.WriteCode(w, req, http.StatusBadGateway, err)
			return
		}
		if len(existing) > 0 {
			httperr.WriteMessage(w, req, messages.New("server.dns.import_not_empty", nil))
			return
		}
	}
	res := parseZoneFile(string(body), zone, zoneDefaultTTL(obj))
	if len(res.records) > dnsMaxRecordsPerZone {
		httperr.Write(w, req, invalidDNS("server.dns.record_invalid",
			fmt.Sprintf("the zone file yields %d record sets; a hosted zone holds at most %d", len(res.records), dnsMaxRecordsPerZone)))
		return
	}
	if len(res.records) > 0 {
		// An imported Admin record must never shadow a GameServer record routed to this zone.
		server, err := t.gameServerRows(ctx, zone)
		if err != nil {
			writeDNSErr(w, req, err)
			return
		}
		for _, rec := range res.records {
			if serverConflict(server, rec) {
				httperr.WriteMessage(w, req, messages.New("server.dns.record_exists", nil))
				return
			}
		}
		if _, err := saveAdminSet(ctx, t, obj.GetName(), zone, set, res.records); err != nil {
			writeDNSErr(w, req, err)
			return
		}
	}
	auth.SetAuditTarget(ctx, audit.DNSTarget(audit.EventDNSZoneImport,
		"zone", zone, "cluster", t.id,
		"parsed", strconv.Itoa(len(res.records)), "rejected", strconv.Itoa(len(res.rejected))))
	writeJSON(w, dnsImportResult{Parsed: len(res.records), Ignored: res.ignored, Rejected: res.rejected})
}

// parseZoneFile reads RFC 1035 master-file text for zone. It groups the
// records into record sets (one per name and type), with the TTL of the first
// line. Unsupported directives, out-of-zone names and invalid records are
// rejected per line.
func parseZoneFile(text, zone string, defaultTTL int64) zoneFileParse {
	res := zoneFileParse{rejected: []dnsImportRejected{}}
	origin := zone
	ttl := defaultTTL
	lastOwner := ""
	groupAt := map[string]int{}
	cnameNames := map[string]bool{}
	dataNames := map[string]bool{}
	reject := func(e zoneEntry, reason string) {
		res.rejected = append(res.rejected, dnsImportRejected{Line: e.line, Text: zoneFileText(e.text, 200), Reason: reason})
	}
	for _, e := range splitZoneEntries(text) {
		if e.open || e.bad != "" {
			reason := e.bad
			if e.open {
				reason = "unbalanced parentheses"
			}
			// The rejected line's owner is unknown, so its indented followers must not inherit an older one.
			if len(e.tokens) == 0 || !e.leadingSpace && !strings.HasPrefix(e.tokens[0], "$") {
				lastOwner = ""
			}
			reject(e, reason)
			continue
		}
		toks := e.tokens
		if strings.HasPrefix(toks[0], "$") {
			switch strings.ToUpper(toks[0]) {
			case "$ORIGIN":
				if len(toks) != 2 {
					reject(e, "$ORIGIN takes one name")
					continue
				}
				name := qualifyZoneName(toks[1], origin)
				// Check the syntax and length first: every relative owner after
				// this line repeats the origin, so an oversized one must never be kept.
				if len(name) > 253 || !dnsRecordNameRE.MatchString(name) {
					reject(e, "$ORIGIN must be a valid DNS name of at most 253 characters")
					continue
				}
				if name != zone && !strings.HasSuffix(name, "."+zone) {
					reject(e, "$ORIGIN must be the zone or a name below it")
					continue
				}
				origin = name
			case "$TTL":
				v, err := parseZoneTTL(toks)
				if err != nil {
					reject(e, err.Error())
					continue
				}
				ttl = v
			default:
				reject(e, "directive "+toks[0]+" is not supported")
			}
			continue
		}

		idx := 0
		var owner string
		if e.leadingSpace {
			if lastOwner == "" {
				reject(e, "no owner name to inherit")
				continue
			}
			owner = lastOwner
		} else {
			owner = qualifyZoneName(toks[0], origin)
			lastOwner = owner
			idx = 1
		}
		recTTL := ttl
		class := ""
		for idx < len(toks) {
			tok := toks[idx]
			if zoneFileDigits(tok) {
				v, err := strconv.ParseInt(tok, 10, 64)
				if err != nil {
					break
				}
				recTTL = v
				idx++
				continue
			}
			up := strings.ToUpper(tok)
			if up == "IN" {
				idx++
				continue
			}
			if up == "CH" || up == "HS" || up == "CS" {
				// A record set has no class field: only IN (written or implied) can be stored.
				class = up
			}
			break
		}
		if class != "" {
			reject(e, "class "+class+" cannot be imported")
			continue
		}
		if idx >= len(toks) {
			reject(e, "no record type")
			continue
		}
		typ := strings.ToUpper(toks[idx])
		idx++
		rdata := strings.Join(toks[idx:], " ")

		if typ == "SOA" {
			res.ignored++
			continue
		}
		if !dnsRecordTypes[typ] {
			reject(e, "type "+typ+" cannot be imported")
			continue
		}
		if len(owner) > 253 || !dnsRecordNameRE.MatchString(owner) {
			// The owner can be as long as its source line: keep the reason bounded.
			reject(e, "name "+zoneFileText(owner, 253)+" is not a valid DNS name")
			continue
		}
		if owner != zone && !strings.HasSuffix(owner, "."+zone) {
			reject(e, "name is outside the zone")
			continue
		}
		if typ == "NS" && owner == zone {
			res.ignored++
			continue
		}
		if recTTL < dnsMinRecordTTL || recTTL > dnsMaxRecordTTL {
			reject(e, "ttl must be between 60 and 86400 seconds")
			continue
		}
		if rdata == "" {
			reject(e, "no record data")
			continue
		}
		if typ == "TXT" {
			text, err := zoneTXTValue(toks[idx:])
			if err != nil {
				reject(e, err.Error())
				continue
			}
			rdata = text
		}
		rdata = qualifyZoneTarget(typ, rdata, origin)
		if len(rdata) > dnsMaxValueLen {
			reject(e, fmt.Sprintf("value is longer than %d characters", dnsMaxValueLen))
			continue
		}
		if err := checkDNSValue(typ, rdata); err != nil {
			reject(e, err.Error())
			continue
		}
		if typ == "CNAME" {
			if owner == zone {
				reject(e, "a CNAME cannot sit at the zone apex")
				continue
			}
			if dataNames[owner] || cnameNames[owner] {
				reject(e, "a CNAME must be the only record for its name")
				continue
			}
		} else if cnameNames[owner] {
			reject(e, "a name with a CNAME cannot hold other records")
			continue
		}

		key := recordKey(owner, typ)
		if i, exists := groupAt[key]; exists {
			g := &res.records[i]
			if g.TTL != recTTL {
				reject(e, "ttl differs from the earlier record of the same name and type")
				continue
			}
			if len(g.Values) >= dnsMaxValues {
				reject(e, fmt.Sprintf("more than %d values for one name and type", dnsMaxValues))
				continue
			}
			g.Values = append(g.Values, rdata)
			continue
		}
		res.records = append(res.records, dnsRecord{Name: owner, Type: typ, TTL: recTTL, Values: []string{rdata}})
		groupAt[key] = len(res.records) - 1
		if typ == "CNAME" {
			cnameNames[owner] = true
		} else {
			dataNames[owner] = true
		}
	}
	return res
}

// parseZoneTTL reads a $TTL directive: one whole number of seconds.
func parseZoneTTL(toks []string) (int64, error) {
	if len(toks) != 2 || !zoneFileDigits(toks[1]) {
		return 0, errors.New("$TTL takes a number of seconds")
	}
	v, err := strconv.ParseInt(toks[1], 10, 64)
	if err != nil {
		return 0, errors.New("$TTL takes a number of seconds")
	}
	return v, nil
}

// splitZoneEntries tokenizes master-file text into entries. A parenthesised
// group spanning lines becomes one entry. Comments run from ';' to the end of
// the line, outside quotes. Blank and comment-only lines produce no entry.
func splitZoneEntries(text string) []zoneEntry {
	var entries []zoneEntry
	var cur *zoneEntry
	depth := 0
	for i, raw := range strings.Split(text, "\n") {
		lx := lexZoneLine(raw)
		toks, delta := lx.tokens, lx.delta
		if cur == nil {
			if len(toks) == 0 && delta <= 0 && !lx.unterminated {
				continue
			}
			cur = &zoneEntry{
				line:         i + 1,
				text:         strings.TrimSpace(raw),
				leadingSpace: strings.HasPrefix(raw, " ") || strings.HasPrefix(raw, "\t"),
			}
		}
		cur.tokens = append(cur.tokens, toks...)
		if cur.bad == "" {
			switch {
			case lx.unterminated:
				cur.bad = "unterminated quoted string"
			case depth+lx.minDelta < 0 && len(cur.tokens) > 0:
				// A ')' closed a group that was never opened.
				cur.bad = "unbalanced parentheses"
			}
		}
		depth += delta
		if depth <= 0 {
			depth = 0
			if len(cur.tokens) > 0 {
				entries = append(entries, *cur)
			}
			cur = nil
		}
	}
	if cur != nil {
		cur.open = true
		if len(cur.tokens) > 0 {
			entries = append(entries, *cur)
		}
	}
	return entries
}

// tokenizeZoneLine splits one physical line into tokens. Quoted strings stay one
// token with their quotes. Parentheses are dropped and returned as a depth change.
func tokenizeZoneLine(line string) ([]string, int) {
	lx := lexZoneLine(line)
	return lx.tokens, lx.delta
}

// zoneLine is one lexed physical line of a zone file.
type zoneLine struct {
	tokens []string
	// delta is the parenthesis depth change of the line; minDelta is the
	// lowest running depth change, so a ')' before its '(' shows as below zero.
	delta, minDelta int
	// unterminated reports a quoted string still open at the end of the line.
	unterminated bool
}

// lexZoneLine splits one physical line into tokens. A backslash escapes the
// next character (RFC 1035 \X), inside or outside quotes, and is kept in the
// token, so an escaped quote never ends a quoted string and an escaped ';'
// never starts a comment. Quoted strings stay one token with their quotes.
func lexZoneLine(line string) zoneLine {
	var out zoneLine
	var cur strings.Builder
	inQuote := false
	escaped := false
	flush := func() {
		if cur.Len() > 0 {
			out.tokens = append(out.tokens, cur.String())
			cur.Reset()
		}
	}
	for _, r := range line {
		switch {
		case escaped:
			cur.WriteRune(r)
			escaped = false
		case r == '\\':
			cur.WriteRune(r)
			escaped = true
		case inQuote:
			cur.WriteRune(r)
			if r == '"' {
				inQuote = false
			}
		case r == '"':
			cur.WriteRune(r)
			inQuote = true
		case r == ';':
			flush()
			return out
		case r == '(':
			flush()
			out.delta++
		case r == ')':
			flush()
			out.delta--
			out.minDelta = min(out.minDelta, out.delta)
		case r == ' ' || r == '\t' || r == '\r':
			flush()
		default:
			cur.WriteRune(r)
		}
	}
	out.unterminated = inQuote
	flush()
	return out
}

// zoneTXTValue turns the data of a TXT record into the plain text that the
// records API stores and the DNS hub serves byte for byte. It drops the quotes
// around each string, decodes the RFC 1035 escapes (\X and \DDD) and joins the
// strings of one record without a separator, the way SPF and DKIM readers do.
// Text that a record set cannot hold is refused here, because the hub would
// refuse the whole zone for it.
func zoneTXTValue(toks []string) (string, error) {
	var out strings.Builder
	for _, tok := range toks {
		for i := 0; i < len(tok); i++ {
			switch c := tok[i]; {
			case c == '"':
				// Only a quote around a string: one inside it is escaped.
			case c != '\\':
				out.WriteByte(c)
			case i+1 < len(tok) && !zoneFileDigits(tok[i+1:i+2]):
				i++
				out.WriteByte(tok[i])
			case i+3 < len(tok) && zoneFileDigits(tok[i+1:i+4]):
				v, err := strconv.ParseUint(tok[i+1:i+4], 10, 8)
				if err != nil {
					return "", errors.New("a \\DDD escape must be from 000 to 255")
				}
				out.WriteByte(byte(v))
				i += 3
			default:
				return "", errors.New("incomplete backslash escape")
			}
		}
	}
	text := out.String()
	if strings.TrimSpace(text) == "" {
		return "", errors.New("the text is empty")
	}
	if !utf8.ValidString(text) {
		return "", errors.New("the text is not valid UTF-8")
	}
	if strings.ContainsFunc(text, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return "", errors.New("the text holds a control character")
	}
	return text, nil
}

// qualifyZoneTarget makes the host name in the data of a CNAME, NS, MX or SRV
// record absolute. In a zone file a target without a trailing dot is relative
// to the origin, while the records API reads every target as absolute, so the
// import has to spell the name out. Other types are returned unchanged.
func qualifyZoneTarget(typ, rdata, origin string) string {
	fields := strings.Fields(rdata)
	var at int
	switch typ {
	case "CNAME", "NS":
		at = 0
	case "MX":
		at = 1
	case "SRV":
		at = 3
	default:
		return rdata
	}
	if len(fields) != at+1 {
		return rdata
	}
	if strings.HasSuffix(fields[at], ".") {
		// Already absolute: keep it as written.
		return rdata
	}
	fields[at] = qualifyZoneName(fields[at], origin)
	return strings.Join(fields, " ")
}

// qualifyZoneName turns a master-file owner name into an absolute, lower-case
// name without a trailing dot. "@" is the origin, and a relative name is
// appended to the origin.
func qualifyZoneName(name, origin string) string {
	n := strings.ToLower(name)
	switch {
	case n == "@":
		return origin
	case strings.HasSuffix(n, "."):
		return strings.TrimSuffix(n, ".")
	case origin == "":
		return n
	default:
		return n + "." + origin
	}
}

// zoneFileDigits reports whether s is a non-empty run of ASCII digits.
func zoneFileDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// zoneFileText truncates a source line for a rejection report.
func zoneFileText(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	return s[:limit]
}
