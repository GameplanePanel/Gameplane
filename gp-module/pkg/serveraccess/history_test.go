package serveraccess

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestReadHistoryAcceptsOnlyOperatorRecords(t *testing.T) {
	key := DefinitionKey("template", "start", "def")
	shard := key[:2]
	entries := `{"` + key + `":"rv1"}`
	page := HistoryPageName("server", entries)
	history := DefinitionHistory{Active: map[string]string{"start": key}, Pages: map[string]string{shard: page}}
	raw, err := json.Marshal(history)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReadHistory(""); err != nil {
		t.Fatalf("pre-upgrade server: %v", err)
	}
	if h, err := ReadHistory(string(raw)); err != nil || h.Active["start"] != key || h.Pages[shard] != page {
		t.Fatalf("operator history: %+v, %v", h, err)
	}
	for _, bad := range []string{
		"null", "{}", `{"active":null}`, `{"unknown":1}`, `{"active":{"start":"bad"}}`,
		strings.Replace(string(raw), key, strings.Repeat("z", 64), 1),
		strings.Replace(string(raw), page, "another-secret", 1),
		strings.Replace(string(raw), `"`+shard+`":`, `"zzz":`, 1),
		strings.Replace(string(raw), `"pages":`, `"pages":null,"pages":`, 1),
	} {
		if _, err := ReadHistory(bad); err == nil {
			t.Errorf("accepted malformed history %s", bad)
		}
	}
	if got, err := ReadHistoryPage("server", page, entries, shard); err != nil || got[key] != "rv1" {
		t.Fatalf("operator departures: %+v, %v", got, err)
	}
	for _, c := range []struct{ uid, name, raw, shard string }{
		{"other", page, entries, shard},
		{"server", page, entries, "ff" + shard},
		{"server", page, entries, wrongShard(shard)},
		{"server", page, entries + " ", shard},
		{"", HistoryPageName("", entries), entries, shard},
	} {
		if _, err := ReadHistoryPage(c.uid, c.name, c.raw, c.shard); err == nil {
			t.Errorf("accepted mismatched page %+v", c)
		}
	}
	for _, bad := range []string{"null", "{}", `{"bad":"rv"}`, `{"` + key + `":""}`, `{"` + key + `":"first","` + key + `":"next"}`} {
		if _, err := ReadHistoryPage("server", HistoryPageName("server", bad), bad, shard); err == nil {
			t.Errorf("accepted malformed departures %s", bad)
		}
	}
}

func wrongShard(shard string) string {
	if shard == "00" {
		return "01"
	}
	return "00"
}
